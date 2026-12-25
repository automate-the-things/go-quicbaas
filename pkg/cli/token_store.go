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

// Package cli provides secure token storage for QuicBaaS CLI.
package cli

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
)

// TokenData represents stored authentication token information.
type TokenData struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	TokenType    string    `json:"token_type"`
}

// GetDefaultTokenPath returns the default path of the token store directory.
func GetDefaultTokenPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrapf(err, errors.ErrInternal, "cli.GetDefaultTokenPath", "failed to get user home directory")
	}

	tokenDir := filepath.Join(home, ".quicbaas")
	return filepath.Join(tokenDir, "token"), nil
}

// tokenEntityType is the DAO entity type of the CLI's stored session.
const tokenEntityType = "cli_token"

// tokenRecordID is the entity ID of the one session a token path holds.
const tokenRecordID uint64 = 1

// tokenRecord is the tagged entity a session is stored as.
type tokenRecord struct {
	ID    uint64    `json:"id"`
	Token TokenData `json:"token"`
}

// EntityID implements the DAO entity contract.
func (r *tokenRecord) EntityID() uint64 { return r.ID }

// SetEntityID implements the DAO entity contract.
func (r *tokenRecord) SetEntityID(id uint64) { r.ID = id }

func openTokenStore(path string) (*kvstore.FileDAO[*tokenRecord], error) {
	return kvstore.OpenFileDAO(path, tokenEntityType, func() *tokenRecord { return &tokenRecord{} })
}

// SaveToken stores token in the store directory at path, replacing the
// session there. A regular file at path is replaced by the store. The record
// is renamed into place, so another process reading the session gets the old
// token or the new one, never part of one.
func SaveToken(path string, token *TokenData) error {
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return errors.Wrapf(err, errors.ErrInternal, "cli.SaveToken", "failed to replace token file")
		}
	}
	store, err := openTokenStore(path)
	if err != nil {
		return errors.Wrapf(err, errors.ErrInternal, "cli.SaveToken", "failed to open token store")
	}
	defer func() { _ = store.Close() }()
	if err := store.Save(context.Background(), &tokenRecord{ID: tokenRecordID, Token: *token}); err != nil {
		return errors.Wrapf(err, errors.ErrInternal, "cli.SaveToken", "failed to write token")
	}
	return nil
}

// LoadToken loads the session stored at path. When there is none the error
// satisfies os.IsNotExist, and nothing is created.
func LoadToken(path string) (*TokenData, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, err // Return raw error for not exist check
		}
		return nil, errors.Wrapf(err, errors.ErrInternal, "cli.LoadToken", "failed to read token store")
	}
	if !info.IsDir() {
		return nil, errors.Newf(errors.ErrInvalidInput, "cli.LoadToken", "%s is not a token store; sign in again to replace it", path)
	}
	store, err := openTokenStore(path)
	if err != nil {
		return nil, errors.Wrapf(err, errors.ErrInternal, "cli.LoadToken", "failed to open token store")
	}
	defer func() { _ = store.Close() }()
	rec, err := store.Get(context.Background(), tokenRecordID)
	if err != nil {
		if qrdbsdk.IsDAONotFound(err) {
			return nil, &fs.PathError{Op: "load token", Path: path, Err: fs.ErrNotExist}
		}
		return nil, errors.Wrapf(err, errors.ErrInternal, "cli.LoadToken", "failed to read token")
	}
	return &rec.Token, nil
}

// DeleteToken removes the session stored at path. The store's directories go
// too, but only once they are empty: path is the caller's choice and may hold
// files that are not the CLI's. A regular file at path is removed.
func DeleteToken(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return errors.Wrapf(err, errors.ErrInternal, "cli.DeleteToken", "failed to read token store")
	}
	if info.Mode().IsRegular() {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return errors.Wrapf(err, errors.ErrInternal, "cli.DeleteToken", "failed to delete token file")
		}
		return nil
	}
	store, err := openTokenStore(path)
	if err != nil {
		return errors.Wrapf(err, errors.ErrInternal, "cli.DeleteToken", "failed to open token store")
	}
	defer func() { _ = store.Close() }()
	if err := store.Delete(context.Background(), &tokenRecord{ID: tokenRecordID}); err != nil && !qrdbsdk.IsDAONotFound(err) {
		return errors.Wrapf(err, errors.ErrInternal, "cli.DeleteToken", "failed to delete token")
	}
	// os.Remove refuses a directory that still holds something, which is the
	// point: the session is already gone, so what is left is not ours.
	_ = os.Remove(filepath.Join(path, tokenEntityType))
	_ = os.Remove(path)
	return nil
}

// IsTokenValid checks if a token is still valid (not expired).
func IsTokenValid(token *TokenData) bool {
	return time.Now().Before(token.ExpiresAt)
}

// FormatTokenInfo formats token information for display.
func FormatTokenInfo(token *TokenData) string {
	status := "valid"
	if !IsTokenValid(token) {
		status = "expired"
	}

	return fmt.Sprintf("Token: %s\nType: %s\nExpires: %s\nStatus: %s",
		token.AccessToken[:20]+"...",
		token.TokenType,
		token.ExpiresAt.Format(time.RFC3339),
		status)
}
