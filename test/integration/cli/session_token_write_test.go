//go:build integration

package cli

import (
	"errors"
	"io/fs"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	quicli "github.com/jeremyhahn/go-quicbaas/pkg/cli"
)

// TestSaveTokenSharedHomeNeverExposesPartialFile rewrites the shared token
// the way the runner's sessions do (quicli.SaveToken into a HOME that
// concurrent tests share) while concurrent readers load it the way the CLI
// does: every read that finds the file must parse into a token with a
// bearer (#3144).
func TestSaveTokenSharedHomeNeverExposesPartialFile(t *testing.T) {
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
			tok := &quicli.TokenData{AccessToken: bearers[i%2], ExpiresAt: expiresAt, TokenType: "Bearer"}
			if err := quicli.SaveToken(path, tok); err != nil {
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

	var files []string
	require.NoError(t, filepath.WalkDir(filepath.Dir(path), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		files = append(files, p)
		require.Equal(t, fs.FileMode(0o600), info.Mode().Perm(), p)
		return nil
	}))
	require.Len(t, files, 1, "no temporary token files may be left behind")
}
