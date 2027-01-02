package rest

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestUnroutedVerbsRefuseWithoutSending pins that every go-qrdb client verb
// QuicBaaS offers no route for refuses with go-qrdb's own
// *qrdbtransport.NotImplementedError, naming the verb, and sends nothing.
func TestUnroutedVerbsRefuseWithoutSending(t *testing.T) {
	var hits atomic.Int32
	srv := countingServer(&hits)
	t.Cleanup(srv.Close)
	tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = tr.Close() })
	ctx := context.Background()
	b, a, c := tr.Barrier(), tr.QRDBAudit(), tr.Credentials()

	calls := map[string]func() error{
		"BarrierInitialize": func() error {
			return b.BarrierInitialize(ctx, &qrdbtransport.BarrierInitializeRequest{Secret: []byte("passphrase")})
		},
		"BarrierInitializeShamir": func() error {
			_, err := b.BarrierInitializeShamir(ctx, &qrdbtransport.BarrierInitializeShamirRequest{Threshold: 2, TotalShares: 3})
			return err
		},
		"BarrierChangePassphrase": func() error {
			return b.BarrierChangePassphrase(ctx, &qrdbtransport.BarrierChangePassphraseRequest{})
		},
		"BarrierClusterUnseal": func() error { _, err := b.BarrierClusterUnseal(ctx); return err },
		"BarrierQuorumBegin": func() error {
			_, err := b.BarrierQuorumBegin(ctx, &qrdbtransport.QuorumBeginRequest{})
			return err
		},
		"BarrierQuorumSubmit": func() error {
			_, err := b.BarrierQuorumSubmit(ctx, &qrdbtransport.QuorumSubmitRequest{})
			return err
		},
		"BarrierRekeyStart": func() error {
			_, err := b.BarrierRekeyStart(ctx, &qrdbtransport.RekeyStartRequest{})
			return err
		},
		"BarrierOfficerRevoke": func() error {
			_, err := b.BarrierOfficerRevoke(ctx, &qrdbtransport.OfficerRevokeRequest{})
			return err
		},
		"VerifyChain":           func() error { _, err := a.VerifyChain(ctx); return err },
		"VerifyReplicatedChain": func() error { _, err := a.VerifyReplicatedChain(ctx, "t1"); return err },
		"CredentialMigrationConflicts": func() error {
			_, err := c.CredentialMigrationConflicts(ctx)
			return err
		},
		"CredentialResolveMigrationConflict": func() error {
			return c.CredentialResolveMigrationConflict(ctx, &qrdbtransport.CredentialResolveMigrationConflictRequest{})
		},
	}
	for verb, call := range calls {
		err := call()
		var notImpl *qrdbtransport.NotImplementedError
		if !errors.As(err, &notImpl) {
			t.Errorf("%s: got %v, want *qrdbtransport.NotImplementedError", verb, err)
			continue
		}
		if notImpl.Method != verb {
			t.Errorf("%s: refusal names %q", verb, notImpl.Method)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("requests reaching the server: got %d, want 0", n)
	}
}
