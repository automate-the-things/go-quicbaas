// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

// Package cli provides tests for token storage functionality.
package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGetDefaultTokenPath tests default token path retrieval.
func TestGetDefaultTokenPath(t *testing.T) {
	path, err := GetDefaultTokenPath()
	require.NoError(t, err)
	assert.NotEmpty(t, path)
	assert.Contains(t, path, ".quicbaas")
	assert.Contains(t, path, "token")
}

// TestSaveAndLoadToken tests token save and load operations.
func TestSaveAndLoadToken(t *testing.T) {
	tmpDir := t.TempDir()
	tokenPath := filepath.Join(tmpDir, "token")

	t.Run("save and load valid token", func(t *testing.T) {
		token := &TokenData{
			AccessToken:  "test-access-token",
			RefreshToken: "test-refresh-token",
			ExpiresAt:    time.Now().Add(1 * time.Hour),
			TokenType:    "Bearer",
		}

		// Save token
		err := SaveToken(tokenPath, token)
		require.NoError(t, err)

		// Only the owner can reach the store or read the record in it.
		require.NoError(t, filepath.WalkDir(tokenPath, func(path string, d fs.DirEntry, err error) error {
			require.NoError(t, err)
			info, err := d.Info()
			require.NoError(t, err)
			assert.Zero(t, info.Mode().Perm()&0o077, "%s is open to others: %o", path, info.Mode().Perm())
			return nil
		}))

		// Load token
		loadedToken, err := LoadToken(tokenPath)
		require.NoError(t, err)
		assert.Equal(t, token.AccessToken, loadedToken.AccessToken)
		assert.Equal(t, token.RefreshToken, loadedToken.RefreshToken)
		assert.Equal(t, token.TokenType, loadedToken.TokenType)
		assert.WithinDuration(t, token.ExpiresAt, loadedToken.ExpiresAt, time.Second)
	})

	t.Run("save token creates directory", func(t *testing.T) {
		nestedPath := filepath.Join(tmpDir, "nested", "dir", "token")
		token := &TokenData{
			AccessToken: "test",
			ExpiresAt:   time.Now().Add(1 * time.Hour),
		}

		err := SaveToken(nestedPath, token)
		require.NoError(t, err)

		// Verify directory was created
		dirInfo, err := os.Stat(filepath.Dir(nestedPath))
		require.NoError(t, err)
		assert.True(t, dirInfo.IsDir())
	})

	t.Run("load nonexistent token", func(t *testing.T) {
		nonexistentPath := filepath.Join(tmpDir, "nonexistent")
		_, err := LoadToken(nonexistentPath)
		assert.Error(t, err)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("load corrupted token", func(t *testing.T) {
		corruptedPath := filepath.Join(tmpDir, "corrupted")
		require.NoError(t, SaveToken(corruptedPath, &TokenData{AccessToken: "test"}))
		require.NoError(t, filepath.WalkDir(corruptedPath, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			return os.WriteFile(path, []byte("invalid json"), 0o600)
		}))

		_, err := LoadToken(corruptedPath)
		require.Error(t, err)
		assert.False(t, os.IsNotExist(err), "a damaged session must not read as signed out")
	})

	t.Run("a plain file is refused, then replaced by the next save", func(t *testing.T) {
		plainPath := filepath.Join(tmpDir, "plain")
		require.NoError(t, os.WriteFile(plainPath, []byte(`{"access_token":"old"}`), 0o600))
		_, err := LoadToken(plainPath)
		require.ErrorContains(t, err, "is not a token store")

		require.NoError(t, SaveToken(plainPath, &TokenData{AccessToken: "new"}))
		got, err := LoadToken(plainPath)
		require.NoError(t, err)
		assert.Equal(t, "new", got.AccessToken)
	})

	t.Run("a store without a session is not exist", func(t *testing.T) {
		_, err := LoadToken(t.TempDir())
		assert.True(t, os.IsNotExist(err), "got %v", err)
	})

	t.Run("readers beside a writer never see a partial token", func(t *testing.T) {
		path := filepath.Join(tmpDir, "shared")
		require.NoError(t, SaveToken(path, &TokenData{AccessToken: "token"}))
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range 50 {
					got, err := LoadToken(path)
					if !assert.NoError(t, err) || !assert.Equal(t, "token", got.AccessToken) {
						return
					}
				}
			}()
		}
		for range 50 {
			require.NoError(t, SaveToken(path, &TokenData{AccessToken: "token"}))
		}
		wg.Wait()
	})
}

// TestDeleteToken tests token deletion.
func TestDeleteToken(t *testing.T) {
	tmpDir := t.TempDir()

	t.Run("delete existing token", func(t *testing.T) {
		tokenPath := filepath.Join(tmpDir, "token1")
		token := &TokenData{
			AccessToken: "test",
			ExpiresAt:   time.Now().Add(1 * time.Hour),
		}

		// Create token
		err := SaveToken(tokenPath, token)
		require.NoError(t, err)

		// Delete token
		err = DeleteToken(tokenPath)
		require.NoError(t, err)

		// The session is gone. The store's empty directories stay.
		_, err = LoadToken(tokenPath)
		assert.True(t, os.IsNotExist(err), "got %v", err)
		require.NoError(t, filepath.WalkDir(tokenPath, func(name string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				t.Errorf("%s is left in the store", name)
			}
			return err
		}))
	})

	t.Run("delete keeps files that are not the CLI's", func(t *testing.T) {
		dir := t.TempDir()
		other := filepath.Join(dir, "notes.txt")
		require.NoError(t, os.WriteFile(other, []byte("mine"), 0o600))
		require.NoError(t, SaveToken(dir, &TokenData{AccessToken: "test"}))
		require.NoError(t, DeleteToken(dir))

		_, err := LoadToken(dir)
		assert.True(t, os.IsNotExist(err), "got %v", err)
		_, err = os.Stat(other)
		assert.NoError(t, err)
	})

	t.Run("delete nonexistent token", func(t *testing.T) {
		nonexistentPath := filepath.Join(tmpDir, "nonexistent")
		err := DeleteToken(nonexistentPath)
		assert.NoError(t, err) // Should not error when file doesn't exist
	})
}

// TestIsTokenValid tests token validation.
// oldToken is the token file an earlier release wrote.
const oldToken = `{
  "access_token": "old-access",
  "refresh_token": "old-refresh",
  "expires_at": "2026-01-02T03:04:05Z",
  "token_type": "Bearer"
}`

func writeTokenFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// requireOnlyFile checks that path still holds content and that nothing was
// left beside it.
func requireOnlyFile(t *testing.T, path, content string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, content, string(data))
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

// TestTokenFile_UnrelatedFileIsRefused: a file that is not an earlier
// release's token is neither replaced, read nor deleted.
func TestTokenFile_UnrelatedFileIsRefused(t *testing.T) {
	for name, content := range map[string]string{
		"text":            "my notes",
		"empty":           "",
		"other json":      `{"access_token":"a","project":"mine"}`,
		"no access token": `{"token_type":"Bearer"}`,
		"json lines":      oldToken + "\n{}",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTokenFile(t, content)
			var refused *NotTokenFileError
			assert.ErrorAs(t, SaveToken(path, &TokenData{AccessToken: "new"}), &refused)
			requireOnlyFile(t, path, content)
			assert.ErrorAs(t, DeleteToken(path), &refused)
			requireOnlyFile(t, path, content)
			_, err := LoadToken(path)
			require.ErrorAs(t, err, &refused)
			assert.Contains(t, err.Error(), path)
		})
	}
}

// TestTokenFile_OldTokenIsReplacedOrDeleted: the token of an earlier release
// gives way to the store, and a delete removes it.
func TestTokenFile_OldTokenIsReplacedOrDeleted(t *testing.T) {
	path := writeTokenFile(t, oldToken+"\n")
	require.NoError(t, SaveToken(path, &TokenData{AccessToken: "new"}))
	loaded, err := LoadToken(path)
	require.NoError(t, err)
	assert.Equal(t, "new", loaded.AccessToken)
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "the old token or the staged store is left")

	path = writeTokenFile(t, oldToken)
	require.NoError(t, DeleteToken(path))
	_, err = os.Lstat(path)
	assert.True(t, os.IsNotExist(err), "got %v", err)
}

// TestTokenFile_FailedSaveKeepsTheOldToken: the old token is not touched
// until the new one is stored.
func TestTokenFile_FailedSaveKeepsTheOldToken(t *testing.T) {
	path := writeTokenFile(t, oldToken)
	// JSON has no form for a year past 9999, so the store refuses the record.
	unstorable := &TokenData{AccessToken: "new", ExpiresAt: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}
	require.Error(t, SaveToken(path, unstorable))
	requireOnlyFile(t, path, oldToken)
}

func TestIsTokenValid(t *testing.T) {
	t.Run("valid token", func(t *testing.T) {
		token := &TokenData{
			ExpiresAt: time.Now().Add(1 * time.Hour),
		}
		assert.True(t, IsTokenValid(token))
	})

	t.Run("expired token", func(t *testing.T) {
		token := &TokenData{
			ExpiresAt: time.Now().Add(-1 * time.Hour),
		}
		assert.False(t, IsTokenValid(token))
	})

	t.Run("token expiring soon", func(t *testing.T) {
		token := &TokenData{
			ExpiresAt: time.Now().Add(1 * time.Second),
		}
		assert.True(t, IsTokenValid(token))
	})

	t.Run("token just expired", func(t *testing.T) {
		token := &TokenData{
			ExpiresAt: time.Now().Add(-1 * time.Millisecond),
		}
		assert.False(t, IsTokenValid(token))
	})
}

// TestFormatTokenInfo tests token information formatting.
func TestFormatTokenInfo(t *testing.T) {
	t.Run("valid token", func(t *testing.T) {
		token := &TokenData{
			AccessToken:  "very-long-access-token-that-should-be-truncated",
			RefreshToken: "refresh-token",
			ExpiresAt:    time.Now().Add(1 * time.Hour),
			TokenType:    "Bearer",
		}

		output := FormatTokenInfo(token)
		assert.Contains(t, output, "Token:")
		assert.Contains(t, output, "Type: Bearer")
		assert.Contains(t, output, "Expires:")
		assert.Contains(t, output, "Status: valid")
		assert.Contains(t, output, "...")
	})

	t.Run("expired token", func(t *testing.T) {
		token := &TokenData{
			AccessToken: "expired-access-token-abc",
			TokenType:   "Bearer",
			ExpiresAt:   time.Now().Add(-1 * time.Hour),
		}

		output := FormatTokenInfo(token)
		assert.Contains(t, output, "Status: expired")
	})
}

// TestTokenData tests TokenData structure.
func TestTokenData(t *testing.T) {
	now := time.Now()
	token := &TokenData{
		AccessToken:  "access-123",
		RefreshToken: "refresh-456",
		ExpiresAt:    now.Add(1 * time.Hour),
		TokenType:    "Bearer",
	}

	// Test JSON serialization
	data, err := json.Marshal(token)
	require.NoError(t, err)

	var decoded TokenData
	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)
	assert.Equal(t, token.AccessToken, decoded.AccessToken)
	assert.Equal(t, token.RefreshToken, decoded.RefreshToken)
	assert.Equal(t, token.TokenType, decoded.TokenType)
}

// BenchmarkSaveToken benchmarks token save operation.
func BenchmarkSaveToken(b *testing.B) {
	tmpDir := b.TempDir()
	token := &TokenData{
		AccessToken:  "benchmark-token",
		RefreshToken: "refresh-token",
		ExpiresAt:    time.Now().Add(1 * time.Hour),
		TokenType:    "Bearer",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tokenPath := filepath.Join(tmpDir, "token")
		SaveToken(tokenPath, token)
	}
}

// BenchmarkLoadToken benchmarks token load operation.
func BenchmarkLoadToken(b *testing.B) {
	tmpDir := b.TempDir()
	tokenPath := filepath.Join(tmpDir, "token")
	token := &TokenData{
		AccessToken:  "benchmark-token",
		RefreshToken: "refresh-token",
		ExpiresAt:    time.Now().Add(1 * time.Hour),
		TokenType:    "Bearer",
	}
	SaveToken(tokenPath, token)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		LoadToken(tokenPath)
	}
}

// BenchmarkIsTokenValid benchmarks token validation.
func BenchmarkIsTokenValid(b *testing.B) {
	token := &TokenData{
		ExpiresAt: time.Now().Add(1 * time.Hour),
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		IsTokenValid(token)
	}
}

// =============================================================================
// Consolidated from token_store_coverage_test.go
// =============================================================================

// TestSaveTokenCreateDirectory tests that SaveToken creates directories correctly.
func TestSaveTokenCreateDirectory(t *testing.T) {
	t.Run("creates deeply nested directory", func(t *testing.T) {
		tmpDir := t.TempDir()
		tokenPath := filepath.Join(tmpDir, "level1", "level2", "level3", "token")

		token := &TokenData{
			AccessToken:  "test-token",
			RefreshToken: "refresh",
			ExpiresAt:    time.Now().Add(time.Hour),
			TokenType:    "Bearer",
		}

		err := SaveToken(tokenPath, token)
		require.NoError(t, err)

		// Verify directory was created
		dirInfo, err := os.Stat(filepath.Dir(tokenPath))
		require.NoError(t, err)
		assert.True(t, dirInfo.IsDir())

		// Verify token was saved
		loadedToken, err := LoadToken(tokenPath)
		require.NoError(t, err)
		assert.Equal(t, "test-token", loadedToken.AccessToken)
	})

	t.Run("overwrites existing token", func(t *testing.T) {
		tmpDir := t.TempDir()
		tokenPath := filepath.Join(tmpDir, "token")

		// Save first token
		token1 := &TokenData{
			AccessToken: "first-token",
			ExpiresAt:   time.Now().Add(time.Hour),
		}
		err := SaveToken(tokenPath, token1)
		require.NoError(t, err)

		// Save second token
		token2 := &TokenData{
			AccessToken: "second-token",
			ExpiresAt:   time.Now().Add(2 * time.Hour),
		}
		err = SaveToken(tokenPath, token2)
		require.NoError(t, err)

		// Verify second token is loaded
		loadedToken, err := LoadToken(tokenPath)
		require.NoError(t, err)
		assert.Equal(t, "second-token", loadedToken.AccessToken)
	})
}

// TestDeleteTokenEdgeCases tests edge cases for DeleteToken.
func TestDeleteTokenEdgeCases(t *testing.T) {
	t.Run("delete token leaves directory intact", func(t *testing.T) {
		tmpDir := t.TempDir()
		subDir := filepath.Join(tmpDir, "subdir")
		tokenPath := filepath.Join(subDir, "token")

		// Create token first
		token := &TokenData{
			AccessToken: "test",
			ExpiresAt:   time.Now().Add(time.Hour),
		}
		err := SaveToken(tokenPath, token)
		require.NoError(t, err)

		// Delete token
		err = DeleteToken(tokenPath)
		require.NoError(t, err)

		// Directory should still exist
		dirInfo, err := os.Stat(subDir)
		require.NoError(t, err)
		assert.True(t, dirInfo.IsDir())
	})
}

// TestGetDefaultTokenPathContainsExpectedPaths tests the path structure.
func TestGetDefaultTokenPathContainsExpectedPaths(t *testing.T) {
	path, err := GetDefaultTokenPath()
	require.NoError(t, err)

	// Should contain .quicbaas directory
	assert.Contains(t, path, ".quicbaas")

	// Should end with token
	assert.True(t, filepath.Base(path) == "token")

	// Path should be absolute
	assert.True(t, filepath.IsAbs(path))
}

// TestFormatTokenInfoEdgeCases tests edge cases for FormatTokenInfo.
func TestFormatTokenInfoEdgeCases(t *testing.T) {
	t.Run("token with exact 20 characters", func(t *testing.T) {
		token := &TokenData{
			AccessToken: "12345678901234567890",
			TokenType:   "Bearer",
			ExpiresAt:   time.Now().Add(time.Hour),
		}
		output := FormatTokenInfo(token)
		assert.Contains(t, output, "12345678901234567890...")
	})

	t.Run("token with more than 20 characters", func(t *testing.T) {
		token := &TokenData{
			AccessToken: "this-is-a-very-long-access-token-that-should-be-truncated",
			TokenType:   "Bearer",
			ExpiresAt:   time.Now().Add(time.Hour),
		}
		output := FormatTokenInfo(token)
		assert.Contains(t, output, "this-is-a-very-long-...")
	})

	t.Run("token about to expire", func(t *testing.T) {
		token := &TokenData{
			AccessToken: "token-about-to-expire",
			TokenType:   "Bearer",
			ExpiresAt:   time.Now().Add(1 * time.Minute),
		}
		output := FormatTokenInfo(token)
		assert.Contains(t, output, "valid")
	})

	t.Run("token expired just now", func(t *testing.T) {
		token := &TokenData{
			AccessToken: "just-expired-token--",
			TokenType:   "Bearer",
			ExpiresAt:   time.Now().Add(-1 * time.Second),
		}
		output := FormatTokenInfo(token)
		assert.Contains(t, output, "expired")
	})
}

// TestIsTokenValidEdgeCases tests edge cases for token validation.
func TestIsTokenValidEdgeCases(t *testing.T) {
	t.Run("token expires exactly now", func(t *testing.T) {
		token := &TokenData{
			ExpiresAt: time.Now(),
		}
		// This should be false since time.Now() is not before itself
		assert.False(t, IsTokenValid(token))
	})

	t.Run("token expires in far future", func(t *testing.T) {
		token := &TokenData{
			ExpiresAt: time.Now().Add(365 * 24 * time.Hour),
		}
		assert.True(t, IsTokenValid(token))
	})

	t.Run("token expired in far past", func(t *testing.T) {
		token := &TokenData{
			ExpiresAt: time.Now().Add(-365 * 24 * time.Hour),
		}
		assert.False(t, IsTokenValid(token))
	})
}

// TestTokenDataJSONRoundTrip tests JSON marshaling and unmarshaling.
func TestTokenDataJSONRoundTrip(t *testing.T) {
	original := &TokenData{
		AccessToken:  "access-token-123",
		RefreshToken: "refresh-token-456",
		ExpiresAt:    time.Now().Add(time.Hour).Truncate(time.Second),
		TokenType:    "Bearer",
	}

	// Marshal to JSON using standard json.Marshal
	data, err := json.Marshal(original)
	require.NoError(t, err)
	assert.NotEmpty(t, data)

	// Unmarshal back
	var decoded TokenData
	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)

	assert.Equal(t, original.AccessToken, decoded.AccessToken)
	assert.Equal(t, original.RefreshToken, decoded.RefreshToken)
	assert.Equal(t, original.TokenType, decoded.TokenType)
}
