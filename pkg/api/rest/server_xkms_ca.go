//go:build rest

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmstransport "github.com/jeremyhahn/go-xkms/sdk/go/transport"
)

// caHandlerSet is the minimum interface the xkms CA handler wiring must
// expose: the 7 CA operations defined by go-xkms's REST CA contract.
// Declared locally so server.go does not need a direct import on the
// go-xkms REST package. *xkmsrest.CAHandlers satisfies this interface
// structurally.
type caHandlerSet interface {
	HandleGetCABundle(w http.ResponseWriter, r *http.Request)
	HandleGetCACertificate(w http.ResponseWriter, r *http.Request)
	HandleSignCSR(w http.ResponseWriter, r *http.Request)
	HandleIssueCertificate(w http.ResponseWriter, r *http.Request)
	HandleRevokeCertificate(w http.ResponseWriter, r *http.Request)
	HandleGenerateCRL(w http.ResponseWriter, r *http.Request)
	HandleIsRevoked(w http.ResponseWriter, r *http.Request)
	HandleIssueEKCertificate(w http.ResponseWriter, r *http.Request)
	HandleIssueAKCertificate(w http.ResponseWriter, r *http.Request)
	HandleSignTCGCSR(w http.ResponseWriter, r *http.Request)
	HandleEnrollDevice(w http.ResponseWriter, r *http.Request)
}

// Compile-time assertion that go-xkms's *CAHandlers satisfies the
// caHandlerSet interface shape. Guards against interface drift across
// go-xkms releases.
var _ caHandlerSet = (*xkmssdk.CAHandlers)(nil)

// SetCertificateAuthority installs a TrustedCA-backed CA handler set on
// the REST server. After this call, the /api/v1/xkms/ca/* routes delegate
// to the handlers exported by github.com/jeremyhahn/go-xkms/pkg/api/rest
// instead of returning 503. Passing nil tears down the wiring.
//
// The CA must already be initialized (Load or Init called). Safe to call
// at any point before Start; after Start it is racy only with in-flight
// CA requests, which resolve against whichever handlers were installed
// at the time of dispatch.
//
// Wired from pkg/server.lifecycle_rest.go once the embedded TrustedCA
// has completed bootstrap. Service-kind SPIFFE issuance is refused on
// these routes (see xkmsca.RefuseServiceKind).
func (s *Server) SetCertificateAuthority(ca xkmssdk.TrustedCA) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ca == nil {
		s.xkmsCAHandlers = nil
		return
	}

	// xkmsca.New wraps the TrustedCA so it satisfies go-xkms's transport
	// CAService interface. go-xkms's CAHandlers then treats the adapter as a
	// regular servicer. MCP uses the same adapter.
	//
	// The issue and sign routes are gated by certs:generate, which is not a
	// grant to mint a workload identity: a tenant-bound request whose profile
	// would stamp a service-kind SPIFFE ID is refused (403) before the CA is
	// called, as on MCP (#3108). Service identities are issued only by the
	// service plane's grant path.
	servicer := xkmsca.New(ca, s.config.SPIFFETrustDomain, xkmsca.RefuseServiceKind(), xkmsca.WithAudit(s.xkmsCAAuditSource()))

	// nil logger → CAHandlers falls back to slog.Default(), which is
	// already configured by the server process.
	s.xkmsCAHandlers = xkmssdk.NewCAHandlers(servicer, nil)
}

// caHandlers returns the currently installed CA handler set, or nil if
// the CA has not been wired yet. Read under the server mutex so
// SetCertificateAuthority races write cleanly.
func (s *Server) caHandlers() caHandlerSet {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.xkmsCAHandlers
}

// refuseXKMSCAServiceKind answers 403 and reports true when the issue or sign
// request in r would mint a service-kind SPIFFE identity (#3108). Those routes
// are gated by certs:generate, which is no grant to mint a workload identity.
// The servicer refuses the same request (xkmsca.RefuseServiceKind), but
// go-xkms's CA error mapping has no forbidden status, so the refusal is made
// here, before the request is handed on. A request whose tenant the caller
// may not act for is handed on unrefused, so the servicer's tenant refusal
// (404) comes first. profileOf decodes the request's profile and requested
// tenant; a body it cannot decode is passed on for go-xkms to answer 400.
// The body is bounded by the route group's configured limit
// (Config.MaxBodySize); a body over it is answered 413. r.Body is restored
// for the handler that follows.
// readXKMSCABody reads the body of a CA request for a pre-check and restores
// r.Body for the handler that follows. The body is bounded by the route
// group's configured limit (Config.MaxBodySize): a body over it is answered
// 413, a body that cannot be read 400, and ok is false.
func readXKMSCABody(w http.ResponseWriter, r *http.Request, op string) (body []byte, ok bool) {
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		if IsMaxBytesError(err) {
			respondXKMSError(w, http.StatusRequestEntityTooLarge,
				fmt.Errorf("xkms ca %s: request body exceeds the configured limit: %w", op, err))
			return nil, false
		}
		respondXKMSError(w, http.StatusBadRequest, fmt.Errorf("xkms ca %s: read request body: %w", op, err))
		return nil, false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, true
}

func (s *Server) refuseXKMSCAServiceKind(w http.ResponseWriter, r *http.Request, op string, profileOf func([]byte) (string, string, error)) bool {
	body, ok := readXKMSCABody(w, r, op)
	if !ok {
		return true
	}

	profile, tenantID, err := profileOf(body)
	if err != nil {
		return false
	}
	// A foreign or unbound tenant is passed on, so the servicer answers its
	// tenant refusal (404) first, as it does for every profile.
	if _, err := tenantctx.Target(r.Context(), op, tenantID); err != nil {
		return false
	}
	if refusal := xkmsca.ServiceKindRefusal(op, s.config.SPIFFETrustDomain, profile); refusal != nil {
		respondXKMSError(w, http.StatusForbidden, refusal)
		return true
	}
	return false
}

// signCSRProfile decodes the profile and the requested tenant of a go-xkms
// SignCSR request body.
func signCSRProfile(body []byte) (profile, tenantID string, err error) {
	var req xkmstransport.SignCSRRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return "", "", err
	}
	return req.Profile, req.TenantID, nil
}

// issueCertificateProfile decodes the profile and the requested tenant of a
// go-xkms IssueCertificate request body.
func issueCertificateProfile(body []byte) (profile, tenantID string, err error) {
	var req xkmstransport.IssueCertificateRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return "", "", err
	}
	return req.Profile, req.TenantID, nil
}

// xkmsCATCGRefusalFunc decodes a TCG request body and returns the refusal
// the servicer answers it with before the CA is called, or nil.
type xkmsCATCGRefusalFunc func(ctx context.Context, spiffeTrustDomain string, body []byte) error

// refuseXKMSCATCG answers the refusal of a TCG request (EK, AK, TCG-CSR,
// enroll) and reports true. go-xkms's CA error mapping knows neither refusal,
// so it would answer 500 and withhold the text; the refusal is made here,
// before the request is handed on, with its own status (xkmsCATCGRefusalStatus).
// A body that cannot be decoded, a missing common name or key, and a tenant
// the caller may not act for are handed on, so go-xkms and the servicer answer
// them as before. The CA is not called for a refused request. The body is
// bounded as readXKMSCABody describes and restored for the handler that
// follows.
func (s *Server) refuseXKMSCATCG(w http.ResponseWriter, r *http.Request, op string, refusalOf xkmsCATCGRefusalFunc) bool {
	body, ok := readXKMSCABody(w, r, op)
	if !ok {
		return true
	}
	refusal := refusalOf(r.Context(), s.config.SPIFFETrustDomain, body)
	if refusal == nil {
		return false
	}
	status, ok := xkmsCATCGRefusalStatus(refusal)
	if !ok {
		return false
	}
	respondXKMSError(w, status, refusal)
	return true
}

// xkmsCATCGRefusalStatus returns the status of a TCG refusal, chosen from the
// error's identity or classification: 403 for a tenant other than the system
// tenant, 501 for a refusal no caller can satisfy (an EK or AK request without
// evidence). Any other error reports false and is handed on.
func xkmsCATCGRefusalStatus(err error) (int, bool) {
	if errors.Is(err, xkmsca.ErrXKMSCATCGTenantUnsupported) {
		return http.StatusForbidden, true
	}
	if code, ok := xkmsErrorCode(err); ok && code == qberrors.ErrUnimplemented {
		return http.StatusNotImplemented, true
	}
	return 0, false
}

// decodeXKMSCATCGBody decodes a TCG request body as go-xkms's handlers do.
func decodeXKMSCATCGBody(body []byte, target any) error {
	return json.NewDecoder(bytes.NewReader(body)).Decode(target)
}

// issueEKRefusal is the xkmsCATCGRefusalFunc of POST /api/v1/xkms/ca/tcg/ek.
// The refusal is audited as the servicer audits it (xkmsca.AuditBareKeyRefusal).
func (s *Server) issueEKRefusal(ctx context.Context, spiffeTrustDomain string, body []byte) error {
	var req xkmstransport.IssueEKCertificateRequest
	if decodeXKMSCATCGBody(body, &req) != nil || req.CommonName == "" || len(req.EKPublicKey) == 0 {
		return nil
	}
	refusal := xkmsca.BareKeyRefusal(ctx, "issue ek certificate", spiffeTrustDomain, req.TenantID, req.EKPublicKey)
	xkmsca.AuditBareKeyRefusal(ctx, s.xkmsCAAuditSource(), service.DeviceIdentityTypeEK, req.CommonName, req.TenantID, refusal)
	return refusal
}

// issueAKRefusal is the xkmsCATCGRefusalFunc of POST /api/v1/xkms/ca/tcg/ak.
// The refusal is audited as the servicer audits it (xkmsca.AuditBareKeyRefusal).
func (s *Server) issueAKRefusal(ctx context.Context, spiffeTrustDomain string, body []byte) error {
	var req xkmstransport.IssueAKCertificateRequest
	if decodeXKMSCATCGBody(body, &req) != nil || req.CommonName == "" || len(req.PublicKey) == 0 {
		return nil
	}
	refusal := xkmsca.BareKeyRefusal(ctx, "issue ak certificate", spiffeTrustDomain, req.TenantID, req.PublicKey)
	xkmsca.AuditBareKeyRefusal(ctx, s.xkmsCAAuditSource(), service.DeviceIdentityTypeAK, req.CommonName, req.TenantID, refusal)
	return refusal
}

// xkmsCAAuditSource returns the audit log source of the CA routes: the
// service facade, or nil when it yields no audit log.
func (s *Server) xkmsCAAuditSource() service.AuditLoggerSource {
	if source, ok := s.service.(service.AuditLoggerSource); ok {
		return source
	}
	return nil
}

// signTCGCSRRefusal is the xkmsCATCGRefusalFunc of
// POST /api/v1/xkms/ca/tcg/sign-csr.
func signTCGCSRRefusal(ctx context.Context, spiffeTrustDomain string, body []byte) error {
	var req xkmstransport.SignTCGCSRRequest
	if decodeXKMSCATCGBody(body, &req) != nil || req.CommonName == "" || len(req.TCGCSR) == 0 {
		return nil
	}
	return xkmsca.TCGTenantRefusal(ctx, "sign tcg csr", spiffeTrustDomain, req.TenantID)
}

// enrollDeviceRefusal is the xkmsCATCGRefusalFunc of
// POST /api/v1/xkms/ca/tcg/enroll.
func enrollDeviceRefusal(ctx context.Context, spiffeTrustDomain string, body []byte) error {
	var req xkmstransport.EnrollDeviceRequest
	if decodeXKMSCATCGBody(body, &req) != nil || req.CommonName == "" || len(req.PackedCSR) == 0 {
		return nil
	}
	return xkmsca.TCGTenantRefusal(ctx, "enroll device", spiffeTrustDomain, req.TenantID)
}
