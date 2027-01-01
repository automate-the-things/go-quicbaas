package service

import (
	"context"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/service/attestationtest"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// TestAttestationResults_RecordsEveryAppraisal proves AppraiseQuote records
// its result in the go-qrdb attestation results, latest per attestation key
// and per tenant, replacing go-trusted-platform's attestation store.
func TestAttestationResults_RecordsEveryAppraisal(t *testing.T) {
	w := newVerifierWorld(t)
	w.endorse(t)
	results, err := NewAttestationResults(w.store)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := results.Latest(w.ctx, w.ak.CertificatePEM()); err != nil || found {
		t.Fatalf("before any appraisal: found=%v err=%v", found, err)
	}

	nonce := []byte("results-nonce")
	w.appraise(t, w.pcrs, nonce, nonce)
	rec, found, err := results.Latest(w.ctx, w.ak.CertificatePEM())
	if err != nil || !found || !rec.Result.Verified || rec.Subject != AttestationSubject(w.ak.CertificatePEM()) {
		t.Fatalf("Latest = %+v, %v, %v", rec, found, err)
	}

	// A later appraisal whose quote does not verify proves no possession of
	// the key, so it does not replace the latest result (Codex round-6 P1).
	w.appraise(t, w.pcrs, nonce, []byte("other-nonce"))
	if rec, _, _ = results.Latest(w.ctx, w.ak.CertificatePEM()); !rec.Result.Verified || rec.Result.CryptographicFailure {
		t.Fatalf("an unverified quote must not replace the latest result: %+v", rec.Result)
	}
	list, err := results.List(w.ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %+v, %v", list, err)
	}

	other := tenantctx.WithTenant(context.Background(), "globex")
	if list, err := results.List(other); err != nil || len(list) != 0 {
		t.Fatalf("another tenant sees the results: %+v, %v", list, err)
	}
}

// failingPutStore fails every write.
// TestAttestationResults_ReplayedOlderQuoteDoesNotReplaceLatest: the TPM
// clock only moves forward, so a passing quote replayed after a newer
// failing one is appraised but leaves the failure as the latest verdict.
func TestAttestationResults_ReplayedOlderQuoteDoesNotReplaceLatest(t *testing.T) {
	w := newVerifierWorld(t)
	w.endorse(t)
	results, err := NewAttestationResults(w.store)
	if err != nil {
		t.Fatal(err)
	}
	appraiseAt := func(pcrs map[uint32][]byte, nonce []byte, clock uint64) *AttestationResult {
		t.Helper()
		quote, err := attestationtest.SignQuoteAt(w.ak, pcrs, nonce, clock)
		if err != nil {
			t.Fatal(err)
		}
		result, err := w.svc.AppraiseQuote(w.ctx, &AppraiseQuoteRequest{
			AKCertificatePEM: w.ak.CertificatePEM(),
			Quote:            quote.Attest,
			Signature:        quote.Signature,
			Nonce:            nonce,
			PCRs:             pcrs,
			ReferenceValues:  "golden",
		})
		if err != nil {
			t.Fatalf("AppraiseQuote: %v", err)
		}
		return result
	}

	tampered := attestationtest.PCRValues(0, 4, 7)
	tampered[4] = attestationtest.PCRValues(9)[9]
	if r := appraiseAt(tampered, []byte("newer"), 200); r.Verified {
		t.Fatalf("tampered quote verified: %+v", r)
	}
	if r := appraiseAt(w.pcrs, []byte("older"), 100); !r.Verified {
		t.Fatalf("replayed genuine quote did not verify: %+v", r)
	}
	rec, found, err := results.Latest(w.ctx, w.ak.CertificatePEM())
	if err != nil || !found {
		t.Fatalf("Latest: found=%v err=%v", found, err)
	}
	if rec.Result.Verified || !rec.Result.CryptographicFailure || rec.QuoteClock != 200 {
		t.Fatalf("a replayed older quote replaced the latest verdict: clock=%d %+v", rec.QuoteClock, rec.Result)
	}

	// A newer quote still replaces it.
	if r := appraiseAt(w.pcrs, []byte("newest"), 300); !r.Verified {
		t.Fatalf("newer genuine quote did not verify: %+v", r)
	}
	if rec, _, _ = results.Latest(w.ctx, w.ak.CertificatePEM()); !rec.Result.Verified || rec.QuoteClock != 300 {
		t.Fatalf("a newer quote did not replace the latest verdict: clock=%d %+v", rec.QuoteClock, rec.Result)
	}
}

type failingPutStore struct{ AttestationStore }

func (failingPutStore) Put(context.Context, string, []byte) error { return errUnavailableStore }

var errUnavailableStore = context.DeadlineExceeded

func TestAttestationResults_UnrecordedAppraisalIsAnError(t *testing.T) {
	w := newVerifierWorld(t)
	w.endorse(t)
	svc := NewAttestationService(nil, nil, WithAttestationStore(failingPutStore{w.store}))
	quote, err := attestationtest.SignQuote(w.ak, w.pcrs, []byte("n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AppraiseQuote(w.ctx, &AppraiseQuoteRequest{
		AKCertificatePEM: w.ak.CertificatePEM(), Quote: quote.Attest, Signature: quote.Signature,
		Nonce: []byte("n"), PCRs: w.pcrs, ReferenceValues: "golden",
	}); err == nil {
		t.Fatal("an appraisal whose result was not recorded must not be returned")
	}
	if _, err := NewAttestationResults(nil); err != ErrAttestationResultsConfig {
		t.Fatalf("nil store: %v", err)
	}
}
