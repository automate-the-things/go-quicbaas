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

// This file lives in the external test package so it can use the shared
// testutil doubles (pkg/testutil imports pkg/iam, so an in-package test cannot).
package iam_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

const testAdminQRDBUserID uint64 = 4242

// newTestCert issues a self-signed certificate. Passing a shared key models a
// certificate RENEWAL: a new DER (new cert credential) over the same public key
// (same SPKI credential).
func newTestCert(t *testing.T, commonName string, key *ecdsa.PrivateKey) *x509.Certificate {
	t.Helper()
	if key == nil {
		var err error
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 64))
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return cert
}

func newTestEnroller(t *testing.T) (*iam.CertLoginFactorEnroller, *testutil.MemoryUserAuthFactors) {
	t.Helper()
	factors := testutil.NewMemoryUserAuthFactors()
	enroller, err := iam.NewCertLoginFactorEnroller(factors)
	if err != nil {
		t.Fatalf("NewCertLoginFactorEnroller: %v", err)
	}
	return enroller, factors
}

// ---------------------------------------------------------------------------
// Credential key derivation
// ---------------------------------------------------------------------------

// TestMTLSCredentialKeys_MatchTheLoginResolverContract pins the exact blobs the
// login ceremony resolves with. pkg/service.LoginService.FinishLogin sends
// SHA-256(SPKI) as LookupKey and SHA-256(cert.Raw) as the alternate key; the
// enrolled factor must carry the identical bytes or the lookup misses.
func TestMTLSCredentialKeys_MatchTheLoginResolverContract(t *testing.T) {
	cert := newTestCert(t, "admin", nil)

	wantCert := sha256.Sum256(cert.Raw)
	if got := iam.MTLSCredentialKey(cert); !bytes.Equal(got, wantCert[:]) {
		t.Fatalf("MTLSCredentialKey = %x, want SHA-256(cert.Raw) %x", got, wantCert)
	}

	wantSPKI := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	if got := iam.MTLSSPKICredentialKey(cert); !bytes.Equal(got, wantSPKI[:]) {
		t.Fatalf("MTLSSPKICredentialKey = %x, want SHA-256(SPKI) %x", got, wantSPKI)
	}

	if bytes.Equal(wantCert[:], wantSPKI[:]) {
		t.Fatal("the cert-DER and SPKI digests must differ — they are different algorithms over different inputs")
	}
}

// TestMTLSCredentialKeys_RejectUnusableCertificates ensures a nil or
// content-free certificate yields nil rather than a digest over nothing, so the
// caller fails on the typed validation error instead of enrolling a garbage key.
func TestMTLSCredentialKeys_RejectUnusableCertificates(t *testing.T) {
	tests := []struct {
		name string
		cert *x509.Certificate
	}{
		{name: "nil certificate", cert: nil},
		{name: "empty certificate", cert: &x509.Certificate{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := iam.MTLSCredentialKey(tt.cert); got != nil {
				t.Fatalf("MTLSCredentialKey = %x, want nil", got)
			}
			if got := iam.MTLSSPKICredentialKey(tt.cert); got != nil {
				t.Fatalf("MTLSSPKICredentialKey = %x, want nil", got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Enrollment
// ---------------------------------------------------------------------------

// TestCertLoginFactorEnroller_EnrollMakesTheCertificateLoginResolvable is the
// regression guard for the bug this type closes: before it, binding a
// certificate wrote only the user-side thumbprint and `auth login --method mtls`
// answered "factor not found". The factor must resolve under BOTH keys the
// login path sends.
func TestCertLoginFactorEnroller_EnrollMakesTheCertificateLoginResolvable(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	cert := newTestCert(t, "admin", nil)
	ctx := context.Background()

	_, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{
		UserID:      testAdminQRDBUserID,
		Certificate: cert,
		Label:       "admin certificate (admin)",
		Metadata:    map[string]string{"binding_source": "bootstrap_admin_cert"},
	})
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}

	// The renewal-stable SPKI key is the one FinishLogin sends first.
	bySPKI, err := factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSSPKICredentialKey(cert))
	if err != nil {
		t.Fatalf("lookup by SPKI key: %v (a failure here means mtls login would answer 'factor not found')", err)
	}
	if bySPKI.UserID != testAdminQRDBUserID {
		t.Fatalf("factor bound to user %d, want %d", bySPKI.UserID, testAdminQRDBUserID)
	}
	if bySPKI.Type != qrdbsdk.AuthFactorMTLS {
		t.Fatalf("factor type = %q, want %q", bySPKI.Type, qrdbsdk.AuthFactorMTLS)
	}
	if bySPKI.CreatedBy != qrdbsdk.FactorCreatedByAdmin {
		t.Fatalf("factor provenance = %q, want %q", bySPKI.CreatedBy, qrdbsdk.FactorCreatedByAdmin)
	}
	if bySPKI.Label != "admin certificate (admin)" {
		t.Fatalf("factor label = %q, want the operator-visible label", bySPKI.Label)
	}
	if bySPKI.Metadata["binding_source"] != "bootstrap_admin_cert" {
		t.Fatalf("factor metadata lost the binding provenance: %v", bySPKI.Metadata)
	}

	// The legacy cert-DER key is the alternate key FinishLogin sends.
	byCert, err := factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSCredentialKey(cert))
	if err != nil {
		t.Fatalf("lookup by cert-DER key: %v", err)
	}
	if byCert.ID != bySPKI.ID {
		t.Fatalf("the two lookup keys resolved different factors (%q vs %q)", byCert.ID, bySPKI.ID)
	}
}

// TestCertLoginFactorEnroller_EnrollIsIdempotent ensures re-binding the SAME
// certificate to the SAME user succeeds without a duplicate. The bootstrap path
// re-runs across restarts and ceremonies, so a second bind must not fail.
func TestCertLoginFactorEnroller_EnrollIsIdempotent(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	cert := newTestCert(t, "admin", nil)
	ctx := context.Background()

	enrollment := iam.CertLoginFactorEnrollment{UserID: testAdminQRDBUserID, Certificate: cert}
	first, err := enroller.Enroll(ctx, enrollment)
	if err != nil {
		t.Fatalf("first Enroll: %v", err)
	}
	if !first.Created || first.FactorID == "" {
		t.Fatalf("first Enroll result = %+v, want a created factor with an id", first)
	}
	second, err := enroller.Enroll(ctx, enrollment)
	if err != nil {
		t.Fatalf("second Enroll must be idempotent, got: %v", err)
	}
	// A re-enrollment must not claim the factor: a caller undoing its own
	// failed operation would otherwise revoke a factor it did not create.
	if second.Created || second.FactorID != first.FactorID {
		t.Fatalf("second Enroll result = %+v, want the existing factor %q, not created", second, first.FactorID)
	}

	list, err := factors.List(ctx, testAdminQRDBUserID)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d factors after re-enrolling the same certificate, want exactly 1", len(list))
	}
}

// TestCertLoginFactorEnroller_RemoveRevokesTheFactor ensures Remove revokes the
// factor so the certificate no longer resolves at login.
func TestCertLoginFactorEnroller_RemoveRevokesTheFactor(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	cert := newTestCert(t, "admin", nil)
	ctx := context.Background()

	result, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: testAdminQRDBUserID, Certificate: cert})
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if err := enroller.Remove(ctx, result.FactorID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := factors.LookupByCredentialKey(ctx, qrdbsdk.AuthFactorMTLS, iam.MTLSCredentialKey(cert)); !errors.Is(err, qrdbsdk.ErrFactorRevoked) {
		t.Fatalf("login lookup after Remove = %v, want ErrFactorRevoked", err)
	}
}

// TestCertLoginFactorEnroller_RemoveFailsTyped covers the error paths: an
// unconfigured enroller, an empty id, and a store failure all surface typed.
func TestCertLoginFactorEnroller_RemoveFailsTyped(t *testing.T) {
	ctx := context.Background()

	var nilEnroller *iam.CertLoginFactorEnroller
	var cfgErr *iam.CertLoginFactorConfigError
	if err := nilEnroller.Remove(ctx, "factor-1"); !errors.As(err, &cfgErr) {
		t.Fatalf("nil enroller Remove = %v (%T), want CertLoginFactorConfigError", err, err)
	}

	enroller, _ := newTestEnroller(t)
	if err := enroller.Remove(ctx, ""); !errors.As(err, &cfgErr) || cfgErr.Field != "FactorID" {
		t.Fatalf("empty id Remove = %v (%T), want CertLoginFactorConfigError on FactorID", err, err)
	}

	var removeErr *iam.CertLoginFactorRemoveError
	if err := enroller.Remove(ctx, "factor-missing"); !errors.As(err, &removeErr) || removeErr.FactorID != "factor-missing" {
		t.Fatalf("unknown id Remove = %v (%T), want CertLoginFactorRemoveError naming the factor", err, err)
	}
}

// TestCertLoginFactorEnroller_EnrollRejectsCertificateOwnedByAnotherUser is the
// security guard on the idempotency path: accepting a duplicate blindly would
// report a successful binding for a credential that authenticates a DIFFERENT
// principal.
func TestCertLoginFactorEnroller_EnrollRejectsCertificateOwnedByAnotherUser(t *testing.T) {
	enroller, _ := newTestEnroller(t)
	cert := newTestCert(t, "admin", nil)
	ctx := context.Background()

	if _, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: 1001, Certificate: cert}); err != nil {
		t.Fatalf("first Enroll: %v", err)
	}

	_, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: 2002, Certificate: cert})
	var mismatch *iam.CertLoginFactorOwnerMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("Enroll error = %v (%T), want CertLoginFactorOwnerMismatchError", err, err)
	}
	if mismatch.RequestedUserID != 2002 || mismatch.EnrolledUserID != 1001 {
		t.Fatalf("mismatch = %+v, want requested 2002 / enrolled 1001", mismatch)
	}
}

// TestCertLoginFactorEnroller_CheckOwner verifies the read-only check accepts
// an unenrolled certificate and the owner's own, and rejects another user's,
// renewed over the same keypair, without writing a factor.
func TestCertLoginFactorEnroller_CheckOwner(t *testing.T) {
	enroller, _ := newTestEnroller(t)
	ctx := context.Background()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	owned := newTestCert(t, "admin", key)
	if _, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: 1001, Certificate: owned}); err != nil {
		t.Fatalf("Enroll: %v", err)
	}

	unenrolled := newTestCert(t, "other", nil)
	if err := enroller.CheckOwner(ctx, 2002, unenrolled); err != nil {
		t.Fatalf("CheckOwner(unenrolled) = %v, want nil", err)
	}
	if err := enroller.CheckOwner(ctx, 1001, owned); err != nil {
		t.Fatalf("CheckOwner(owner) = %v, want nil", err)
	}
	err = enroller.CheckOwner(ctx, 2002, newTestCert(t, "admin", key))
	var mismatch *iam.CertLoginFactorOwnerMismatchError
	if !errors.As(err, &mismatch) || mismatch.RequestedUserID != 2002 || mismatch.EnrolledUserID != 1001 {
		t.Fatalf("CheckOwner(another user's key) = %v (%T), want requested 2002 / enrolled 1001", err, err)
	}
	if _, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: 3003, Certificate: unenrolled}); err != nil {
		t.Fatalf("CheckOwner must not enroll the certificate it checked: %v", err)
	}
}

// TestCertLoginFactorEnroller_CheckOwnerNilReceiverFailsClosed ensures an
// unconfigured enroller reports a config error rather than "no owner".
func TestCertLoginFactorEnroller_CheckOwnerNilReceiverFailsClosed(t *testing.T) {
	var enroller *iam.CertLoginFactorEnroller
	err := enroller.CheckOwner(context.Background(), 1001, newTestCert(t, "admin", nil))
	var configErr *iam.CertLoginFactorConfigError
	if !errors.As(err, &configErr) {
		t.Fatalf("CheckOwner on nil enroller = %v (%T), want CertLoginFactorConfigError", err, err)
	}
}

// TestCertLoginFactorEnroller_EnrollAcceptsRenewedCertificateForSameUser covers
// the renewal case: a new certificate over the same keypair collides on the
// SPKI index, which must be recognised as the same user's credential rather
// than reported as a foreign one.
func TestCertLoginFactorEnroller_EnrollAcceptsRenewedCertificateForSameUser(t *testing.T) {
	enroller, _ := newTestEnroller(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	original := newTestCert(t, "admin", key)
	renewed := newTestCert(t, "admin", key)
	if bytes.Equal(original.Raw, renewed.Raw) {
		t.Fatal("the renewal fixture must produce a different DER")
	}
	ctx := context.Background()

	if _, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: testAdminQRDBUserID, Certificate: original}); err != nil {
		t.Fatalf("Enroll original: %v", err)
	}
	if _, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: testAdminQRDBUserID, Certificate: renewed}); err != nil {
		t.Fatalf("Enroll renewed certificate for the same user must succeed, got: %v", err)
	}
}

// TestCertLoginFactorEnroller_EnrollFailsClosedOnStoreError ensures a store
// failure surfaces as a typed error and never reports a successful enrollment —
// the caller relies on that to abort BEFORE persisting the binding.
func TestCertLoginFactorEnroller_EnrollFailsClosedOnStoreError(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	storeErr := errors.New("kv unavailable")
	factors.AddErr = storeErr

	_, err := enroller.Enroll(context.Background(), iam.CertLoginFactorEnrollment{
		UserID:      testAdminQRDBUserID,
		Certificate: newTestCert(t, "admin", nil),
	})
	var enrollErr *iam.CertLoginFactorEnrollError
	if !errors.As(err, &enrollErr) {
		t.Fatalf("Enroll error = %v (%T), want CertLoginFactorEnrollError", err, err)
	}
	if !errors.Is(err, storeErr) {
		t.Fatal("CertLoginFactorEnrollError must unwrap to the underlying store failure")
	}
	if enrollErr.UserID != testAdminQRDBUserID {
		t.Fatalf("error user id = %d, want %d", enrollErr.UserID, testAdminQRDBUserID)
	}
}

// TestCertLoginFactorEnroller_EnrollFailsClosedOnUnreadableDuplicate covers the
// duplicate-but-unresolvable case (qrdb keeps the index entry of a REVOKED
// factor). Reporting success there would leave a binding whose factor login
// cannot use — precisely the defect this code prevents.
func TestCertLoginFactorEnroller_EnrollFailsClosedOnUnreadableDuplicate(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	cert := newTestCert(t, "admin", nil)
	ctx := context.Background()

	if _, err := enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: testAdminQRDBUserID, Certificate: cert}); err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	list, err := factors.List(ctx, testAdminQRDBUserID)
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %v, %v; want exactly one factor", list, err)
	}
	if err := factors.Remove(ctx, list[0].ID, true); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	_, err = enroller.Enroll(ctx, iam.CertLoginFactorEnrollment{UserID: testAdminQRDBUserID, Certificate: cert})
	var enrollErr *iam.CertLoginFactorEnrollError
	if !errors.As(err, &enrollErr) {
		t.Fatalf("Enroll error = %v (%T), want CertLoginFactorEnrollError for a revoked duplicate", err, err)
	}
	if !errors.Is(err, qrdbsdk.ErrFactorRevoked) {
		t.Fatalf("error must unwrap to the revoked-factor cause, got %v", err)
	}
}

// TestCertLoginFactorEnroller_EnrollRejectsInvalidInput covers the validation
// guards: an unresolved user or an unusable certificate must fail before any
// store call.
func TestCertLoginFactorEnroller_EnrollRejectsInvalidInput(t *testing.T) {
	cert := newTestCert(t, "admin", nil)
	tests := []struct {
		name       string
		enrollment iam.CertLoginFactorEnrollment
		wantField  string
	}{
		{
			name:       "zero user id",
			enrollment: iam.CertLoginFactorEnrollment{Certificate: cert},
			wantField:  "UserID",
		},
		{
			name:       "nil certificate",
			enrollment: iam.CertLoginFactorEnrollment{UserID: testAdminQRDBUserID},
			wantField:  "Certificate",
		},
		{
			name:       "certificate with no DER",
			enrollment: iam.CertLoginFactorEnrollment{UserID: testAdminQRDBUserID, Certificate: &x509.Certificate{}},
			wantField:  "Certificate",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enroller, factors := newTestEnroller(t)
			_, err := enroller.Enroll(context.Background(), tt.enrollment)
			var cfgErr *iam.CertLoginFactorConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("Enroll error = %v (%T), want CertLoginFactorConfigError", err, err)
			}
			if cfgErr.Field != tt.wantField {
				t.Fatalf("error field = %q, want %q", cfgErr.Field, tt.wantField)
			}
			if list, _ := factors.List(context.Background(), testAdminQRDBUserID); len(list) != 0 {
				t.Fatal("invalid input must not reach the factor store")
			}
		})
	}
}

// TestNewCertLoginFactorEnroller_RejectsNilServicer ensures the split-store bug
// cannot be reintroduced by wiring a nil factor service: the failure surfaces at
// construction time, not silently at bind time.
func TestNewCertLoginFactorEnroller_RejectsNilServicer(t *testing.T) {
	enroller, err := iam.NewCertLoginFactorEnroller(nil)
	var cfgErr *iam.CertLoginFactorConfigError
	if !errors.As(err, &cfgErr) {
		t.Fatalf("error = %v (%T), want CertLoginFactorConfigError", err, err)
	}
	if enroller != nil {
		t.Fatal("a rejected construction must not return an enroller")
	}
}

// TestCertLoginFactorEnroller_NilReceiverFailsClosed guards the zero-value
// enroller: it must report a configuration error rather than panic.
func TestCertLoginFactorEnroller_NilReceiverFailsClosed(t *testing.T) {
	var enroller *iam.CertLoginFactorEnroller
	_, err := enroller.Enroll(context.Background(), iam.CertLoginFactorEnrollment{
		UserID:      testAdminQRDBUserID,
		Certificate: newTestCert(t, "admin", nil),
	})
	var cfgErr *iam.CertLoginFactorConfigError
	if !errors.As(err, &cfgErr) {
		t.Fatalf("error = %v (%T), want CertLoginFactorConfigError", err, err)
	}
}

// TestCertLoginFactorErrors_Format covers the operator-facing messages and the
// errors.Is/As plumbing of the typed errors.
func TestCertLoginFactorErrors_Format(t *testing.T) {
	t.Run("enroll error carries the cause", func(t *testing.T) {
		cause := errors.New("boom")
		err := &iam.CertLoginFactorEnrollError{UserID: 7, Cause: cause}
		if got := err.Error(); got == "" {
			t.Fatal("Error() must not be empty")
		}
		if !errors.Is(err, cause) {
			t.Fatal("Unwrap must expose the cause")
		}
	})

	t.Run("nil errors degrade gracefully", func(t *testing.T) {
		var enrollErr *iam.CertLoginFactorEnrollError
		if enrollErr.Error() == "" {
			t.Fatal("nil CertLoginFactorEnrollError must still render a message")
		}
		if enrollErr.Unwrap() != nil {
			t.Fatal("nil CertLoginFactorEnrollError must unwrap to nil")
		}
		var cfgErr *iam.CertLoginFactorConfigError
		if cfgErr.Error() == "" {
			t.Fatal("nil CertLoginFactorConfigError must still render a message")
		}
		var mismatch *iam.CertLoginFactorOwnerMismatchError
		if mismatch.Error() == "" {
			t.Fatal("nil CertLoginFactorOwnerMismatchError must still render a message")
		}
	})

	t.Run("owner mismatch names both users", func(t *testing.T) {
		err := &iam.CertLoginFactorOwnerMismatchError{RequestedUserID: 2, EnrolledUserID: 1, FactorID: "f-1"}
		msg := err.Error()
		for _, want := range []string{"f-1", "1", "2"} {
			if !bytes.Contains([]byte(msg), []byte(want)) {
				t.Fatalf("message %q must mention %q", msg, want)
			}
		}
	})
}

// enrollWithSource enrolls cert for userID with the given binding_source and
// returns the new factor's ID.
func enrollWithSource(t *testing.T, enroller *iam.CertLoginFactorEnroller, userID uint64, cert *x509.Certificate, source string) string {
	t.Helper()
	result, err := enroller.Enroll(context.Background(), iam.CertLoginFactorEnrollment{
		UserID:      userID,
		Certificate: cert,
		Metadata:    map[string]string{"binding_source": source},
	})
	if err != nil {
		t.Fatalf("Enroll(%s): %v", source, err)
	}
	return result.FactorID
}

// mustResolve fails the test unless key resolves to an active mtls factor.
func mustResolve(t *testing.T, factors qrdbsdk.UserAuthFactorServicer, key []byte, what string) {
	t.Helper()
	f, err := factors.LookupByCredentialKey(context.Background(), qrdbsdk.AuthFactorMTLS, key)
	if err != nil || f == nil || !f.IsActive() {
		t.Fatalf("%s: lookup = (%v, %v), want an active factor", what, f, err)
	}
}

// mustBeRevoked fails the test unless key resolves to a revoked factor.
func mustBeRevoked(t *testing.T, factors qrdbsdk.UserAuthFactorServicer, key []byte, what string) {
	t.Helper()
	_, err := factors.LookupByCredentialKey(context.Background(), qrdbsdk.AuthFactorMTLS, key)
	if !errors.As(err, new(*qrdbsdk.FactorRevokedError)) {
		t.Fatalf("%s: lookup error = %v, want *FactorRevokedError", what, err)
	}
}

func TestCertLoginFactorEnroller_RevokeSupersededCertFactors_RevokesOnlyOlderFactorsOfThatSource(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	ctx := context.Background()

	oldCert := newTestCert(t, "admin", nil)
	otherSourceCert := newTestCert(t, "admin", nil)
	newCert := newTestCert(t, "admin", nil)
	otherUserCert := newTestCert(t, "other", nil)
	enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, "first_boot_admin_cert")
	enrollWithSource(t, enroller, testAdminQRDBUserID, otherSourceCert, "bootstrap_admin_cert")
	enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, "first_boot_admin_cert")
	enrollWithSource(t, enroller, testAdminQRDBUserID+1, otherUserCert, "first_boot_admin_cert")

	if err := enroller.RevokeSupersededCertFactors(ctx, testAdminQRDBUserID, newCert, "first_boot_admin_cert"); err != nil {
		t.Fatalf("RevokeSupersededCertFactors: %v", err)
	}

	mustBeRevoked(t, factors, iam.MTLSCredentialKey(oldCert), "old cert by cert key")
	mustBeRevoked(t, factors, iam.MTLSSPKICredentialKey(oldCert), "old cert by SPKI key")
	mustResolve(t, factors, iam.MTLSCredentialKey(newCert), "current cert")
	mustResolve(t, factors, iam.MTLSCredentialKey(otherSourceCert), "other binding source")
	mustResolve(t, factors, iam.MTLSCredentialKey(otherUserCert), "other user")
}

func TestCertLoginFactorEnroller_RevokeSupersededCertFactors_KeepsTheCurrentKeysFactor(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	first := newTestCert(t, "admin", key)
	enrollWithSource(t, enroller, testAdminQRDBUserID, first, "first_boot_admin_cert")
	renewal := newTestCert(t, "admin", key)

	if err := enroller.RevokeSupersededCertFactors(context.Background(), testAdminQRDBUserID, renewal, "first_boot_admin_cert"); err != nil {
		t.Fatalf("RevokeSupersededCertFactors: %v", err)
	}
	mustResolve(t, factors, iam.MTLSSPKICredentialKey(first), "same-key factor")
}

// removeFailingFactors is a factor store whose revocations always fail.
type removeFailingFactors struct {
	*testutil.MemoryUserAuthFactors
}

func (removeFailingFactors) Remove(context.Context, string, bool) error {
	return errors.New("injected remove failure")
}

func TestCertLoginFactorEnroller_RevokeSupersededCertFactors_FailsClosed(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	ctx := context.Background()
	oldCert := newTestCert(t, "admin", nil)
	newCert := newTestCert(t, "admin", nil)
	oldID := enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, "first_boot_admin_cert")
	enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, "first_boot_admin_cert")

	failing, err := iam.NewCertLoginFactorEnroller(removeFailingFactors{factors})
	if err != nil {
		t.Fatalf("NewCertLoginFactorEnroller: %v", err)
	}
	err = failing.RevokeSupersededCertFactors(ctx, testAdminQRDBUserID, newCert, "first_boot_admin_cert")
	var removeErr *iam.CertLoginFactorRemoveError
	if !errors.As(err, &removeErr) {
		t.Fatalf("RevokeSupersededCertFactors error = %v, want *CertLoginFactorRemoveError", err)
	}
	if removeErr.FactorID != oldID {
		t.Fatalf("FactorID = %q, want %q", removeErr.FactorID, oldID)
	}
	mustResolve(t, factors, iam.MTLSCredentialKey(oldCert), "old cert after a failed revocation")

	t.Run("nil current certificate", func(t *testing.T) {
		err := enroller.RevokeSupersededCertFactors(ctx, testAdminQRDBUserID, nil, "first_boot_admin_cert")
		if !errors.As(err, new(*iam.CertLoginFactorConfigError)) {
			t.Fatalf("error = %v, want *CertLoginFactorConfigError", err)
		}
	})
}

// unreadableOldFactorStore behaves as go-qrdb's UserAuthFactor service does
// when one of the user's factors cannot be read: List skips it and answers
// with a nil error, and the strict enumeration reports the failed read.
type unreadableOldFactorStore struct {
	*testutil.MemoryUserAuthFactors
	unreadableID string
}

var errUnreadableFactor = errors.New("injected unreadable factor")

func (s unreadableOldFactorStore) List(ctx context.Context, userID uint64) ([]*qrdbsdk.AuthFactor, error) {
	all, err := s.MemoryUserAuthFactors.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, f := range all {
		if f.ID != s.unreadableID {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s unreadableOldFactorStore) ListStrict(ctx context.Context, userID uint64) ([]*qrdbsdk.AuthFactor, error) {
	return nil, errUnreadableFactor
}

// TestCertLoginFactorEnroller_RevokeSupersededCertFactors_StopsWhenAnOldFactorIsUnreadable
// is the go-quicbaas#2992 regression: an old factor the listing cannot read
// must fail the sweep, not be left out of it and survive.
func TestCertLoginFactorEnroller_RevokeSupersededCertFactors_StopsWhenAnOldFactorIsUnreadable(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	ctx := context.Background()
	unreadableCert := newTestCert(t, "admin", nil)
	readableCert := newTestCert(t, "admin", nil)
	newCert := newTestCert(t, "admin", nil)
	unreadableID := enrollWithSource(t, enroller, testAdminQRDBUserID, unreadableCert, "first_boot_admin_cert")
	enrollWithSource(t, enroller, testAdminQRDBUserID, readableCert, "first_boot_admin_cert")
	enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, "first_boot_admin_cert")

	store := unreadableOldFactorStore{MemoryUserAuthFactors: factors, unreadableID: unreadableID}
	sweeper, err := iam.NewCertLoginFactorEnroller(store)
	if err != nil {
		t.Fatalf("NewCertLoginFactorEnroller: %v", err)
	}
	err = sweeper.RevokeSupersededCertFactors(ctx, testAdminQRDBUserID, newCert, "first_boot_admin_cert")
	var enumErr *iam.CertLoginFactorEnumerationError
	if !errors.As(err, &enumErr) {
		t.Fatalf("RevokeSupersededCertFactors error = %v, want *CertLoginFactorEnumerationError", err)
	}
	if enumErr.UserID != testAdminQRDBUserID {
		t.Fatalf("UserID = %d, want %d", enumErr.UserID, testAdminQRDBUserID)
	}
	if !errors.Is(err, errUnreadableFactor) {
		t.Fatalf("error = %v, want it to wrap the failed read", err)
	}
	// Nothing is revoked from a partial view: the caller retries the sweep.
	mustResolve(t, factors, iam.MTLSCredentialKey(unreadableCert), "the unreadable old factor")
	mustResolve(t, factors, iam.MTLSCredentialKey(readableCert), "the readable old factor")
	mustResolve(t, factors, iam.MTLSCredentialKey(newCert), "current cert")
}

// listOnlyFactors exposes only qrdbsdk.UserAuthFactorServicer, as go-qrdb's
// service does today: it has no strict enumeration.
type listOnlyFactors struct {
	qrdbsdk.UserAuthFactorServicer
}

func TestCertLoginFactorEnroller_RevokeSupersededCertFactors_RefusesWithoutAStrictListing(t *testing.T) {
	enroller, factors := newTestEnroller(t)
	ctx := context.Background()
	oldCert := newTestCert(t, "admin", nil)
	newCert := newTestCert(t, "admin", nil)
	enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, "first_boot_admin_cert")
	enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, "first_boot_admin_cert")

	lenient, err := iam.NewCertLoginFactorEnroller(listOnlyFactors{factors})
	if err != nil {
		t.Fatalf("NewCertLoginFactorEnroller: %v", err)
	}
	err = lenient.RevokeSupersededCertFactors(ctx, testAdminQRDBUserID, newCert, "first_boot_admin_cert")
	if !errors.As(err, new(*iam.CertLoginFactorEnumerationError)) || !errors.Is(err, iam.ErrStrictFactorListingUnavailable) {
		t.Fatalf("RevokeSupersededCertFactors error = %v, want *CertLoginFactorEnumerationError wrapping ErrStrictFactorListingUnavailable", err)
	}
	mustResolve(t, factors, iam.MTLSCredentialKey(oldCert), "old cert when the listing cannot be trusted")
}

// TestCertLoginFactorEnroller_PrepareSupersededSweep pins that a sweep comes
// only from a complete enumeration and refuses to run for anything else.
func TestCertLoginFactorEnroller_PrepareSupersededSweep(t *testing.T) {
	const source = "first_boot_admin_cert"
	ctx := context.Background()

	t.Run("a zero and a nil sweep refuse", func(t *testing.T) {
		enroller, factors := newTestEnroller(t)
		oldCert := newTestCert(t, "admin", nil)
		newCert := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, source)
		enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, source)

		var none *iam.SupersededCertSweep
		for name, sweep := range map[string]*iam.SupersededCertSweep{"nil": none, "zero": {}} {
			requireSweepConfigError(t, sweep.Revoke(ctx, newCert), "SupersededCertSweep", name)
		}
		mustResolve(t, factors, iam.MTLSCredentialKey(oldCert), "old cert after a refused sweep")
	})

	t.Run("invalid input cannot prepare", func(t *testing.T) {
		enroller, _ := newTestEnroller(t)
		var none *iam.CertLoginFactorEnroller
		_, err := none.PrepareSupersededSweep(ctx, testAdminQRDBUserID, source)
		requireSweepConfigError(t, err, "UserAuthFactorServicer", "nil enroller")
		_, err = enroller.PrepareSupersededSweep(ctx, 0, source)
		requireSweepConfigError(t, err, "UserID", "zero user")
		_, err = enroller.PrepareSupersededSweep(ctx, testAdminQRDBUserID, "")
		requireSweepConfigError(t, err, "BindingSource", "empty source")
	})

	t.Run("an incomplete enumeration cannot prepare", func(t *testing.T) {
		memory := testutil.NewMemoryUserAuthFactors()
		for name, tc := range map[string]struct {
			store qrdbsdk.UserAuthFactorServicer
			want  error
		}{
			"only List":      {listOnlyFactors{memory}, iam.ErrStrictFactorListingUnavailable},
			"strict failure": {&unreadableOldFactorStore{MemoryUserAuthFactors: memory}, errUnreadableFactor},
		} {
			enroller, err := iam.NewCertLoginFactorEnroller(tc.store)
			if err != nil {
				t.Fatalf("%s: NewCertLoginFactorEnroller: %v", name, err)
			}
			sweep, err := enroller.PrepareSupersededSweep(ctx, testAdminQRDBUserID, source)
			if sweep != nil || !errors.As(err, new(*iam.CertLoginFactorEnumerationError)) || !errors.Is(err, tc.want) {
				t.Fatalf("%s: PrepareSupersededSweep = (%v, %v), want no sweep and *CertLoginFactorEnumerationError wrapping %v", name, sweep, err, tc.want)
			}
		}
	})

	t.Run("an unusable current certificate refuses", func(t *testing.T) {
		enroller, factors := newTestEnroller(t)
		oldCert := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, source)
		sweep := mustPrepareSweep(t, ctx, enroller, source)
		requireSweepConfigError(t, sweep.Revoke(ctx, nil), "Certificate", "nil certificate")
		mustResolve(t, factors, iam.MTLSCredentialKey(oldCert), "old cert after a refused sweep")
	})

	t.Run("a factor revoked since is skipped", func(t *testing.T) {
		enroller, factors := newTestEnroller(t)
		gone := newTestCert(t, "admin", nil)
		oldCert := newTestCert(t, "admin", nil)
		newCert := newTestCert(t, "admin", nil)
		goneID := enrollWithSource(t, enroller, testAdminQRDBUserID, gone, source)
		enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, source)
		enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, source)

		sweep := mustPrepareSweep(t, ctx, enroller, source)
		if err := factors.Remove(ctx, goneID, false); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		if err := sweep.Revoke(ctx, newCert); err != nil {
			t.Fatalf("Revoke: %v", err)
		}
		mustBeRevoked(t, factors, iam.MTLSCredentialKey(gone), "factor revoked before the sweep")
		mustBeRevoked(t, factors, iam.MTLSCredentialKey(oldCert), "superseded factor")
		mustResolve(t, factors, iam.MTLSCredentialKey(newCert), "current factor")
	})

	t.Run("another user and another source stay active", func(t *testing.T) {
		enroller, factors := newTestEnroller(t)
		oldCert := newTestCert(t, "admin", nil)
		newCert := newTestCert(t, "admin", nil)
		otherUser := newTestCert(t, "other", nil)
		otherSource := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, source)
		enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, source)
		enrollWithSource(t, enroller, testAdminQRDBUserID+1, otherUser, source)
		enrollWithSource(t, enroller, testAdminQRDBUserID, otherSource, "bootstrap_admin_cert")

		if err := mustPrepareSweep(t, ctx, enroller, source).Revoke(ctx, newCert); err != nil {
			t.Fatalf("Revoke: %v", err)
		}
		mustBeRevoked(t, factors, iam.MTLSCredentialKey(oldCert), "superseded factor")
		mustResolve(t, factors, iam.MTLSCredentialKey(otherUser), "another user's factor")
		mustResolve(t, factors, iam.MTLSCredentialKey(otherSource), "another binding source's factor")
	})

	t.Run("another tenant is refused", func(t *testing.T) {
		enroller, factors := newTestEnroller(t)
		oldCert := newTestCert(t, "admin", nil)
		newCert := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, source)
		enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, source)

		sweep := mustPrepareSweep(t, qrdbsdk.ContextWithTenant(ctx, "tenant-a"), enroller, source)
		requireSweepConfigError(t, sweep.Revoke(qrdbsdk.ContextWithTenant(ctx, "tenant-b"), newCert), "Tenant", "another tenant")
		requireSweepConfigError(t, sweep.Revoke(ctx, newCert), "Tenant", "no tenant")
		mustResolve(t, factors, iam.MTLSCredentialKey(oldCert), "old cert after a refused sweep")
	})
}

// requireSweepConfigError requires a *CertLoginFactorConfigError for field.
func requireSweepConfigError(t *testing.T, err error, field, what string) {
	t.Helper()
	var cfgErr *iam.CertLoginFactorConfigError
	if !errors.As(err, &cfgErr) || cfgErr.Field != field {
		t.Fatalf("%s: error = %v, want *CertLoginFactorConfigError for %s", what, err, field)
	}
}

// mustPrepareSweep prepares the sweep of the test admin's factors.
func mustPrepareSweep(t *testing.T, ctx context.Context, enroller *iam.CertLoginFactorEnroller, source string) *iam.SupersededCertSweep {
	t.Helper()
	sweep, err := enroller.PrepareSupersededSweep(ctx, testAdminQRDBUserID, source)
	if err != nil {
		t.Fatalf("PrepareSupersededSweep: %v", err)
	}
	return sweep
}

// checkFailingFactorStore is a factor store whose active-factor check fails
// while its lenient List still answers.
type checkFailingFactorStore struct {
	*testutil.MemoryUserAuthFactors
}

func (checkFailingFactorStore) HasActiveFactor(context.Context, uint64) (bool, error) {
	return true, errUnreadableFactor
}

// TestCertLoginFactorEnroller_HasActiveFactor pins that the check answers only
// from the store's own fail-closed check and never guesses.
func TestCertLoginFactorEnroller_HasActiveFactor(t *testing.T) {
	ctx := context.Background()
	enroller, factors := newTestEnroller(t)

	if active, err := enroller.HasActiveFactor(ctx, testAdminQRDBUserID); err != nil || active {
		t.Fatalf("HasActiveFactor without a factor = (%v, %v), want (false, nil)", active, err)
	}
	id := enrollWithSource(t, enroller, testAdminQRDBUserID, newTestCert(t, "admin", nil), "first_boot_admin_cert")
	if active, err := enroller.HasActiveFactor(ctx, testAdminQRDBUserID); err != nil || !active {
		t.Fatalf("HasActiveFactor with an active factor = (%v, %v), want (true, nil)", active, err)
	}

	for name, tc := range map[string]struct {
		store qrdbsdk.UserAuthFactorServicer
		want  error
	}{
		"failing check":         {checkFailingFactorStore{factors}, errUnreadableFactor},
		"store without a check": {listOnlyFactors{factors}, iam.ErrActiveFactorCheckUnavailable},
	} {
		refusing, err := iam.NewCertLoginFactorEnroller(tc.store)
		if err != nil {
			t.Fatalf("%s: NewCertLoginFactorEnroller: %v", name, err)
		}
		active, err := refusing.HasActiveFactor(ctx, testAdminQRDBUserID)
		if active || !errors.As(err, new(*iam.CertLoginFactorEnumerationError)) || !errors.Is(err, tc.want) {
			t.Fatalf("%s: HasActiveFactor = (%v, %v), want false and *CertLoginFactorEnumerationError wrapping %v", name, active, err, tc.want)
		}
	}

	_, err := enroller.HasActiveFactor(ctx, 0)
	requireSweepConfigError(t, err, "UserID", "zero user")
	var none *iam.CertLoginFactorEnroller
	_, err = none.HasActiveFactor(ctx, testAdminQRDBUserID)
	requireSweepConfigError(t, err, "UserAuthFactorServicer", "nil enroller")

	if err := factors.Remove(ctx, id, true); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if active, err := enroller.HasActiveFactor(ctx, testAdminQRDBUserID); err != nil || active {
		t.Fatalf("HasActiveFactor with only a revoked factor = (%v, %v), want (false, nil)", active, err)
	}
}

// lookupFailingFactors is a factor store whose credential-key lookups always
// fail, as a store that cannot read the indexed factor does.
type lookupFailingFactors struct {
	*testutil.MemoryUserAuthFactors
}

func (lookupFailingFactors) LookupByCredentialKey(context.Context, qrdbsdk.AuthFactorType, []byte) (*qrdbsdk.AuthFactor, error) {
	return nil, errors.New("injected lookup failure")
}

// TestCertLoginFactorEnroller_RevokeBoundCertFactor covers the strict point
// revocation of the factor a bound thumbprint names: it revokes the factor,
// treats a missing or already revoked one as done, and fails closed on a
// lookup it cannot read, another user's factor or a malformed thumbprint.
func TestCertLoginFactorEnroller_RevokeBoundCertFactor(t *testing.T) {
	ctx := context.Background()

	t.Run("revokes the bound factor", func(t *testing.T) {
		enroller, factors := newTestEnroller(t)
		oldCert := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, oldCert, "first_boot_admin_cert")
		// The caller enrolls the successor first, so the bound factor is not the last.
		newCert := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, newCert, "first_boot_admin_cert")

		if err := enroller.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, qrdbsdk.ComputeSPKIThumbprint(oldCert)); err != nil {
			t.Fatalf("RevokeBoundCertFactor: %v", err)
		}
		mustBeRevoked(t, factors, iam.MTLSCredentialKey(oldCert), "bound cert by cert key")
		mustBeRevoked(t, factors, iam.MTLSSPKICredentialKey(oldCert), "bound cert by SPKI key")
		mustResolve(t, factors, iam.MTLSSPKICredentialKey(newCert), "successor factor")
	})

	t.Run("the user's last factor is refused, not forced", func(t *testing.T) {
		// A forced removal of a last factor makes qrdb disable the user.
		enroller, factors := newTestEnroller(t)
		cert := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, cert, "first_boot_admin_cert")
		err := enroller.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, qrdbsdk.ComputeSPKIThumbprint(cert))
		if !errors.As(err, new(*qrdbsdk.LastFactorError)) {
			t.Fatalf("error = %v, want *LastFactorError", err)
		}
		mustResolve(t, factors, iam.MTLSSPKICredentialKey(cert), "the last factor")
	})

	t.Run("nothing bound or already gone is not an error", func(t *testing.T) {
		enroller, _ := newTestEnroller(t)
		if err := enroller.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, ""); err != nil {
			t.Fatalf("empty thumbprint: %v, want nil", err)
		}
		never := newTestCert(t, "admin", nil)
		if err := enroller.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, qrdbsdk.ComputeSPKIThumbprint(never)); err != nil {
			t.Fatalf("never-enrolled cert: %v, want nil", err)
		}
		cert := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, cert, "first_boot_admin_cert")
		enrollWithSource(t, enroller, testAdminQRDBUserID, newTestCert(t, "admin", nil), "first_boot_admin_cert")
		thumbprint := qrdbsdk.ComputeSPKIThumbprint(cert)
		if err := enroller.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, thumbprint); err != nil {
			t.Fatalf("first revocation: %v", err)
		}
		if err := enroller.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, thumbprint); err != nil {
			t.Fatalf("second revocation: %v, want nil for an already revoked factor", err)
		}
	})

	t.Run("an unreadable factor fails closed", func(t *testing.T) {
		enroller, factors := newTestEnroller(t)
		cert := newTestCert(t, "admin", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID, cert, "first_boot_admin_cert")
		failing, err := iam.NewCertLoginFactorEnroller(lookupFailingFactors{factors})
		if err != nil {
			t.Fatalf("NewCertLoginFactorEnroller: %v", err)
		}
		err = failing.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, qrdbsdk.ComputeSPKIThumbprint(cert))
		if !errors.As(err, new(*iam.CertLoginFactorRemoveError)) {
			t.Fatalf("error = %v, want *CertLoginFactorRemoveError", err)
		}
		mustResolve(t, factors, iam.MTLSSPKICredentialKey(cert), "factor after a failed lookup")
	})

	t.Run("another user's factor fails closed", func(t *testing.T) {
		enroller, factors := newTestEnroller(t)
		cert := newTestCert(t, "other", nil)
		enrollWithSource(t, enroller, testAdminQRDBUserID+1, cert, "first_boot_admin_cert")
		err := enroller.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, qrdbsdk.ComputeSPKIThumbprint(cert))
		var mismatch *iam.CertLoginFactorOwnerMismatchError
		if !errors.As(err, &mismatch) {
			t.Fatalf("error = %v, want *CertLoginFactorOwnerMismatchError", err)
		}
		if mismatch.RequestedUserID != testAdminQRDBUserID || mismatch.EnrolledUserID != testAdminQRDBUserID+1 {
			t.Fatalf("mismatch = %+v, want requested %d / enrolled %d", mismatch, testAdminQRDBUserID, testAdminQRDBUserID+1)
		}
		mustResolve(t, factors, iam.MTLSSPKICredentialKey(cert), "another user's factor")
	})

	t.Run("a malformed thumbprint fails closed", func(t *testing.T) {
		enroller, _ := newTestEnroller(t)
		err := enroller.RevokeBoundCertFactor(ctx, testAdminQRDBUserID, "not-a-thumbprint")
		var cfgErr *iam.CertLoginFactorConfigError
		if !errors.As(err, &cfgErr) || cfgErr.Field != "Thumbprint" {
			t.Fatalf("error = %v, want *CertLoginFactorConfigError on Thumbprint", err)
		}
	})
}
