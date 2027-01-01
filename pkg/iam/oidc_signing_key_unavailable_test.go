package iam

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// refusalLog is the message of the warning on a refused key ID.
const refusalLog = "its signing key id is not among the stored keys"

// hourCutoffs ends the trust in an adopted key in an hour.
type hourCutoffs struct{}

// Cutoff returns an hour from now.
func (hourCutoffs) Cutoff(context.Context, string, string, string) (time.Time, error) {
	return time.Now().Add(time.Hour), nil
}

// Now is the wall clock.
func (hourCutoffs) Now() time.Time { return time.Now() }

// captureSigningKeyLog gives the managers on backend a text logger, as the
// server hands them its own, and returns what it writes.
func captureSigningKeyLog(t *testing.T, backend string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	SetSigningKeyLogger(backend, slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { SetSigningKeyLogger(backend, nil) })
	return &buf
}

// verifyOn verifies tok on node n with its next unknown-kid refresh due.
func verifyOn(n *sharedSigningNode, tok string) error {
	n.global.lastUnknownKIDRefresh.Store(0)
	_, err := n.provider.parseVerifiedAccessTokenClaims(context.Background(), tok)
	return err
}

// TestOIDCProvider_UnreadableNewVersionIsUnavailable proves a node that
// cannot read the key version a peer rotated to says the keys are
// unavailable, not that the key ID is unknown, also to a lookup within the
// interval of the failed read, and verifies the same token once the read
// works, without a restart.
func TestOIDCProvider_UnreadableNewVersionIsUnavailable(t *testing.T) {
	keys := setupRereadBackend(t)
	a := newSigningNodeOn(t, "", rereadSigningBackend)
	b := newSigningNodeOn(t, "", rereadSigningBackend)
	if err := a.global.Rotate(); err != nil {
		t.Fatalf("A rotate: %v", err)
	}
	tok := a.mint(t, "ordinary-tenant")
	kid, _ := xkms.JWTExtractKID(tok)

	keys.down.Store(true)
	for _, lookup := range []string{"the failed read", "the rest of its interval"} {
		_, err := b.global.PublicForKID(context.Background(), kid)
		var unavailable *UnknownKIDRefreshError
		if !errors.As(err, &unavailable) || !errors.Is(err, errRereadStorage) {
			t.Fatalf("%s: %v, want UnknownKIDRefreshError with its cause", lookup, err)
		}
		if unavailable.CN != OIDCSigningKeyCN {
			t.Fatalf("%s names the key %q", lookup, unavailable.CN)
		}
	}
	if err := verifyOn(b, tok); !errors.As(err, new(*UnknownKIDRefreshError)) {
		t.Fatalf("B verifying while the store is down: %v, want UnknownKIDRefreshError", err)
	}

	keys.down.Store(false)
	if err := verifyOn(b, tok); err != nil {
		t.Fatalf("B verifying once the store is back: %v", err)
	}
	b.global.lastUnknownKIDRefresh.Store(0)
	if _, err := b.global.PublicForKID(context.Background(), "never-issued-kid"); !errors.As(err, new(*UnknownKeyIDError)) {
		t.Fatalf("a kid no key has: %v, want UnknownKeyIDError", err)
	}
}

// TestSigningKeyManager_RefusedKIDIsLogged proves a refusal after the stored
// keys were read is one warning per interval, in the logger the manager's
// backend was given, with the refused kid, the kids held and the record's
// version.
func TestSigningKeyManager_RefusedKIDIsLogged(t *testing.T) {
	for name, rotated := range map[string]bool{"no version record": false, "a version record": true} {
		t.Run(name, func(t *testing.T) {
			setupSharedSigningXKMS(t)
			advance := fakeRefreshClock(t)
			logs := captureSigningKeyLog(t, sharedSigningBackend)
			m := newRereadManager(t, sharedSigningBackend)
			record, previousKID := "record_version=none", ""
			if rotated {
				previousKID = m.load().current.kid
				if err := m.Rotate(); err != nil {
					t.Fatalf("rotate: %v", err)
				}
				record = "record_version=2"
			}
			older, err := NewSigningKeyManagerFromXKMS(OIDCSigningKeyCN, "")
			if err != nil {
				t.Fatalf("key of the default backend: %v", err)
			}
			adoptedKID := older.load().current.kid
			SetAdoptionCutoffs(sharedSigningBackend, hourCutoffs{})
			t.Cleanup(func() { SetAdoptionCutoffs(sharedSigningBackend, nil) })
			if err := m.AdoptDefaultBackendKey(); err != nil {
				t.Fatalf("adopt: %v", err)
			}

			refused := "refused-kid-" + strings.Repeat("x", 2*maxLoggedKID)
			refuse := func() {
				t.Helper()
				m.lastUnknownKIDRefresh.Store(0)
				if _, err := m.PublicForKID(context.Background(), refused); !errors.As(err, new(*UnknownKeyIDError)) {
					t.Fatalf("refused kid: %v, want UnknownKeyIDError", err)
				}
			}
			refuse()
			refuse()
			lines := refusalLines(logs)
			if len(lines) != 1 {
				t.Fatalf("want one warning within the interval, got: %q", lines)
			}
			for _, want := range []string{
				"level=WARN", refused[:maxLoggedKID], m.load().current.kid, previousKID, adoptedKID, record,
			} {
				if !strings.Contains(lines[0], want) {
					t.Errorf("the warning lacks %q: %s", want, lines[0])
				}
			}
			if strings.Contains(lines[0], refused) {
				t.Errorf("the warning carries the whole of an overlong kid: %s", lines[0])
			}
			advance(signingKeyRefreshWarnInterval)
			refuse()
			if lines := refusalLines(logs); len(lines) != 2 {
				t.Fatalf("want a second warning after the interval, got: %q", lines)
			}
		})
	}
}

// refusalLines returns the lines of logs that warn of a refused key ID.
func refusalLines(logs *bytes.Buffer) []string {
	var lines []string
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, refusalLog) {
			lines = append(lines, line)
		}
	}
	return lines
}
