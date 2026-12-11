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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	stderrors "errors"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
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

func seamVerbs() []seamVerb {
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
			if !stderrors.Is(err, fake.err) {
				t.Fatalf("%s error = %v, want it to wrap the fake's error", tc.verb, err)
			}
			if code := seamErrorCode(err); code != errors.ErrUnavailable {
				t.Fatalf("%s error code = %v, want ErrUnavailable for an untyped adapter failure", tc.verb, code)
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
}

// seamPublicKeyPEM returns a fresh P-256 public key in PEM, a valid
// reference-signer endorsement body.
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

// seamErrorCode returns the QBError code err carries, or the zero code when
// it carries none.
func seamErrorCode(err error) errors.ErrorCode {
	var qb *errors.QBError
	if stderrors.As(err, &qb) {
		return qb.Code
	}
	var none errors.ErrorCode
	return none
}

// A nil ListEndorsements request is a list of every kind: with a verifier
// injected it is delegated as an empty request, never as nil.
func TestAttestationVerifierSeam_NilListEndorsementsDelegatesEmptyRequest(t *testing.T) {
	fake := newRecordingVerifier()
	fake.err = nil
	svc := NewAttestationService(nil, nil, WithAttestationVerifier(fake))
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	got, err := svc.ListEndorsements(ctx, nil)
	if err != nil || got != fake.endorsements {
		t.Fatalf("ListEndorsements(nil) = %v, %v; want the fake's response", got, err)
	}
	calls := fake.seen()
	if len(calls) != 1 {
		t.Fatalf("ListEndorsements(nil) reached the fake %d times, want once", len(calls))
	}
	req, ok := calls[0].req.(*ListEndorsementsRequest)
	if !ok || req == nil || req.Kind != "" {
		t.Fatalf("fake saw %#v, want an empty non-nil ListEndorsementsRequest", calls[0].req)
	}
}

// With a verifier injected, a request with no tenant is refused by the
// service before it reaches the adapter: tenant scoping does not rest on
// the adapter honouring ctx.
func TestAttestationVerifierSeam_NoTenantRefusedBeforeDelegation(t *testing.T) {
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

// With a verifier injected, the transport-independent input checks still
// run first: an invalid name, endorsement or empty CoRIM never reaches the
// adapter and is reported as invalid input.
func TestAttestationVerifierSeam_InvalidInputNotDelegated(t *testing.T) {
	fake := newRecordingVerifier()
	svc := NewAttestationService(nil, nil, WithAttestationVerifier(fake))
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	checks := []struct {
		name string
		call func() error
	}{
		{"PutEndorsement bad name", func() error {
			_, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "../escape/x", Kind: EndorsementReferenceSigner, PublicKeyPEM: seamPublicKeyPEM()})
			return err
		}},
		{"PutEndorsement reference-signer without a key", func() error {
			_, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "anchor", Kind: EndorsementReferenceSigner})
			return err
		}},
		{"PutEndorsement unknown kind", func() error {
			_, err := svc.PutEndorsement(ctx, &PutEndorsementRequest{Name: "anchor", Kind: "bogus", PublicKeyPEM: seamPublicKeyPEM()})
			return err
		}},
		{"DeleteEndorsement bad name", func() error {
			return svc.DeleteEndorsement(ctx, &DeleteEndorsementRequest{Name: ""})
		}},
		{"PutReferenceValues bad name", func() error {
			_, err := svc.PutReferenceValues(ctx, &PutReferenceValuesRequest{Name: "a/b", SignedCoRIM: []byte("x")})
			return err
		}},
		{"PutReferenceValues without CoRIM", func() error {
			_, err := svc.PutReferenceValues(ctx, &PutReferenceValuesRequest{Name: "golden"})
			return err
		}},
		{"GetReferenceValues bad name", func() error {
			_, err := svc.GetReferenceValues(ctx, &GetReferenceValuesRequest{Name: "a/b"})
			return err
		}},
		{"DeleteReferenceValues bad name", func() error {
			return svc.DeleteReferenceValues(ctx, &DeleteReferenceValuesRequest{Name: ""})
		}},
	}
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if code := seamErrorCode(c.call()); code != errors.ErrInvalidInput {
				t.Fatalf("%s: code %v, want ErrInvalidInput", c.name, code)
			}
		})
	}
	if calls := fake.seen(); len(calls) != 0 {
		t.Fatalf("invalid requests reached the fake: %+v", calls)
	}
}

// A typed error from the adapter keeps its own code; an untyped one is
// reported as the Verifier being unavailable (checked per verb in
// TestAttestationVerifierSeam_EveryVerbDelegates).
func TestAttestationVerifierSeam_TypedAdapterErrorKeepsCode(t *testing.T) {
	fake := newRecordingVerifier()
	fake.err = &errors.QBError{Code: errors.ErrNotFound, Op: "xkms.GetReferenceValues", Err: stderrors.New("no such reference values")}
	svc := NewAttestationService(nil, nil, WithAttestationVerifier(fake))
	ctx := tenantctx.WithTenant(context.Background(), "acme")

	_, err := svc.GetReferenceValues(ctx, &GetReferenceValuesRequest{Name: "golden"})
	if code := seamErrorCode(err); code != errors.ErrNotFound {
		t.Fatalf("GetReferenceValues error %v: code %v, want the adapter's ErrNotFound", err, code)
	}
}

// A typed nil verifier (a nil pointer behind the interface) is no verifier:
// the in-tree path answers instead of the service panicking on it.
func TestAttestationVerifierSeam_TypedNilVerifierKeepsInTreePath(t *testing.T) {
	var typedNil *recordingVerifier
	if got := NormalizeAttestationVerifier(typedNil); got != nil {
		t.Fatalf("NormalizeAttestationVerifier(typed nil) = %#v, want nil", got)
	}
	if got := NormalizeAttestationVerifier(nil); got != nil {
		t.Fatalf("NormalizeAttestationVerifier(nil) = %#v, want nil", got)
	}
	fake := newRecordingVerifier()
	if got := NormalizeAttestationVerifier(fake); got != fake {
		t.Fatalf("NormalizeAttestationVerifier(fake) = %#v, want the fake", got)
	}

	svc := NewAttestationService(nil, nil, WithAttestationVerifier(typedNil))
	ctx := tenantctx.WithTenant(context.Background(), "acme")
	_, err := svc.ListReferenceValues(ctx)
	var unavailable *AttestationStoreUnavailableError
	if !stderrors.As(err, &unavailable) {
		t.Fatalf("ListReferenceValues with a typed-nil verifier = %v, want the in-tree AttestationStoreUnavailableError", err)
	}

	b := (&serviceBuilder{}).WithAttestationVerifier(typedNil).(*serviceBuilder)
	if b.attestationVerifier != nil {
		t.Fatalf("builder kept a typed-nil verifier: %#v", b.attestationVerifier)
	}
}

// Measured launch admits images against the in-tree store, which an
// injected verifier does not write: a revocation through the verifier would
// never reach launch admission, so the two are refused together.
func TestAttestationVerifierSeam_MeasuredLaunchWithVerifierRefused(t *testing.T) {
	store := attestationtest.NewMemoryStore()
	cfg := MeasuredLaunchConfig{TPM: untouchedTPM{t: t}, Runtime: unstartedRuntime{t: t}}

	b := &serviceBuilder{measuredLaunch: &cfg}
	b.WithAttestationVerifier(newRecordingVerifier())
	if _, rt, err := b.resolveContainerAttestor(store, quietLogger{}); !stderrors.Is(err, ErrMeasuredLaunchWithVerifier) || rt != nil {
		t.Fatalf("measured launch with a verifier = %v, %v; want ErrMeasuredLaunchWithVerifier and no runtime", rt, err)
	}

	b = &serviceBuilder{measuredLaunch: &cfg}
	b.WithAttestationVerifier((*recordingVerifier)(nil))
	if _, rt, err := b.resolveContainerAttestor(store, quietLogger{}); err != nil || rt == nil {
		t.Fatalf("measured launch with a typed-nil verifier = %v, %v; want the runtime built", rt, err)
	}
}
