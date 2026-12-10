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
	putE := &PutEndorsementRequest{Name: "anchor"}
	listE := &ListEndorsementsRequest{}
	delE := &DeleteEndorsementRequest{Name: "anchor"}
	putRV := &PutReferenceValuesRequest{Name: "golden"}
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
			if err != fake.err {
				t.Fatalf("%s error = %v, want the fake's error unchanged", tc.verb, err)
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
