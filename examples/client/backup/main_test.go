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

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/backup"
)

const testBackupID = "backup-12"

var errRefused = errors.New("refused by the server")

// fakeClient gives the functions under test a fake backup and key-value client.
type fakeClient struct {
	quicbaas.Client
	backup fakeBackup
	kv     fakeKV
}

func (f *fakeClient) Backup() quicbaas.BackupClient { return &f.backup }
func (f *fakeClient) KV() quicbaas.KVClient         { return &f.kv }

type fakeBackup struct {
	quicbaas.BackupClient
	verify   *backup.VerifyResponse
	restore  *quicbaas.RestoreResponse
	err      error
	backupID string
}

func (f *fakeBackup) Verify(_ context.Context, req *backup.VerifyRequest) (*backup.VerifyResponse, error) {
	f.backupID = req.BackupID
	return f.verify, f.err
}

func (f *fakeBackup) Restore(_ context.Context, req *quicbaas.RestoreRequest) (*quicbaas.RestoreResponse, error) {
	f.backupID = req.BackupID
	return f.restore, f.err
}

// fakeKV records every delete and fails the ones named in failing.
type fakeKV struct {
	quicbaas.KVClient
	failing map[string]error
	deleted []string
}

func (f *fakeKV) Delete(_ context.Context, req *quicbaas.DeleteRequest) (*quicbaas.DeleteResponse, error) {
	key := fmt.Sprintf("%s/%d", req.EntityType, req.ID)
	f.deleted = append(f.deleted, key)
	if err := f.failing[key]; err != nil {
		return nil, err
	}
	return &quicbaas.DeleteResponse{}, nil
}

func TestVerifyBackup_PrintsTheAnswer(t *testing.T) {
	for _, match := range []bool{true, false} {
		client := &fakeClient{backup: fakeBackup{verify: &backup.VerifyResponse{Valid: true, ChecksumMatch: match}}}
		var out bytes.Buffer
		if err := verifyBackup(context.Background(), client, testBackupID, &out); err != nil {
			t.Fatalf("verifyBackup: %v", err)
		}
		if client.backup.backupID != testBackupID {
			t.Errorf("verified backup %q, want %q", client.backup.backupID, testBackupID)
		}
		for _, want := range []string{"Valid: true", fmt.Sprintf("Checksum match: %v", match)} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("output %q lacks %q", out.String(), want)
			}
		}
	}
}

func TestVerifyBackup_FailedCall(t *testing.T) {
	var out bytes.Buffer
	err := verifyBackup(context.Background(), &fakeClient{backup: fakeBackup{err: errRefused}}, testBackupID, &out)
	if !errors.Is(err, errRefused) {
		t.Fatalf("verifyBackup = %v, want the error of the call", err)
	}
	if out.Len() != 0 {
		t.Errorf("output %q, want none", out.String())
	}
}

func TestVerifyBackup_InvalidBackup(t *testing.T) {
	client := &fakeClient{backup: fakeBackup{verify: &backup.VerifyResponse{Issues: []string{"chunk 3 missing", "bad manifest"}}}}
	var out bytes.Buffer
	err := verifyBackup(context.Background(), client, testBackupID, &out)
	if err == nil {
		t.Fatal("expected an error for an invalid backup")
	}
	for _, want := range []string{testBackupID, "chunk 3 missing", "bad manifest"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	for _, want := range []string{"Valid: false", "Checksum match: false"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q lacks %q", out.String(), want)
		}
	}
}

func TestSimulateRestoreScenario_Restored(t *testing.T) {
	client := &fakeClient{backup: fakeBackup{restore: &quicbaas.RestoreResponse{Restored: true, JobID: "job-34", Status: "completed"}}}
	var out bytes.Buffer
	if err := simulateRestoreScenario(context.Background(), client, testBackupID, &out); err != nil {
		t.Fatalf("simulateRestoreScenario: %v", err)
	}
	if client.backup.backupID != testBackupID {
		t.Errorf("restored backup %q, want %q", client.backup.backupID, testBackupID)
	}
	if !strings.Contains(out.String(), "Restore completed") {
		t.Error("output does not say that the restore completed")
	}
	if strings.Contains(out.String(), "0s") {
		t.Error("output holds a duration, which the server does not report")
	}
}

func TestSimulateRestoreScenario_FailedCall(t *testing.T) {
	var out bytes.Buffer
	err := simulateRestoreScenario(context.Background(), &fakeClient{backup: fakeBackup{err: errRefused}}, testBackupID, &out)
	if !errors.Is(err, errRefused) {
		t.Fatalf("simulateRestoreScenario = %v, want the error of the call", err)
	}
	if strings.Contains(out.String(), "Restore completed") {
		t.Error("output says that a failed restore completed")
	}
}

func TestSimulateRestoreScenario_Unfinished(t *testing.T) {
	client := &fakeClient{backup: fakeBackup{restore: &quicbaas.RestoreResponse{JobID: "job-34", Status: "running"}}}
	var out bytes.Buffer
	if err := simulateRestoreScenario(context.Background(), client, testBackupID, &out); err != nil {
		t.Fatalf("simulateRestoreScenario: %v", err)
	}
	for _, want := range []string{"job-34", "running", "not finished"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if strings.Contains(out.String(), "Restore completed") {
		t.Error("output says that an unfinished restore completed")
	}
}

func TestCleanupSampleData(t *testing.T) {
	const entries = 11 + 4 + 7

	t.Run("every entry deleted", func(t *testing.T) {
		client := &fakeClient{}
		var out bytes.Buffer
		if err := cleanupSampleData(context.Background(), client, &out); err != nil {
			t.Fatalf("cleanupSampleData: %v", err)
		}
		if len(client.kv.deleted) != entries {
			t.Errorf("deleted %d entries, want %d", len(client.kv.deleted), entries)
		}
		if !strings.Contains(out.String(), "Deleted 22 entries") {
			t.Errorf("output %q lacks the number of deleted entries", out.String())
		}
	})

	t.Run("failed deletes", func(t *testing.T) {
		errOther := errors.New("connection lost")
		client := &fakeClient{kv: fakeKV{failing: map[string]error{"config/2": errRefused, "metric/7": errOther}}}
		var out bytes.Buffer
		err := cleanupSampleData(context.Background(), client, &out)
		if !errors.Is(err, errRefused) || !errors.Is(err, errOther) {
			t.Fatalf("cleanupSampleData = %v, want both errors", err)
		}
		for _, want := range []string{"config/2", "metric/7"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
		if len(client.kv.deleted) != entries {
			t.Errorf("tried %d entries, want %d", len(client.kv.deleted), entries)
		}
		if !strings.Contains(out.String(), "Deleted 20 entries") {
			t.Errorf("output %q lacks the number of deleted entries", out.String())
		}
	})
}
