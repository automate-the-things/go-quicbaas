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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	stderrors "errors"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// seamCall is one call the recording verifier saw.
type seamCall struct {
	verb   string
	tenant string
	req    any
}

// recordingVerifier is an AttestationVerifier that records every call and
// answers with canned results and a canned error.
type recordingVerifier struct {
	mu    sync.Mutex
	calls []seamCall

	endorsement  *Endorsement
	endorsements *ListEndorsementsResponse
	refValues    *ReferenceValues
	refList      *ListReferenceValuesResponse
	result       *AttestationResult
	err          error
}

var _ AttestationVerifier = (*recordingVerifier)(nil)

func newRecordingVerifier() *recordingVerifier {
	return &recordingVerifier{
		endorsement:  &Endorsement{Name: "fake-endorsement"},
		endorsements: &ListEndorsementsResponse{},
		refValues:    &ReferenceValues{Name: "fake-rv"},
		refList:      &ListReferenceValuesResponse{},
		result:       &AttestationResult{Verified: true},
		err:          stderrors.New("fake verifier error"),
	}
}

func (f *recordingVerifier) record(ctx context.Context, verb string, req any) {
	tenant, _ := tenantctx.Lookup(ctx)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, seamCall{verb: verb, tenant: tenant, req: req})
}

func (f *recordingVerifier) seen() []seamCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seamCall(nil), f.calls...)
}

func (f *recordingVerifier) PutEndorsement(ctx context.Context, req *PutEndorsementRequest) (*Endorsement, error) {
	f.record(ctx, "PutEndorsement", req)
	return f.endorsement, f.err
}

func (f *recordingVerifier) ListEndorsements(ctx context.Context, req *ListEndorsementsRequest) (*ListEndorsementsResponse, error) {
	f.record(ctx, "ListEndorsements", req)
	return f.endorsements, f.err
}

func (f *recordingVerifier) DeleteEndorsement(ctx context.Context, req *DeleteEndorsementRequest) error {
	f.record(ctx, "DeleteEndorsement", req)
	return f.err
}

func (f *recordingVerifier) PutReferenceValues(ctx context.Context, req *PutReferenceValuesRequest) (*ReferenceValues, error) {
	f.record(ctx, "PutReferenceValues", req)
	return f.refValues, f.err
}

func (f *recordingVerifier) GetReferenceValues(ctx context.Context, req *GetReferenceValuesRequest) (*ReferenceValues, error) {
	f.record(ctx, "GetReferenceValues", req)
	return f.refValues, f.err
}

func (f *recordingVerifier) ListReferenceValues(ctx context.Context) (*ListReferenceValuesResponse, error) {
	f.record(ctx, "ListReferenceValues", nil)
	return f.refList, f.err
}

func (f *recordingVerifier) DeleteReferenceValues(ctx context.Context, req *DeleteReferenceValuesRequest) error {
	f.record(ctx, "DeleteReferenceValues", req)
	return f.err
}

func (f *recordingVerifier) AppraiseQuote(ctx context.Context, req *AppraiseQuoteRequest) (*AttestationResult, error) {
	f.record(ctx, "AppraiseQuote", req)
	return f.result, f.err
}

// seamVerb drives one Verifier verb on svc with req and returns the result
// (nil for verbs that only return an error).
type seamVerb struct {
	verb string
	req  any
	call func(ctx context.Context, svc AttestationService) (any, error)
	want func(f *recordingVerifier) any
}

// seamPublicKeyPEM returns a fresh PEM-encoded P-256 public key, the shape
// a reference-signer endorsement must carry.
func seamPublicKeyPEM() []byte {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func seamVerbs() []seamVerb {
	// The requests pass the service's own input checks, which run before
	// the hand-off: a reference-signer endorsement carries a public key and
	// the reference values carry a (here opaque) signed CoRIM.
	putE := &PutEndorsementRequest{Name: "anchor", Kind: EndorsementReferenceSigner, PublicKeyPEM: seamPublicKeyPEM()}
	listE := &ListEndorsementsRequest{}
	delE := &DeleteEndorsementRequest{Name: "anchor"}
	putRV := &PutReferenceValuesRequest{Name: "golden", SignedCoRIM: []byte("signed-corim")}
	getRV := &GetReferenceValuesRequest{Name: "golden"}
	delRV := &DeleteReferenceValuesRequest{Name: "golden"}
	appraise := &AppraiseQuoteRequest{}
	return []seamVerb{
		{"PutEndorsement", putE, func(ctx context.Context, s AttestationService) (any, error) {
			return s.PutEndorsement(ctx, putE)
		}, func(f *recordingVerifier) any { return f.endorsement }},
		{"ListEndorsements", listE, func(ctx context.Context, s AttestationService) (any, error) {
			return s.ListEndorsements(ctx, listE)
		}, func(f *recordingVerifier) any { return f.endorsements }},
		{"DeleteEndorsement", delE, func(ctx context.Context, s AttestationService) (any, error) {
			return nil, s.DeleteEndorsement(ctx, delE)
		}, func(*recordingVerifier) any { return nil }},
		{"PutReferenceValues", putRV, func(ctx context.Context, s AttestationService) (any, error) {
			return s.PutReferenceValues(ctx, putRV)
		}, func(f *recordingVerifier) any { return f.refValues }},
		{"GetReferenceValues", getRV, func(ctx context.Context, s AttestationService) (any, error) {
			return s.GetReferenceValues(ctx, getRV)
		}, func(f *recordingVerifier) any { return f.refValues }},
		{"ListReferenceValues", nil, func(ctx context.Context, s AttestationService) (any, error) {
			return s.ListReferenceValues(ctx)
		}, func(f *recordingVerifier) any { return f.refList }},
		{"DeleteReferenceValues", delRV, func(ctx context.Context, s AttestationService) (any, error) {
			return nil, s.DeleteReferenceValues(ctx, delRV)
		}, func(*recordingVerifier) any { return nil }},
		{"AppraiseQuote", appraise, func(ctx context.Context, s AttestationService) (any, error) {
			return s.AppraiseQuote(ctx, appraise)
		}, func(f *recordingVerifier) any { return f.result }},
	}
}

// isNilResult reports whether a result from seamVerb.call is a nil pointer
// or a nil interface.
func isNilResult(v any) bool {
	switch r := v.(type) {
	case nil:
		return true
	case *Endorsement:
		return r == nil
	case *ListEndorsementsResponse:
		return r == nil
	case *ReferenceValues:
		return r == nil
	case *ListReferenceValuesResponse:
		return r == nil
	case *AttestationResult:
		return r == nil
	}
	return false
}

func TestAttestationVerifierSeam_EveryVerbDelegates(t *testing.T) {
	for _, tc := range seamVerbs() {
		t.Run(tc.verb, func(t *testing.T) {
			fake := newRecordingVerifier()
			// No store configured: only the injected verifier can answer.
			svc := NewAttestationService(nil, nil, WithAttestationVerifier(fake))
			ctx := tenantctx.WithTenant(context.Background(), "acme")

			got, err := tc.call(ctx, svc)
			// The adapter's error is wrapped for the verb's op: still
			// the fake's error underneath, reported as unavailable.
			if !stderrors.Is(err, fake.err) {
				t.Fatalf("%s error = %v, want it to wrap the fake's error", tc.verb, err)
			}
			if code := errors.Code(err); code != errors.ErrUnavailable {
				t.Fatalf("%s error code = %v, want ErrUnavailable for an untyped adapter error", tc.verb, code)
			}
			if op := errors.Operation(err); op != "AttestationService."+tc.verb {
				t.Fatalf("%s error op = %q, want AttestationService.%s", tc.verb, op, tc.verb)
			}
			want := tc.want(fake)
			if isNilResult(want) {
				if !isNilResult(got) {
					t.Fatalf("%s result = %v, want nil", tc.verb, got)
				}
			} else if got != want {
				t.Fatalf("%s result = %v, want the fake's result %v", tc.verb, got, want)
			}

			calls := fake.seen()
			if len(calls) != 1 {
				t.Fatalf("%s reached the fake %d times, want once", tc.verb, len(calls))
			}
			c := calls[0]
			if c.verb != tc.verb {
				t.Fatalf("fake saw verb %q, want %q", c.verb, tc.verb)
			}
			if c.tenant != "acme" {
				t.Fatalf("fake saw tenant %q, want acme", c.tenant)
			}
			if c.req != tc.req {
				t.Fatalf("fake saw request %v, want the caller's %v", c.req, tc.req)
			}
		})
	}
}

func TestAttestationVerifierSeam_NilVerifierKeepsInTreePath(t *testing.T) {
	svc := NewAttestationService(nil, nil, WithAttestationVerifier(nil))
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.PutEndorsement(ctx, &PutEndorsementRequest{
		Name:         "anchor",
		Kind:         EndorsementReferenceSigner,
		PublicKeyPEM: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}),
	})
	var unavailable *AttestationStoreUnavailableError
	if !stderrors.As(err, &unavailable) {
		t.Fatalf("PutEndorsement with no verifier and no store = %v, want AttestationStoreUnavailableError", err)
	}
}

func TestAttestationVerifierSeam_NilRequestNotDelegated(t *testing.T) {
	fake := newRecordingVerifier()
	svc := NewAttestationService(nil, nil, WithAttestationVerifier(fake))
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	checks := []struct {
		verb string
		call func() error
	}{
		{"PutEndorsement", func() error { _, err := svc.PutEndorsement(ctx, nil); return err }},
		{"DeleteEndorsement", func() error { return svc.DeleteEndorsement(ctx, nil) }},
		{"PutReferenceValues", func() error { _, err := svc.PutReferenceValues(ctx, nil); return err }},
		{"GetReferenceValues", func() error { _, err := svc.GetReferenceValues(ctx, nil); return err }},
		{"DeleteReferenceValues", func() error { return svc.DeleteReferenceValues(ctx, nil) }},
		{"AppraiseQuote", func() error { _, err := svc.AppraiseQuote(ctx, nil); return err }},
	}
	for _, c := range checks {
		t.Run(c.verb, func(t *testing.T) {
			if err := c.call(); !stderrors.Is(err, ErrAttestationNilRequest) {
				t.Fatalf("%s(nil) = %v, want ErrAttestationNilRequest", c.verb, err)
			}
		})
	}
	if calls := fake.seen(); len(calls) != 0 {
		t.Fatalf("nil requests reached the fake: %+v", calls)
	}

	// ListEndorsements is the one verb whose request is optional: on the
	// in-tree path a nil request lists every kind, so it is delegated on
	// purpose as an empty request (never as nil).
	t.Run("ListEndorsements", func(t *testing.T) {
		listFake := newRecordingVerifier()
		listFake.err = nil
		listSvc := NewAttestationService(nil, nil, WithAttestationVerifier(listFake))
		got, err := listSvc.ListEndorsements(ctx, nil)
		if err != nil || got != listFake.endorsements {
			t.Fatalf("ListEndorsements(nil) = %v, %v; want the fake's list", got, err)
		}
		calls := listFake.seen()
		if len(calls) != 1 {
			t.Fatalf("ListEndorsements(nil) reached the fake %d times, want once", len(calls))
		}
		req, ok := calls[0].req.(*ListEndorsementsRequest)
		if !ok || req == nil || req.Kind != "" {
			t.Fatalf("ListEndorsements(nil) delegated request %#v, want an empty *ListEndorsementsRequest", calls[0].req)
		}
	})
}

// TestAttestationVerifierSeam_InvalidInputNotDelegated shows the service's
// transport-independent input checks run before the hand-off: an invalid
// name or a malformed endorsement or reference-values request is refused
// as invalid input, with the in-tree typed error, and the injected
// verifier never sees it.
func TestAttestationVerifierSeam_InvalidInputNotDelegated(t *testing.T) {
	const bad = "../escape"
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	checks := []struct {
		name string
		call func(AttestationService) error
		want any
	}{
		{"PutEndorsement/invalid-name", func(s AttestationService) error {
			_, err := s.PutEndorsement(ctx, &PutEndorsementRequest{Name: bad, Kind: EndorsementReferenceSigner, PublicKeyPEM: seamPublicKeyPEM()})
			return err
		}, new(*AttestationNameError)},
		{"PutEndorsement/reference-signer-without-key", func(s AttestationService) error {
			_, err := s.PutEndorsement(ctx, &PutEndorsementRequest{Name: "anchor", Kind: EndorsementReferenceSigner})
			return err
		}, new(*EndorsementInvalidError)},
		{"PutEndorsement/bad-public-key-pem", func(s AttestationService) error {
			_, err := s.PutEndorsement(ctx, &PutEndorsementRequest{Name: "anchor", Kind: EndorsementReferenceSigner, PublicKeyPEM: []byte("not pem")})
			return err
		}, new(*EndorsementInvalidError)},
		{"DeleteEndorsement/invalid-name", func(s AttestationService) error {
			return s.DeleteEndorsement(ctx, &DeleteEndorsementRequest{Name: bad})
		}, new(*AttestationNameError)},
		{"PutReferenceValues/invalid-name", func(s AttestationService) error {
			_, err := s.PutReferenceValues(ctx, &PutReferenceValuesRequest{Name: bad, SignedCoRIM: []byte("signed-corim")})
			return err
		}, new(*AttestationNameError)},
		{"PutReferenceValues/no-corim", func(s AttestationService) error {
			_, err := s.PutReferenceValues(ctx, &PutReferenceValuesRequest{Name: "golden"})
			return err
		}, new(*ReferenceValuesRejectedError)},
		{"GetReferenceValues/invalid-name", func(s AttestationService) error {
			_, err := s.GetReferenceValues(ctx, &GetReferenceValuesRequest{Name: bad})
			return err
		}, new(*AttestationNameError)},
		{"DeleteReferenceValues/invalid-name", func(s AttestationService) error {
			return s.DeleteReferenceValues(ctx, &DeleteReferenceValuesRequest{Name: bad})
		}, new(*AttestationNameError)},
	}
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			fake := newRecordingVerifier()
			svc := NewAttestationService(nil, nil, WithAttestationVerifier(fake))
			err := c.call(svc)
			if !stderrors.As(err, c.want) {
				t.Fatalf("error = %v, want %T", err, c.want)
			}
			if code := errors.Code(err); code != errors.ErrInvalidInput {
				t.Fatalf("error code = %v, want ErrInvalidInput", code)
			}
			if calls := fake.seen(); len(calls) != 0 {
				t.Fatalf("invalid input reached the fake: %+v", calls)
			}
		})
	}
}

// TestAttestationVerifierSeam_NoTenantRefused shows the service resolves
// the tenant before the hand-off and fails closed: with no tenant on ctx
// every verb is refused with the typed missing-tenant error and the
// injected verifier records no call.
func TestAttestationVerifierSeam_NoTenantRefused(t *testing.T) {
	for _, tc := range seamVerbs() {
		t.Run(tc.verb, func(t *testing.T) {
			fake := newRecordingVerifier()
			svc := NewAttestationService(nil, nil, WithAttestationVerifier(fake))
			_, err := tc.call(context.Background(), svc)
			var missing *tenantctx.MissingTenantError
			if !stderrors.As(err, &missing) {
				t.Fatalf("%s with no tenant = %v, want MissingTenantError", tc.verb, err)
			}
			if calls := fake.seen(); len(calls) != 0 {
				t.Fatalf("%s with no tenant reached the fake: %+v", tc.verb, calls)
			}
		})
	}
}

// TestAttestationVerifierSeam_TypedErrorCodeKept shows a typed error from
// the adapter keeps its meaning: a QBError keeps its code, and the
// service's own not-found error maps to ErrNotFound.
func TestAttestationVerifierSeam_TypedErrorCodeKept(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	for _, tc := range []struct {
		name string
		err  error
		want errors.ErrorCode
	}{
		{"qberror", &errors.QBError{Code: errors.ErrPreconditionFailed, Op: "xkms", Err: stderrors.New("busy")}, errors.ErrPreconditionFailed},
		{"not-found", &AttestationRecordNotFoundError{Kind: "reference values", Name: "golden"}, errors.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newRecordingVerifier()
			fake.err = tc.err
			svc := NewAttestationService(nil, nil, WithAttestationVerifier(fake))
			err := svc.DeleteReferenceValues(ctx, &DeleteReferenceValuesRequest{Name: "golden"})
			if !stderrors.Is(err, tc.err) {
				t.Fatalf("error = %v, want it to wrap %v", err, tc.err)
			}
			if code := errors.Code(err); code != tc.want {
				t.Fatalf("error code = %v, want %v", code, tc.want)
			}
		})
	}
}

// TestAttestationVerifierSeam_TypedNilVerifierKeepsInTreePath shows a nil
// pointer of a verifier type is treated as no verifier: the in-tree path
// answers and nothing panics on a nil receiver.
func TestAttestationVerifierSeam_TypedNilVerifierKeepsInTreePath(t *testing.T) {
	var typedNil *recordingVerifier
	svc := NewAttestationService(nil, nil, WithAttestationVerifier(typedNil))
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{
		Name:         "anchor",
		Kind:         EndorsementReferenceSigner,
		PublicKeyPEM: seamPublicKeyPEM(),
	})
	var unavailable *AttestationStoreUnavailableError
	if !stderrors.As(err, &unavailable) {
		t.Fatalf("PutEndorsement with a typed-nil verifier and no store = %v, want AttestationStoreUnavailableError", err)
	}

	cfg := MeasuredLaunchConfig{}
	b := &serviceBuilder{measuredLaunch: &cfg, attestationVerifier: typedNil}
	if err := b.checkAttestationVerifierWiring(); err != nil {
		t.Fatalf("a typed-nil verifier is no verifier, so measured launch is allowed: %v", err)
	}
}

// TestAttestationVerifierSeam_RevocationHonouredByLaunchCheck shows
// admission never trusts a store the public verbs no longer write. With a
// verifier injected, a reference-values set revoked through the public verb
// is deleted in the verifier, not in the in-tree store; the in-tree host
// appraiser therefore refuses every admission verb instead of admitting
// against the stale in-tree record, and a service is not built with both a
// verifier and measured launch.
func TestAttestationVerifierSeam_RevocationHonouredByLaunchCheck(t *testing.T) {
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	store := attestationtest.NewMemoryStore()
	fake := newRecordingVerifier()
	fake.err = nil

	svc := NewAttestationService(nil, nil, WithAttestationStore(store), WithAttestationVerifier(fake))
	if err := svc.DeleteReferenceValues(ctx, &DeleteReferenceValuesRequest{Name: "golden"}); err != nil {
		t.Fatalf("revoke through the public verb: %v", err)
	}
	if calls := fake.seen(); len(calls) != 1 || calls[0].verb != "DeleteReferenceValues" {
		t.Fatalf("the revocation must reach the injected verifier, saw %+v", calls)
	}

	appraiser, err := NewHostAppraiser(store, WithAttestationVerifier(fake))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appraiser.AppraiseHost(ctx, &orchestration.HostEvidence{ReferenceValues: "golden"}); !stderrors.Is(err, ErrHostAppraiserExternalVerifier) {
		t.Fatalf("AppraiseHost after revocation = %v, want ErrHostAppraiserExternalVerifier", err)
	}
	if err := appraiser.(*hostAppraiser).ApproveLaunch(ctx, "golden", 9, crypto.SHA256, make([]byte, 32)); !stderrors.Is(err, ErrHostAppraiserExternalVerifier) {
		t.Fatalf("ApproveLaunch after revocation = %v, want ErrHostAppraiserExternalVerifier", err)
	}
	if _, err := appraiser.ReferencePCRs(ctx, "golden", crypto.SHA256); !stderrors.Is(err, ErrHostAppraiserExternalVerifier) {
		t.Fatalf("ReferencePCRs after revocation = %v, want ErrHostAppraiserExternalVerifier", err)
	}
	if calls := fake.seen(); len(calls) != 1 {
		t.Fatalf("the refused admission verbs must not reach the verifier either, saw %+v", calls)
	}

	cfg := MeasuredLaunchConfig{}
	b := &serviceBuilder{measuredLaunch: &cfg, attestationVerifier: fake}
	if err := b.checkAttestationVerifierWiring(); !stderrors.Is(err, ErrMeasuredLaunchWithVerifier) {
		t.Fatalf("measured launch with a verifier = %v, want ErrMeasuredLaunchWithVerifier", err)
	}
	if err := (&serviceBuilder{attestationVerifier: fake}).checkAttestationVerifierWiring(); err != nil {
		t.Fatalf("a verifier without measured launch is allowed: %v", err)
	}
}
