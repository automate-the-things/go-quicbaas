package iam

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestSigningKeyManager_DisplacedKeyLeavesWithItsVersion proves a key a node
// held by itself in place of a stored version takes no place in the rotation
// overlap, whether the re-read of the version or a peer's rotation displaced
// it, and stops verifying when that version does.
func TestSigningKeyManager_DisplacedKeyLeavesWithItsVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		earlier  int
		rereadAt bool
	}{
		"re-read of a first version":               {rereadAt: true},
		"re-read of a rotated version":             {earlier: 1, rereadAt: true},
		"peer rotation replaces a first version":   {},
		"peer rotation replaces a rotated version": {earlier: 1},
	} {
		t.Run(name, func(t *testing.T) {
			setupSharedSigningXKMS(t)
			a := newRereadManager(t, sharedSigningBackend)
			rotate := func() string {
				t.Helper()
				if err := a.Rotate(); err != nil {
					t.Fatalf("A rotate: %v", err)
				}
				return a.load().current.kid
			}
			for range tc.earlier {
				rotate()
			}
			heldPlaceOf := a.load().current.kid
			b := newRereadManager(t, sharedSigningBackend)
			foreignKID := holdForeignKey(t, b)
			logs := captureSigningKeyLog(t, sharedSigningBackend)
			refresh := func() {
				t.Helper()
				if err := b.Refresh(); err != nil {
					t.Fatalf("B refresh: %v", err)
				}
			}
			verifies := func(kid string) bool {
				t.Helper()
				_, err := b.publicForKID(kid)
				if err != nil && !errors.As(err, new(*UnknownKeyIDError)) {
					t.Fatalf("lookup of %q: %v", kid, err)
				}
				_, signErr := b.SignerForKID(kid)
				if published := len(b.JWKS().Key(kid)) == 1; published != (err == nil) || published != (signErr == nil) {
					t.Fatalf("kid %q: published %v, lookup %v, signer %v", kid, published, err, signErr)
				}
				return err == nil
			}

			if tc.rereadAt {
				refresh()
			}
			nextKID := rotate()
			refresh()
			for what, kid := range map[string]string{
				"the version held in place of": heldPlaceOf, "the displaced key": foreignKID, "the new version": nextKID,
			} {
				if !verifies(kid) {
					t.Errorf("B refuses %s after the rotation", what)
				}
			}
			if got := strings.Count(logs.String(), rereadLogRepaired); got != 1 {
				t.Errorf("want one warning of the displaced key, got %d: %s", got, logs.String())
			}
			if kid, _, _ := b.Current(); kid != nextKID {
				t.Errorf("B signs with %q, want %q", kid, nextKID)
			}

			lastKID := rotate()
			refresh()
			for what, kid := range map[string]string{"the version held in place of": heldPlaceOf, "the displaced key": foreignKID} {
				if verifies(kid) {
					t.Errorf("B still verifies %s two versions on", what)
				}
			}
			if !verifies(nextKID) || !verifies(lastKID) {
				t.Error("B refuses a version of the overlap")
			}
			if _, err := b.PublicForKID(context.Background(), foreignKID); !errors.As(err, new(*UnknownKeyIDError)) {
				t.Errorf("lookup of the displaced key: %v, want UnknownKeyIDError", err)
			}
		})
	}
}
