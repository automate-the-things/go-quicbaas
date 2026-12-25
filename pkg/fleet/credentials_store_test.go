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

package fleet

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// recordFile returns the path of the one record file under a store directory.
func recordFile(t *testing.T, dir string) string {
	t.Helper()
	var files []string
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return err
	}); err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	if len(files) != 1 {
		t.Fatalf("store %s holds files %v, want one record", dir, files)
	}
	return files[0]
}

func statRecord(t *testing.T, dir string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(recordFile(t, dir))
	if err != nil {
		t.Fatalf("stat record: %v", err)
	}
	return info
}

func testCredentials(clientID string) *persistedCredentials {
	return &persistedCredentials{ClientID: clientID, ClientSecret: "s", AgentID: "a", ServiceAccountID: "sa", Scopes: []string{"agent:runtime:spawn"}}
}

// TestWriteCredentials_ReplacesTheOneRecord: a second enrollment replaces the
// first instead of leaving its secret beside it.
func TestWriteCredentials_ReplacesTheOneRecord(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), CredentialsDirName)
	for _, id := range []string{"first", "second"} {
		if err := writeCredentials(ctx, dir, testCredentials(id)); err != nil {
			t.Fatalf("write %s: %v", id, err)
		}
	}
	recordFile(t, dir)
	got, ok, err := readCredentials(ctx, dir)
	if err != nil || !ok || got.ClientID != "second" {
		t.Fatalf("read = %+v, %v, %v; want the second credentials", got, ok, err)
	}
}

// TestWriteCredentials_FinishesAfterCancel: the control plane hands out the
// secret once, so a cancelled caller still leaves it stored.
func TestWriteCredentials_FinishesAfterCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := filepath.Join(t.TempDir(), CredentialsDirName)
	if err := writeCredentials(ctx, dir, testCredentials("c")); err != nil {
		t.Fatalf("write on a cancelled context: %v", err)
	}
	if _, ok, err := readCredentials(context.Background(), dir); err != nil || !ok {
		t.Fatalf("read back: ok=%v err=%v", ok, err)
	}
}

// TestReadCredentials_IncompleteRecordIsError: a record without the fields the
// daemon needs is refused, not used.
func TestReadCredentials_IncompleteRecordIsError(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), CredentialsDirName)
	if err := writeCredentials(context.Background(), dir, &persistedCredentials{ClientID: "c"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, ok, err := readCredentials(context.Background(), dir)
	var readErr *EnrollmentCredentialsReadError
	if ok || !errors.As(err, &readErr) {
		t.Fatalf("read = ok %v, %v; want *EnrollmentCredentialsReadError", ok, err)
	}
}
