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

package iam

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	// clientKeySetMaxBytes bounds a client's JWK Set, registered or fetched.
	clientKeySetMaxBytes = 64 << 10

	// clientKeySetURIMaxLength bounds a registered jwks_uri.
	clientKeySetURIMaxLength = 2048
)

// Audit actions of a client's certificates.
const (
	auditActionClientCertificatesSet     = "client_certificates_set"
	auditActionClientCertificatesChanged = "client_certificates_changed"
)

// ClientCertificateVerifier decides whether a certificate is one of the
// certificates of a self_signed_tls_client_auth client (RFC 8705 §2.2).
type ClientCertificateVerifier struct {
	now     func() time.Time
	keySets *clientKeySets
}

// NewClientCertificateVerifier creates a ClientCertificateVerifier. It keeps
// the sets it reads from a jwks_uri in memory, so callers keep one. It reads a
// jwks_uri through transport alone; without one, a client that has only a
// jwks_uri is refused and nothing is sent.
func NewClientCertificateVerifier(transport ClientKeySetTransport) *ClientCertificateVerifier {
	return &ClientCertificateVerifier{now: time.Now, keySets: newClientKeySets(time.Now, transport, nil)}
}

// Verify returns nil when cert equals one of app's registered certificates and
// is within its validity period. The certificates are those of the registered
// jwks, or of the set read from the registered jwks_uri. A client stored with a
// pinned thumbprint and no set has the one certificate the thumbprint names.
func (v *ClientCertificateVerifier) Verify(ctx context.Context, app *Application, cert *x509.Certificate) error {
	if cert == nil {
		return ErrMTLSNoCertificate
	}
	switch {
	case app.JWKS != "":
		certs, err := registeredKeySetCertificates(app.JWKS)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(certs, cert.Equal) {
			return ErrMTLSThumbprintMismatch
		}
	case app.JWKSURI != "":
		if err := v.keySets.verify(ctx, app.JWKSURI, cert); err != nil {
			return err
		}
	case app.MTLSCertThumbprint != "":
		if CertThumbprintS256(cert) != app.MTLSCertThumbprint {
			return ErrMTLSThumbprintMismatch
		}
	default:
		return ErrMTLSThumbprintNotPinned
	}
	if now := v.now(); now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return ErrMTLSCertOutsideValidity
	}
	return nil
}

// registeredKeySetCertificates returns the certificate of each key of a
// registered jwks. A key without a certificate could never let the client in,
// so the whole set is refused for it.
func registeredKeySetCertificates(jwks string) ([]*x509.Certificate, error) {
	keys, err := decodeKeySet([]byte(jwks))
	if err != nil {
		return nil, err
	}
	certs := make([]*x509.Certificate, 0, len(keys))
	for _, raw := range keys {
		cert, err := keyCertificate(raw)
		if err != nil {
			return nil, err
		}
		certs = append(certs, cert)
	}
	return certs, nil
}

// decodeKeySet splits a JWK Set into its keys, of which there is at least one.
func decodeKeySet(raw []byte) ([]json.RawMessage, error) {
	if len(raw) > clientKeySetMaxBytes {
		return nil, &AppJWKSError{Reason: "the set is too large"}
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, &AppJWKSError{Reason: "not a JWK Set", Cause: err}
	}
	if len(set.Keys) == 0 {
		return nil, &AppJWKSError{Reason: "the set has no keys"}
	}
	return set.Keys, nil
}

// keyCertificate returns the certificate of one key: the first of its x5c,
// which RFC 7517 §4.7 requires to hold the key itself.
func keyCertificate(raw json.RawMessage) (*x509.Certificate, error) {
	var key jose.JSONWebKey
	if err := json.Unmarshal(raw, &key); err != nil {
		return nil, &AppJWKSError{Reason: "malformed key", Cause: err}
	}
	if !key.IsPublic() {
		return nil, &AppJWKSError{Reason: "a key is not a public key"}
	}
	if len(key.Certificates) == 0 {
		return nil, &AppJWKSError{Reason: "a key carries no certificate in x5c"}
	}
	return key.Certificates[0], nil
}

// validateClientKeySet checks the jwks and jwks_uri a client of the given
// method is to be stored with.
func validateClientKeySet(method, jwks, jwksURI string) error {
	if jwks == "" && jwksURI == "" {
		return nil
	}
	if jwks != "" && jwksURI != "" {
		return ErrAppJWKSAndURI
	}
	if method != AuthMethodSelfSignedTLSClientAuth {
		field := "jwks"
		if jwksURI != "" {
			field = "jwks_uri"
		}
		return &AppKeySetMethodError{Fields: []string{field}, Method: method}
	}
	if jwksURI != "" {
		return validateJWKSURI(jwksURI)
	}
	_, err := registeredKeySetCertificates(jwks)
	return err
}

// validateJWKSURI accepts an https address with a host, and without user
// information or a fragment.
func validateJWKSURI(raw string) error {
	if len(raw) > clientKeySetURIMaxLength {
		return ErrAppJWKSURIInvalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return ErrAppJWKSURIInvalid
	}
	return nil
}

// redactJWKSURI returns raw without user information, query and fragment, and
// the hex SHA-256 digest of raw whole. An address that does not parse is
// recorded by its digest alone.
func redactJWKSURI(raw string) (address, digest string) {
	sum := sha256.Sum256([]byte(raw))
	digest = hex.EncodeToString(sum[:])
	u, err := url.Parse(raw)
	if err != nil {
		return "", digest
	}
	redacted := url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path, RawPath: u.RawPath}
	return redacted.String(), digest
}

// clientCertificates is the part of an application that says which
// certificates its client has.
type clientCertificates struct {
	jwks       string
	jwksURI    string
	thumbprint string
}

func clientCertificatesOf(app *Application) clientCertificates {
	return clientCertificates{jwks: app.JWKS, jwksURI: app.JWKSURI, thumbprint: app.MTLSCertThumbprint}
}

// changedFields names the fields in which c differs from before.
func (c clientCertificates) changedFields(before clientCertificates) []string {
	var fields []string
	if c.jwks != before.jwks {
		fields = append(fields, "jwks")
	}
	if c.jwksURI != before.jwksURI {
		fields = append(fields, "jwks_uri")
	}
	if c.thumbprint != before.thumbprint {
		fields = append(fields, "mtls_cert_thumbprint")
	}
	return fields
}

// clientCertificatesEvent returns the attempt record of setting or changing
// the certificates of app's client, or nil when they are as they were before
// or no audit logger is configured. It is pending: the record that resolves
// it states whether the change was committed.
func (m *AppManager) clientCertificatesEvent(ctx context.Context, action string, app *Application, before clientCertificates) *AuditEvent {
	after := clientCertificatesOf(app)
	changed := after.changedFields(before)
	if m.auditLogger == nil || len(changed) == 0 {
		return nil
	}

	details := map[string]interface{}{
		"changed":                    changed,
		"token_endpoint_auth_method": app.TokenEndpointAuthMethod,
	}
	if app.JWKSURI != "" {
		// The address may carry a credential in its query (a signed URL, an
		// access token): the event keeps the address without it, and a digest
		// that tells one full address from another.
		details["jwks_uri"], details["jwks_uri_sha256"] = redactJWKSURI(app.JWKSURI)
	}
	var thumbprints []string
	if app.JWKS != "" {
		// The set was checked before it was stored.
		certs, _ := registeredKeySetCertificates(app.JWKS)
		for _, cert := range certs {
			thumbprints = append(thumbprints, CertThumbprintS256(cert))
		}
	} else if app.MTLSCertThumbprint != "" {
		thumbprints = []string{app.MTLSCertThumbprint}
	}
	if len(thumbprints) > 0 {
		details["certificate_thumbprints"] = thumbprints
	}

	event := &AuditEvent{
		TenantID:  app.TenantID,
		Timestamp: time.Now().UTC(),
		EventType: AuditEventAppEvent,
		Category:  AuditCategorySecurity,
		Action:    action,
		Outcome:   AuditOutcomePending,
		Resource:  &AuditResource{Type: "application", ID: app.ClientID},
		Details:   details,
	}
	if identity := grantorIdentity(ctx); identity != nil {
		event.Actor = &AuditActor{UserID: identity.Subject, Roles: identity.Roles}
	}
	return event
}

// recordClientCertificates writes the attempt record event, when there is
// one, to the audit sink before the change it records is committed. A
// credential change is never committed without its record: a sink failure is
// returned, nothing is written, and a retry records the attempt and the change
// again.
func (m *AppManager) recordClientCertificates(ctx context.Context, event *AuditEvent) error {
	if event == nil {
		return nil
	}
	id, err := generateAuditLogID()
	if err != nil {
		return &IAMContextError{Message: "the certificate change was not made: its audit event was not recorded", Cause: err}
	}
	event.ID = id
	if err := m.auditLogger.Log(ctx, event); err != nil {
		return &IAMContextError{Message: "the certificate change was not made: its audit event was not recorded", Cause: err}
	}
	return nil
}

// resolveClientCertificates follows the attempt record event with the record
// that states its result: the same action and resource, a fresh event ID, the
// outcome, and the attempt's ID in Details["resolves_event_id"]. A failure
// names its cause. It is best effort: the change is committed or refused
// already, and a sink failure here neither undoes it nor reports it failed.
func (m *AppManager) resolveClientCertificates(ctx context.Context, event *AuditEvent, outcome AuditOutcome, failure string) {
	if event == nil {
		return
	}
	id, err := generateAuditLogID()
	if err != nil {
		return
	}
	resolved := *event
	resolved.ID = id
	resolved.Timestamp = time.Now().UTC()
	resolved.Outcome = outcome
	resolved.Details = maps.Clone(event.Details)
	resolved.Details["resolves_event_id"] = event.ID
	if failure != "" {
		resolved.Details["failure"] = failure
	}
	_ = m.auditLogger.Log(context.WithoutCancel(ctx), &resolved)
}
