//go:build integration

package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	quicli "github.com/jeremyhahn/go-quicbaas/pkg/cli"
)

// TestWriteSessionTokenNeverExposesPartialFile rewrites the shared token
// while concurrent readers load it the way the CLI does: every read that
// finds the file must parse into a token with a bearer (#3144).
func TestWriteSessionTokenNeverExposesPartialFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".quicbaas", "token")
	expiresAt := time.Now().Add(time.Hour).UTC()
	bearers := []string{"bearer-alpha-0123456789", "bearer-beta-9876543210-longer"}

	const rewrites = 200
	const readers = 4
	const readsPerReader = 200

	var wg sync.WaitGroup
	errCh := make(chan error, 1+readers)

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < rewrites; i++ {
			if err := writeSessionToken(path, bearers[i%2], expiresAt); err != nil {
				errCh <- err
				return
			}
		}
	}()

	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < readsPerReader; i++ {
				tok, err := quicli.LoadToken(path)
				if err != nil {
					if errors.Is(err, fs.ErrNotExist) {
						continue
					}
					errCh <- err
					return
				}
				if tok.AccessToken == "" {
					errCh <- errors.New("read a token with an empty access_token")
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary token files may be left behind")
}

// TestWriteSessionTokenSkipsUnchanged checks that rewriting the same token
// leaves the file untouched, so a reader never races a needless rewrite.
func TestWriteSessionTokenSkipsUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".quicbaas", "token")
	expiresAt := time.Now().Add(time.Hour).UTC()

	require.NoError(t, writeSessionToken(path, "bearer-same", expiresAt))
	before, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o600), before.Mode().Perm())

	time.Sleep(20 * time.Millisecond)
	require.NoError(t, writeSessionToken(path, "bearer-same", expiresAt))
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, os.SameFile(before, after), "same-token rewrite must keep the inode")
	require.Equal(t, before.ModTime(), after.ModTime(), "same-token rewrite must not touch the file")

	require.NoError(t, writeSessionToken(path, "bearer-other", expiresAt))
	changed, err := os.Stat(path)
	require.NoError(t, err)
	require.False(t, os.SameFile(before, changed), "a different token is renamed into place")
	require.Equal(t, fs.FileMode(0o600), changed.Mode().Perm())
}
