package unit

import (
	"os"
	"testing"
)

// shortSocketDir returns a fresh directory whose path is short enough for a
// Unix socket under it: sun_path holds at most 108 bytes, and a test's own
// temporary directory can be longer than that leaves room for.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "s")
	if err == nil && len(dir) > 60 {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "s")
	}
	if err != nil {
		t.Fatalf("short socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
