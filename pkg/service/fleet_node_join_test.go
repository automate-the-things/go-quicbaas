// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package service

import (
	"context"
	stderrors "errors"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crypto/x509"

	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// recordingJoinIssuer issues a placeholder identity and records each request.
type recordingJoinIssuer struct {
	mu   sync.Mutex
	reqs []FleetNodeCertificateRequest
	err  error
}

func (i *recordingJoinIssuer) IssueFleetNodeCertificate(_ context.Context, req *FleetNodeCertificateRequest) (*IssuedFleetNodeCertificate, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.err != nil {
		return nil, i.err
	}
	i.reqs = append(i.reqs, *req)
	key, err := secure.NewBufferFromBytes([]byte("KEY-" + req.Hostname))
	if err != nil {
		return nil, err
	}
	return &IssuedFleetNodeCertificate{
		CertPEM:    []byte("CERT-" + req.Hostname),
		PrivateKey: key,
		CAPEM:      []byte("CA"),
		ParsedCert: &x509.Certificate{SerialNumber: big.NewInt(int64(len(i.reqs)))},
	}, nil
}

func newBoundFleetNodeJoin(t *testing.T) (*fleetNodeJoinService, *recordingJoinIssuer) {
	t.Helper()
	svc := NewFleetNodeJoinService().(*fleetNodeJoinService)
	issuer := &recordingJoinIssuer{}
	if err := svc.BindFleetNodeJoin(orchestration.NewMemoryTaskKV(), issuer, "example.org"); err != nil {
		t.Fatalf("BindFleetNodeJoin: %v", err)
	}
	return svc, issuer
}

func wantFleetJoinCode(t *testing.T, what string, err error, code errors.ErrorCode) {
	t.Helper()
	var qb *errors.QBError
	if !stderrors.As(err, &qb) || qb.Code != code {
		t.Fatalf("%s = %v, want code %v", what, err, code)
	}
}

// A declared node joins once with its credential and receives an identity
// for its tenant and name; the declaration records the join and never
// returns the secret.
func TestFleetNodeJoin_DeclareThenJoinOnce(t *testing.T) {
	t.Parallel()
	svc, issuer := newBoundFleetNodeJoin(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")

	declared, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "edge-1", DNSNames: []string{"edge-1.lan"}})
	if err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}
	if !strings.HasPrefix(declared.JoinToken, FleetJoinTokenPrefix) || declared.Declaration.TenantID != "acme" {
		t.Fatalf("declared = %+v, want an acme declaration with a join credential", declared)
	}
	if got := declared.Declaration.ExpiresAt.Sub(declared.Declaration.CreatedAt); got != DefaultFleetJoinTokenTTL {
		t.Fatalf("credential lifetime = %v, want %v", got, DefaultFleetJoinTokenTTL)
	}

	result, err := svc.JoinFleetNode(context.Background(), declared.JoinToken)
	if err != nil {
		t.Fatalf("JoinFleetNode: %v", err)
	}
	if result.TenantID != "acme" || result.Name != "edge-1" || result.CertificatePEM != "CERT-edge-1" || result.PrivateKeyPEM != "KEY-edge-1" || result.CAPEM != "CA" {
		t.Fatalf("join result = %+v", result)
	}
	req := issuer.reqs[0]
	if req.TenantID != "acme" || req.Hostname != "edge-1" || req.SPIFFETrustDomain != "example.org" ||
		req.Subject.OrganizationalUnit != DefaultFleetNodeCertOU || len(req.ExtraDNSNames) != 1 || req.ExtraDNSNames[0] != "edge-1.lan" {
		t.Fatalf("issued request = %+v", req)
	}

	_, err = svc.JoinFleetNode(context.Background(), declared.JoinToken)
	if !stderrors.Is(err, ErrFleetJoinCredentialInvalid) {
		t.Fatalf("second join = %v, want the credential refused", err)
	}
	if len(issuer.reqs) != 1 {
		t.Fatalf("issued %d identities, want 1", len(issuer.reqs))
	}

	got, err := svc.GetFleetNodeDeclaration(acme, "", "edge-1")
	if err != nil {
		t.Fatalf("GetFleetNodeDeclaration: %v", err)
	}
	if got.JoinedAt == nil || got.CertificateSerial != "1" {
		t.Fatalf("declaration after join = %+v, want joined with serial 1", got)
	}
}

// Of joins racing on one credential, exactly one receives an identity.
func TestFleetNodeJoin_ConcurrentJoinsOneWins(t *testing.T) {
	t.Parallel()
	svc, _ := newBoundFleetNodeJoin(t)
	declared, err := svc.DeclareFleetNode(tenantctx.WithTenant(context.Background(), "acme"), "", &DeclareFleetNodeRequest{Name: "edge-1"})
	if err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.JoinFleetNode(context.Background(), declared.JoinToken); err == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d joins succeeded, want 1", wins.Load())
	}
}

// Every credential that is not the declared one, or no longer valid, is the
// same refusal, and no identity is issued for it.
func TestFleetNodeJoin_RefusesBadCredentials(t *testing.T) {
	t.Parallel()
	svc, issuer := newBoundFleetNodeJoin(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	declared, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "edge-1"})
	if err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}
	tenant, name, secret, ok := decodeFleetJoinToken(declared.JoinToken)
	if !ok {
		t.Fatalf("the issued credential does not decode")
	}
	wrongSecret := append([]byte(nil), secret...)
	wrongSecret[0] ^= 0xff
	expired := func() string {
		d, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "edge-old", TTLSeconds: 1})
		if err != nil {
			t.Fatalf("DeclareFleetNode(edge-old): %v", err)
		}
		return d.JoinToken
	}()
	deleted := func() string {
		d, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "edge-gone"})
		if err != nil {
			t.Fatalf("DeclareFleetNode(edge-gone): %v", err)
		}
		if err := svc.DeleteFleetNodeDeclaration(acme, "", "edge-gone"); err != nil {
			t.Fatalf("DeleteFleetNodeDeclaration: %v", err)
		}
		return d.JoinToken
	}()
	svc.now = func() time.Time { return time.Now().Add(2 * time.Second) }

	for what, token := range map[string]string{
		"empty":           "",
		"no prefix":       strings.TrimPrefix(declared.JoinToken, FleetJoinTokenPrefix),
		"malformed":       FleetJoinTokenPrefix + "a.b",
		"wrong secret":    encodeFleetJoinToken(tenant, name, wrongSecret),
		"another tenant":  encodeFleetJoinToken("globex", name, secret),
		"another node":    encodeFleetJoinToken(tenant, "edge-2", secret),
		"expired":         expired,
		"deleted":         deleted,
		"short secret":    encodeFleetJoinToken(tenant, name, secret[:16]),
		"path in tenant":  encodeFleetJoinToken("acme/x", name, secret),
		"not a DNS label": encodeFleetJoinToken(tenant, "Edge_1", secret),
	} {
		_, err := svc.JoinFleetNode(context.Background(), token)
		if !stderrors.Is(err, ErrFleetJoinCredentialInvalid) {
			t.Errorf("join with %s credential = %v, want refused", what, err)
		}
		wantFleetJoinCode(t, "join with "+what+" credential", err, errors.ErrUnauthorized)
	}
	if len(issuer.reqs) != 0 {
		t.Fatalf("issued %d identities for refused credentials", len(issuer.reqs))
	}
	// The declared credential is still good: the refusals did not consume it.
	if _, err := svc.JoinFleetNode(context.Background(), declared.JoinToken); err != nil {
		t.Fatalf("join with the declared credential after refusals: %v", err)
	}
}

// A failed issue leaves the credential unused, so the node can retry.
func TestFleetNodeJoin_IssueFailureKeepsCredential(t *testing.T) {
	t.Parallel()
	svc, issuer := newBoundFleetNodeJoin(t)
	declared, err := svc.DeclareFleetNode(tenantctx.WithTenant(context.Background(), "acme"), "", &DeclareFleetNodeRequest{Name: "edge-1"})
	if err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}
	issuer.err = stderrors.New("ca offline")
	_, err = svc.JoinFleetNode(context.Background(), declared.JoinToken)
	wantFleetJoinCode(t, "join with the CA offline", err, errors.ErrInternal)
	if !strings.Contains(err.Error(), "ca offline") || !strings.Contains(err.Error(), "edge-1") {
		t.Fatalf("join error %q loses its cause or subject", err)
	}
	issuer.err = nil
	if _, err := svc.JoinFleetNode(context.Background(), declared.JoinToken); err != nil {
		t.Fatalf("retry after the CA came back: %v", err)
	}
}

// Declarations are confined to the caller's tenant: another tenant can
// neither name it, read it nor delete it.
func TestFleetNodeJoin_TenantConfinement(t *testing.T) {
	t.Parallel()
	svc, _ := newBoundFleetNodeJoin(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	globex := tenantctx.WithTenant(context.Background(), "globex")
	if _, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "edge-1"}); err != nil {
		t.Fatalf("DeclareFleetNode: %v", err)
	}
	if _, err := svc.DeclareFleetNode(globex, "acme", &DeclareFleetNodeRequest{Name: "edge-2"}); err == nil {
		t.Fatalf("globex declared a node in acme")
	}
	if _, err := svc.GetFleetNodeDeclaration(globex, "acme", "edge-1"); err == nil {
		t.Fatalf("globex read acme's declaration")
	}
	_, err := svc.GetFleetNodeDeclaration(globex, "", "edge-1")
	wantFleetJoinCode(t, "globex reads edge-1 in its own tenant", err, errors.ErrNotFound)
	if err := svc.DeleteFleetNodeDeclaration(globex, "acme", "edge-1"); err == nil {
		t.Fatalf("globex deleted acme's declaration")
	}
	if _, err := svc.DeclareFleetNode(context.Background(), "", &DeclareFleetNodeRequest{Name: "edge-3"}); err == nil {
		t.Fatalf("a caller with no tenant declared a node")
	}
	if _, err := svc.GetFleetNodeDeclaration(acme, "", "edge-1"); err != nil {
		t.Fatalf("acme's declaration was touched: %v", err)
	}
}

// Bad declarations are refused with a typed error and store nothing.
func TestFleetNodeJoin_DeclareRefusals(t *testing.T) {
	t.Parallel()
	svc, _ := newBoundFleetNodeJoin(t)
	acme := tenantctx.WithTenant(context.Background(), "acme")
	for what, req := range map[string]*DeclareFleetNodeRequest{
		"nil":            nil,
		"empty name":     {},
		"not a label":    {Name: "Edge_1"},
		"negative ttl":   {Name: "edge-1", TTLSeconds: -1},
		"ttl over max":   {Name: "edge-1", TTLSeconds: int64(MaxFleetJoinTokenTTL/time.Second) + 1},
		"bad dns name":   {Name: "edge-1", DNSNames: []string{"a b"}},
		"empty dns name": {Name: "edge-1", DNSNames: []string{""}},
	} {
		_, err := svc.DeclareFleetNode(acme, "", req)
		wantFleetJoinCode(t, "declare "+what, err, errors.ErrInvalidInput)
	}
	if _, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "edge-1"}); err != nil {
		t.Fatalf("DeclareFleetNode after refusals: %v", err)
	}
	_, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "edge-1"})
	wantFleetJoinCode(t, "declare twice", err, errors.ErrAlreadyExists)
	err = svc.DeleteFleetNodeDeclaration(acme, "", "edge-9")
	wantFleetJoinCode(t, "delete undeclared", err, errors.ErrNotFound)
}

// An unbound service refuses every verb, and binding refuses a store that
// cannot guard its writes or a missing issuer.
func TestFleetNodeJoin_Unbound(t *testing.T) {
	t.Parallel()
	svc := NewFleetNodeJoinService()
	acme := tenantctx.WithTenant(context.Background(), "acme")
	_, err := svc.DeclareFleetNode(acme, "", &DeclareFleetNodeRequest{Name: "edge-1"})
	wantFleetJoinCode(t, "declare unbound", err, errors.ErrUnavailable)
	_, err = svc.JoinFleetNode(context.Background(), "qbjoin_x")
	wantFleetJoinCode(t, "join unbound", err, errors.ErrUnavailable)

	binder := svc.(FleetNodeJoinBinder)
	if err := binder.BindFleetNodeJoin(nil, &recordingJoinIssuer{}, ""); !stderrors.Is(err, ErrFleetNodeJoinStoreUnguarded) {
		t.Fatalf("bind with no store = %v", err)
	}
	if err := binder.BindFleetNodeJoin(orchestration.NewMemoryTaskKV(), nil, ""); !stderrors.Is(err, ErrFleetNodeCertIssuerNilCA) {
		t.Fatalf("bind with no issuer = %v", err)
	}
}
