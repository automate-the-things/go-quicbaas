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

package iam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"strconv"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// =============================================================================
// Certificate binding -> qrdb mtls auth-factor enrollment
//
// PROBLEM THIS SOLVES
//
// Binding a client certificate to a user (the bootstrap admin PIV cert path and
// the SO-cert path in pkg/server/iam_init.go) wrote only the user-side
// thumbprint index. The UNIFIED login ceremony
// (go-qrdb pkg/auth.LoginResolver -> FactorStore.LookupByCredentialKey) resolves
// against a DIFFERENT store: qrdb's uint64-keyed UserAuthFactor store. A
// certificate bound through either path therefore had no resolvable factor and
// could never complete a CLI/SDK login — `auth login --method mtls` returned
// BEGIN 200 / FINISH 401 "factor not found" with a byte-perfect client
// certificate. This is the certificate-side twin of the WebAuthn registration
// gap closed by webauthn_factor_writethrough.go.
//
// LOOKUP KEY CONTRACT (must match the login path byte for byte)
//
// qrdb indexes a factor under hex(SHA-256(Credential)) — see
// go-qrdb pkg/service/user_auth_factor_service.go lookupKeyFor — and resolves a
// login with the SAME transform over the request's lookup key. Enrollment and
// login therefore have to agree on the raw credential BLOB, not on any encoding
// of it:
//
//	Credential     = SHA-256(cert.Raw)                  (raw 32 bytes)
//	SPKICredential = SHA-256(cert.RawSubjectPublicKeyInfo) (raw 32 bytes)
//
// which is exactly what pkg/service.LoginService.FinishLogin sends for an mtls
// factor: LookupKey = the SPKI digest (renewal-stable, tried first) and
// AltLookupKeys = [the cert-DER digest] (legacy). Note this is NOT the hex
// string the user-side PIV thumbprint index stores; that index is a separate
// user lookup consumed by the REST PIV login handler.
//
// TRANSACTIONAL BEHAVIOUR (deliberate choice: reorder, do not compensate)
//
// The invariant is: "a persisted certificate binding implies a login-resolvable
// qrdb factor". The callers therefore ENROLL FIRST and bind second:
//
//  1. Enroll the mtls factor (this type).
//  2. Persist the user-side cert binding + state transition.
//
// A failure in (1) leaves nothing written at all, so the operator-visible
// failure is a clean no-op. Enrolling second — with compensation — was rejected:
// undoing a factor requires a FORCE removal, and qrdb escalates a forced removal
// of a user's last active factor into disabling the user (see
// userAuthFactorService.Remove -> UserStateUpdater.SetUserActive). Taking a
// destructive, user-disabling action on a bootstrap error path is strictly worse
// than the residue of the chosen order: a factor whose credential is the exact
// certificate the operator configured, on a daemon whose startup then aborts.
//
// IDEMPOTENCY
//
// Re-binding the same certificate must not error. qrdb answers a duplicate
// enroll with FactorAlreadyExistsError; Enroll accepts that ONLY after
// confirming the existing factor belongs to the same user, so a certificate
// already enrolled to a DIFFERENT principal fails closed instead of silently
// reporting a binding that would authenticate somebody else.
// =============================================================================

// MTLSCredentialKey returns the canonical mtls/piv login lookup key for a
// certificate: SHA-256 over the certificate's DER encoding. It is the raw-byte
// counterpart of go-qrdb pkg/auth.CredentialKey(cert.Raw) and the SINGLE
// definition quicbaas uses on both the enrollment side (this package) and the
// login side (pkg/service.LoginService.FinishLogin). A nil certificate yields
// nil so callers fail on the typed validation error rather than on a panic.
func MTLSCredentialKey(cert *x509.Certificate) []byte {
	if cert == nil || len(cert.Raw) == 0 {
		return nil
	}
	sum := sha256.Sum256(cert.Raw)
	return sum[:]
}

// MTLSSPKICredentialKey returns the renewal-stable secondary lookup key for a
// certificate: SHA-256 over its SubjectPublicKeyInfo. It matches go-qrdb
// pkg/auth.SPKICredentialKey(cert), so a certificate renewed with the same
// keypair keeps resolving to its factor after the cert-DER digest changes.
func MTLSSPKICredentialKey(cert *x509.Certificate) []byte {
	if cert == nil || len(cert.RawSubjectPublicKeyInfo) == 0 {
		return nil
	}
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return sum[:]
}

// CertLoginFactorConfigError reports a missing dependency for certificate
// factor enrollment. It is returned at construction time so a misconfiguration
// surfaces at wiring time rather than mid-bootstrap.
type CertLoginFactorConfigError struct {
	// Field names the missing or invalid dependency.
	Field string
}

// Error implements error.
func (e *CertLoginFactorConfigError) Error() string {
	if e == nil || e.Field == "" {
		return "iam.certfactor: invalid configuration"
	}
	return "iam.certfactor: missing or invalid field: " + e.Field
}

// CertLoginFactorEnrollError reports that the mtls auth factor backing a
// certificate binding could not be enrolled — meaning the certificate would not
// be resolvable by the unified login ceremony. The binding fails closed with
// this error rather than persisting a certificate that cannot log in.
type CertLoginFactorEnrollError struct {
	// UserID is the qrdb numeric user the factor was being enrolled for.
	UserID uint64

	// Cause is the underlying enrollment failure.
	Cause error
}

// Error implements error.
func (e *CertLoginFactorEnrollError) Error() string {
	if e == nil {
		return "iam.certfactor: enrollment failed"
	}
	msg := "iam.certfactor: failed to enroll the bound certificate as an mtls login factor for user " +
		strconv.FormatUint(e.UserID, 10)
	if e.Cause != nil {
		return msg + ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the underlying cause for errors.Is / errors.As.
func (e *CertLoginFactorEnrollError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// CertLoginFactorRemoveError is returned when an enrolled certificate login
// factor cannot be revoked. The factor may still be active and able to log in.
type CertLoginFactorRemoveError struct {
	// FactorID identifies the factor that could not be revoked.
	FactorID string

	// Cause is the underlying revocation failure.
	Cause error
}

// Error implements the error interface.
func (e *CertLoginFactorRemoveError) Error() string {
	if e == nil {
		return "iam.certfactor: removal failed"
	}
	msg := "iam.certfactor: failed to revoke mtls login factor " + e.FactorID
	if e.Cause != nil {
		return msg + ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the underlying cause for errors.Is / errors.As.
func (e *CertLoginFactorRemoveError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// StrictUserAuthFactorLister is the fail-closed per-user factor
// enumeration. Unlike UserAuthFactorServicer.List, which skips a factor it
// cannot read and still answers with a nil error, ListStrict returns every
// factor (active and revoked) of userID or an error: an unreadable factor is
// an error, never a shorter list. A servicer offers it by implementing this
// interface alongside qrdbsdk.UserAuthFactorServicer.
type StrictUserAuthFactorLister interface {
	ListStrict(ctx context.Context, userID uint64) ([]*qrdbsdk.AuthFactor, error)
}

// ErrStrictFactorListingUnavailable is the cause of a
// CertLoginFactorEnumerationError when the auth-factor servicer has no
// strict per-user enumeration (it does not implement
// StrictUserAuthFactorLister). go-qrdb's UserAuthFactor service has none yet.
var ErrStrictFactorListingUnavailable = errors.New("iam.certfactor: the auth-factor store has no strict per-user factor enumeration")

// ErrActiveFactorCheckUnavailable is the cause of a
// CertLoginFactorEnumerationError when the auth-factor store has no
// fail-closed active-factor check (it does not implement
// qrdbsdk.ActiveFactorChecker).
var ErrActiveFactorCheckUnavailable = errors.New("iam.certfactor: the auth-factor store has no fail-closed active-factor check")

// CertLoginFactorEnumerationError reports that a user's auth factors could
// not be enumerated or checked completely, so superseded certificate login factors
// cannot be shown to be revoked. Nothing was revoked; the caller fails
// closed.
type CertLoginFactorEnumerationError struct {
	// UserID is the qrdb numeric user whose factors were being enumerated.
	UserID uint64

	// Cause is the enumeration or check failure,
	// ErrStrictFactorListingUnavailable or ErrActiveFactorCheckUnavailable.
	Cause error
}

// Error implements error.
func (e *CertLoginFactorEnumerationError) Error() string {
	if e == nil {
		return "iam.certfactor: factor enumeration failed"
	}
	msg := "iam.certfactor: cannot enumerate every auth factor of user " +
		strconv.FormatUint(e.UserID, 10) + " to revoke superseded mtls login factors"
	if e.Cause != nil {
		return msg + ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the underlying cause for errors.Is / errors.As.
func (e *CertLoginFactorEnumerationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// CertLoginFactorOwnerMismatchError reports that the certificate being bound is
// already enrolled as a login factor for a DIFFERENT user. Accepting the binding
// would advertise a credential that authenticates somebody else, so enrollment
// fails closed.
type CertLoginFactorOwnerMismatchError struct {
	// RequestedUserID is the user the binding was requested for.
	RequestedUserID uint64

	// EnrolledUserID is the user the existing factor belongs to.
	EnrolledUserID uint64

	// FactorID is the existing factor's identifier.
	FactorID string
}

// Error implements error.
func (e *CertLoginFactorOwnerMismatchError) Error() string {
	if e == nil {
		return "iam.certfactor: certificate already enrolled for another user"
	}
	return "iam.certfactor: certificate is already enrolled as login factor " + e.FactorID +
		" for user " + strconv.FormatUint(e.EnrolledUserID, 10) +
		", refusing to bind it to user " + strconv.FormatUint(e.RequestedUserID, 10)
}

// CertLoginFactorEnrollment describes one certificate-to-user binding that must
// become resolvable by the unified login ceremony.
type CertLoginFactorEnrollment struct {
	// UserID is the qrdb numeric id of the principal the certificate
	// authenticates. Required.
	UserID uint64

	// Certificate is the bound client certificate. Required.
	Certificate *x509.Certificate

	// Label is the operator-visible display name recorded on the factor
	// (shown by `quicbaas auth factor list`). Optional.
	Label string

	// Metadata carries non-secret provenance for the factor (binding source,
	// tenant, certificate subject/serial). It never carries key material.
	// Optional.
	Metadata map[string]string
}

// CertLoginFactorEnrollResult identifies the login factor an enrollment left
// in place.
type CertLoginFactorEnrollResult struct {
	// FactorID is the qrdb id of the certificate's mtls login factor.
	FactorID string

	// Created reports whether this enrollment created the factor. It is false
	// when the same certificate was already enrolled for the same user, so a
	// caller undoing a failed operation knows the factor is not its to remove.
	Created bool
}

// CertLoginFactorEnroller enrolls the qrdb mtls auth factor that makes a
// certificate binding resolvable by the unified login ceremony. It is the single
// place quicbaas derives certificate factor credentials, so the bootstrap PIV
// path and the SO-cert path cannot drift apart from each other or from the login
// resolver.
//
// The factor type is always mtls: mtls is the login method a bound client
// certificate authenticates with (`quicbaas auth login --method mtls`), and the
// server derives the lookup key from the verified TLS peer certificate. A piv
// factor is a distinct credential proven by an on-card signature and is enrolled
// by the PIV enrollment ceremony, not by a certificate binding.
type CertLoginFactorEnroller struct {
	factors qrdbsdk.UserAuthFactorServicer
}

// NewCertLoginFactorEnroller constructs an enroller over the qrdb user-side
// auth-factor service — the SAME store go-qrdb's LoginResolver reads. A nil
// service is rejected: it would silently reproduce the split-store bug this
// type exists to close.
func NewCertLoginFactorEnroller(factors qrdbsdk.UserAuthFactorServicer) (*CertLoginFactorEnroller, error) {
	if factors == nil {
		return nil, &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	return &CertLoginFactorEnroller{factors: factors}, nil
}

// Enroll registers the certificate as an mtls login factor for the user. It is
// idempotent: re-enrolling the same certificate for the same user succeeds
// without writing a duplicate, and the result reports Created=false. See the
// package commentary above for the ordering contract callers must honour (enroll
// BEFORE persisting the binding).
func (e *CertLoginFactorEnroller) Enroll(ctx context.Context, enrollment CertLoginFactorEnrollment) (CertLoginFactorEnrollResult, error) {
	if e == nil || e.factors == nil {
		return CertLoginFactorEnrollResult{}, &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	if enrollment.UserID == 0 {
		return CertLoginFactorEnrollResult{}, &CertLoginFactorConfigError{Field: "UserID"}
	}
	credential := MTLSCredentialKey(enrollment.Certificate)
	if len(credential) == 0 {
		return CertLoginFactorEnrollResult{}, &CertLoginFactorConfigError{Field: "Certificate"}
	}

	factor := &qrdbsdk.AuthFactor{
		UserID:         enrollment.UserID,
		Type:           qrdbsdk.AuthFactorMTLS,
		Label:          enrollment.Label,
		Credential:     credential,
		SPKICredential: MTLSSPKICredentialKey(enrollment.Certificate),
		Metadata:       enrollment.Metadata,
		CreatedBy:      qrdbsdk.FactorCreatedByAdmin,
	}

	err := e.factors.Add(ctx, enrollment.UserID, factor)
	if err == nil {
		return e.createdResult(ctx, enrollment.UserID, factor)
	}
	if !errors.Is(err, qrdbsdk.ErrFactorAlreadyExists) {
		return CertLoginFactorEnrollResult{}, &CertLoginFactorEnrollError{UserID: enrollment.UserID, Cause: err}
	}
	factorID, err := e.confirmOwnership(ctx, enrollment.UserID, factor)
	if err != nil {
		return CertLoginFactorEnrollResult{}, err
	}
	return CertLoginFactorEnrollResult{FactorID: factorID}, nil
}

// createdResult reports the factor Add just created. qrdb writes the id it
// generates back onto the factor; when it does not, the id is read back through
// the credential index so a caller can always revoke what it created.
func (e *CertLoginFactorEnroller) createdResult(ctx context.Context, userID uint64, factor *qrdbsdk.AuthFactor) (CertLoginFactorEnrollResult, error) {
	if factor.ID != "" {
		return CertLoginFactorEnrollResult{FactorID: factor.ID, Created: true}, nil
	}
	stored, err := e.factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, factor.Credential)
	if err != nil || stored == nil {
		return CertLoginFactorEnrollResult{}, &CertLoginFactorEnrollError{UserID: userID, Cause: err}
	}
	return CertLoginFactorEnrollResult{FactorID: stored.ID, Created: true}, nil
}

// Remove revokes the login factor with the given id. It forces the removal
// because the factor may be the user's only one: a caller undoing an activation
// must be able to revoke the factor that activation created.
func (e *CertLoginFactorEnroller) Remove(ctx context.Context, factorID string) error {
	if e == nil || e.factors == nil {
		return &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	if factorID == "" {
		return &CertLoginFactorConfigError{Field: "FactorID"}
	}
	if err := e.factors.Remove(ctx, factorID, true); err != nil {
		return &CertLoginFactorRemoveError{FactorID: factorID, Cause: err}
	}
	return nil
}

// RevokeSupersededCertFactors revokes every active mtls login factor of
// userID that bindingSource created for a certificate other than current.
// A factor whose cert credential or SPKI credential is current's stays: it
// is the current certificate's own factor (a renewal over the same key
// shares its SPKI credential). Any listing or revocation failure is
// returned, so a caller can fail closed rather than leave an older
// certificate able to log in.
//
// The factors are enumerated only through StrictUserAuthFactorLister. The
// servicer's List skips a factor it cannot read and still returns a nil
// error, so a superseded factor unreadable at that moment would never be
// revoked and could log in again once the read recovers. A servicer without
// a strict enumeration, or a strict enumeration that fails, returns a
// *CertLoginFactorEnumerationError before anything is revoked.
func (e *CertLoginFactorEnroller) RevokeSupersededCertFactors(ctx context.Context, userID uint64, current *x509.Certificate, bindingSource string) error {
	if e == nil || e.factors == nil {
		return &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	if userID == 0 {
		return &CertLoginFactorConfigError{Field: "UserID"}
	}
	if len(MTLSCredentialKey(current)) == 0 {
		return &CertLoginFactorConfigError{Field: "Certificate"}
	}
	if bindingSource == "" {
		return &CertLoginFactorConfigError{Field: "BindingSource"}
	}
	sweep, err := e.PrepareSupersededSweep(ctx, userID, bindingSource)
	if err != nil {
		return err
	}
	return sweep.Revoke(ctx, current)
}

// SupersededCertSweep is a complete enumeration of one user's factors, taken
// by the store that will be swept. Only PrepareSupersededSweep makes a usable
// one; the zero value refuses to sweep.
//
// A caller that changes a credential before it sweeps prepares the sweep
// first, so the sweep cannot fail on a second enumeration after the change.
type SupersededCertSweep struct {
	enroller      *CertLoginFactorEnroller
	userID        uint64
	bindingSource string
	tenant        string
	tenantBound   bool
	factors       []*qrdbsdk.AuthFactor
}

// PrepareSupersededSweep enumerates every factor of userID with ListStrict
// and returns the sweep of those bindingSource created. An enumeration that
// fails, or a servicer without a strict one, returns ListStrict's
// *CertLoginFactorEnumerationError. It revokes nothing.
func (e *CertLoginFactorEnroller) PrepareSupersededSweep(ctx context.Context, userID uint64, bindingSource string) (*SupersededCertSweep, error) {
	if e == nil || e.factors == nil {
		return nil, &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	if userID == 0 {
		return nil, &CertLoginFactorConfigError{Field: "UserID"}
	}
	if bindingSource == "" {
		return nil, &CertLoginFactorConfigError{Field: "BindingSource"}
	}
	factors, err := e.ListStrict(ctx, userID)
	if err != nil {
		return nil, err
	}
	tenant, bound := qrdbsdk.TenantFromContext(ctx)
	return &SupersededCertSweep{
		enroller:      e,
		userID:        userID,
		bindingSource: bindingSource,
		tenant:        tenant,
		tenantBound:   bound,
		factors:       factors,
	}, nil
}

// Revoke revokes every active mtls login factor of the prepared enumeration
// that the sweep's binding source created for a certificate other than
// current. A factor of the enumeration that has been revoked since (qrdb
// answers *qrdbsdk.FactorRevokedError) is already what the sweep wants and is
// skipped; any other revocation failure is returned. A sweep that
// PrepareSupersededSweep did not make, and a ctx of another tenant than the
// prepared one, are refused before anything is revoked.
func (s *SupersededCertSweep) Revoke(ctx context.Context, current *x509.Certificate) error {
	if s == nil || s.enroller == nil || s.enroller.factors == nil || s.userID == 0 || s.bindingSource == "" {
		return &CertLoginFactorConfigError{Field: "SupersededCertSweep"}
	}
	if tenant, bound := qrdbsdk.TenantFromContext(ctx); tenant != s.tenant || bound != s.tenantBound {
		return &CertLoginFactorConfigError{Field: "Tenant"}
	}
	certKey := MTLSCredentialKey(current)
	if len(certKey) == 0 {
		return &CertLoginFactorConfigError{Field: "Certificate"}
	}
	spkiKey := MTLSSPKICredentialKey(current)
	for _, f := range s.factors {
		if f == nil || !f.IsActive() || f.Type != qrdbsdk.AuthFactorMTLS || f.UserID != s.userID || f.Metadata["binding_source"] != s.bindingSource {
			continue
		}
		if bytes.Equal(f.Credential, certKey) || (len(f.SPKICredential) > 0 && bytes.Equal(f.SPKICredential, spkiKey)) {
			continue
		}
		// Non-forced: the current factor is active, so a refusal as the
		// user's last factor means something is wrong and must fail.
		if err := s.enroller.factors.Remove(ctx, f.ID, false); err != nil {
			if errors.As(err, new(*qrdbsdk.FactorRevokedError)) {
				continue
			}
			return &CertLoginFactorRemoveError{FactorID: f.ID, Cause: err}
		}
	}
	return nil
}

// ListStrict implements StrictUserAuthFactorLister over the enroller's
// servicer: every factor (active and revoked) of userID, or a
// *CertLoginFactorEnumerationError. A servicer without a strict enumeration
// fails with ErrStrictFactorListingUnavailable as the cause; it never falls
// back to the lenient List. A caller that must not change a credential it
// cannot later sweep enumerates with this first.
func (e *CertLoginFactorEnroller) ListStrict(ctx context.Context, userID uint64) ([]*qrdbsdk.AuthFactor, error) {
	if e == nil || e.factors == nil {
		return nil, &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	if userID == 0 {
		return nil, &CertLoginFactorConfigError{Field: "UserID"}
	}
	strict, ok := e.factors.(StrictUserAuthFactorLister)
	if !ok {
		return nil, &CertLoginFactorEnumerationError{UserID: userID, Cause: ErrStrictFactorListingUnavailable}
	}
	factors, err := strict.ListStrict(ctx, userID)
	if err != nil {
		return nil, &CertLoginFactorEnumerationError{UserID: userID, Cause: err}
	}
	return factors, nil
}

// HasActiveFactor reports whether userID has an active auth factor of any
// type, from the servicer's own fail-closed check (qrdbsdk.ActiveFactorChecker).
// A servicer without that check, or a check that fails, returns false and a
// *CertLoginFactorEnumerationError: the answer is unknown and the caller fails
// closed. It never falls back to the lenient List.
func (e *CertLoginFactorEnroller) HasActiveFactor(ctx context.Context, userID uint64) (bool, error) {
	if e == nil || e.factors == nil {
		return false, &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	if userID == 0 {
		return false, &CertLoginFactorConfigError{Field: "UserID"}
	}
	checker, ok := e.factors.(qrdbsdk.ActiveFactorChecker)
	if !ok {
		return false, &CertLoginFactorEnumerationError{UserID: userID, Cause: ErrActiveFactorCheckUnavailable}
	}
	active, err := checker.HasActiveFactor(ctx, userID)
	if err != nil {
		return false, &CertLoginFactorEnumerationError{UserID: userID, Cause: err}
	}
	return active, nil
}

// RevokeBoundCertFactor revokes the mtls login factor indexed under the SPKI
// key the canonical thumbprint names (base64url of SHA-256(SPKI)), by a point
// lookup that fails closed: unlike List, which may skip an unreadable factor,
// a lookup that cannot read the factor returns an error. An empty thumbprint
// (nothing bound), a missing factor and an already revoked one are not errors.
// The factor must belong to userID. The revocation is not forced: the caller
// enrolls the successor factor first, so the bound factor is never the user's
// last, and qrdb escalates a forced removal of a last factor into disabling
// the user. A refusal as the last factor therefore fails the call.
func (e *CertLoginFactorEnroller) RevokeBoundCertFactor(ctx context.Context, userID uint64, thumbprint string) error {
	if e == nil || e.factors == nil {
		return &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	if userID == 0 {
		return &CertLoginFactorConfigError{Field: "UserID"}
	}
	if thumbprint == "" {
		return nil
	}
	key, err := base64.RawURLEncoding.DecodeString(thumbprint)
	if err != nil || len(key) != sha256.Size {
		return &CertLoginFactorConfigError{Field: "Thumbprint"}
	}
	f, err := e.factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, key)
	if err != nil {
		if errors.Is(err, qrdbsdk.ErrFactorNotFound) || errors.As(err, new(*qrdbsdk.FactorRevokedError)) {
			return nil
		}
		return &CertLoginFactorRemoveError{Cause: err}
	}
	if f == nil {
		return nil
	}
	if f.UserID != userID {
		return &CertLoginFactorOwnerMismatchError{RequestedUserID: userID, EnrolledUserID: f.UserID, FactorID: f.ID}
	}
	if err := e.factors.Remove(ctx, f.ID, false); err != nil {
		return &CertLoginFactorRemoveError{FactorID: f.ID, Cause: err}
	}
	return nil
}

// CheckOwner returns a *CertLoginFactorOwnerMismatchError when cert is already
// enrolled as another user's login factor. It writes nothing, so a caller can
// reject a certificate Enroll would refuse before it takes an irreversible
// step. A failed lookup is not evidence of another owner: Enroll, which fails
// closed, remains the enforcement point.
func (e *CertLoginFactorEnroller) CheckOwner(ctx context.Context, userID uint64, cert *x509.Certificate) error {
	if e == nil || e.factors == nil {
		return &CertLoginFactorConfigError{Field: "UserAuthFactorServicer"}
	}
	for _, key := range [][]byte{MTLSCredentialKey(cert), MTLSSPKICredentialKey(cert)} {
		if len(key) == 0 {
			continue
		}
		existing, err := e.factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, key)
		if err != nil || existing == nil {
			continue
		}
		if existing.UserID != userID {
			return &CertLoginFactorOwnerMismatchError{
				RequestedUserID: userID,
				EnrolledUserID:  existing.UserID,
				FactorID:        existing.ID,
			}
		}
	}
	return nil
}

// confirmOwnership resolves the factor that already holds this certificate's
// credential and accepts the duplicate ONLY when it belongs to the requesting
// user. Both indexed keys are probed because qrdb reports a collision on either
// the cert-DER credential or the renewal-stable SPKI credential.
func (e *CertLoginFactorEnroller) confirmOwnership(ctx context.Context, userID uint64, factor *qrdbsdk.AuthFactor) (string, error) {
	keys := [][]byte{factor.Credential}
	if len(factor.SPKICredential) > 0 {
		keys = append(keys, factor.SPKICredential)
	}
	var lastErr error
	for _, key := range keys {
		existing, err := e.factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, key)
		if err != nil {
			lastErr = err
			continue
		}
		if existing == nil {
			continue
		}
		if existing.UserID != userID {
			return "", &CertLoginFactorOwnerMismatchError{
				RequestedUserID: userID,
				EnrolledUserID:  existing.UserID,
				FactorID:        existing.ID,
			}
		}
		// Same certificate, same user: the login-resolvable factor already
		// exists, so the binding is complete.
		return existing.ID, nil
	}
	// qrdb reported a duplicate but the record cannot be read back (e.g. the
	// existing factor is revoked, which leaves its index entry in place). Fail
	// closed — a binding whose factor cannot be resolved is the exact defect
	// this enrollment exists to prevent.
	return "", &CertLoginFactorEnrollError{UserID: userID, Cause: lastErr}
}
