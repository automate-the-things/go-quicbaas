package secureio

import "testing"

// bufEqual reports whether b holds exactly want. The comparison runs inside
// the buffer (constant time), so the bytes never leave protected memory.
func bufEqual(t *testing.T, b interface {
	EqualBytes([]byte) (bool, error)
}, want []byte) bool {
	t.Helper()
	eq, err := b.EqualBytes(want)
	if err != nil {
		t.Fatalf("EqualBytes: %v", err)
	}
	return eq
}
