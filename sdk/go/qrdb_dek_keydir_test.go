package quicbaas

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

// dekKeyDir returns a temporary key directory for go-qrdb's built-in
// "software" key-wrap provider holding a fresh 32-byte key file for each
// tenant, named by the tenant ID: the key reference a go-qrdb keyring uses
// by default. The pinned go-qrdb keyring refuses to wrap without one.
func dekKeyDir(t *testing.T, tenants ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, tenant := range tenants {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			t.Fatalf("generate key-wrap key: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, tenant), key, 0o600); err != nil {
			t.Fatalf("write key-wrap key: %v", err)
		}
	}
	return dir
}
