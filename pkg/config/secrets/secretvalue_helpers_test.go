package secrets

import (
	"bytes"
	"context"
	"testing"
)

// secretEqual reports whether v holds exactly want, comparing inside the
// secret's borrow scope so the bytes never leave the protected buffer.
func secretEqual(t *testing.T, v *SecretValue, want []byte) bool {
	t.Helper()
	var eq bool
	if err := v.WithBytes(context.Background(), func(b []byte) error {
		eq = bytes.Equal(b, want)
		return nil
	}); err != nil {
		t.Fatalf("WithBytes: %v", err)
	}
	return eq
}

// secretLen returns the length of the bytes v holds.
func secretLen(t *testing.T, v *SecretValue) int {
	t.Helper()
	var n int
	if err := v.WithBytes(context.Background(), func(b []byte) error {
		n = len(b)
		return nil
	}); err != nil {
		t.Fatalf("WithBytes: %v", err)
	}
	return n
}

// secretsEqual reports whether a and b hold the same bytes.
func secretsEqual(t *testing.T, a, b *SecretValue) bool {
	t.Helper()
	var eq bool
	if err := a.WithBytes(context.Background(), func(ab []byte) error {
		eq = secretEqual(t, b, ab)
		return nil
	}); err != nil {
		t.Fatalf("WithBytes: %v", err)
	}
	return eq
}
