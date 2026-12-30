// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package orchestration

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// lastTaskDeletedEvent returns the metadata of the last task_deleted event
// the publisher saw, failing the test if there is none.
func lastTaskDeletedEvent(t *testing.T, pub *mockMessagingPublisher) map[string]string {
	t.Helper()
	pub.mu.Lock()
	defer pub.mu.Unlock()
	for i := len(pub.calls) - 1; i >= 0; i-- {
		var ev struct {
			Type     string            `json:"type"`
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(pub.calls[i].Payload, &ev); err != nil {
			continue
		}
		if ev.Type == "task_deleted" {
			return ev.Metadata
		}
	}
	t.Fatalf("no task_deleted event among %d published messages", len(pub.calls))
	return nil
}

func TestDeleteTask_RecordsPrincipal(t *testing.T) {
	t.Parallel()

	svc, impl := newTaskServiceWithStore(t, NewInMemoryTaskStore())
	pub := &mockMessagingPublisher{}
	impl.SetMessaging(pub)

	ctx := auth.SubjectIntoContext(context.Background(), interfaces.Subject{
		ID: "user-42", Username: "alice", TenantID: "tenant-1", Authenticated: true,
	})
	task, err := svc.CreateTask(ctx, &CreateTaskRequest{TenantID: "tenant-1", Subject: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := svc.DeleteTask(ctx, "tenant-1", task.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}

	md := lastTaskDeletedEvent(t, pub)
	if md["deleted_by"] != "user-42" {
		t.Errorf("deleted_by = %q, want %q", md["deleted_by"], "user-42")
	}
	if md["task_id"] != task.ID {
		t.Errorf("task_id = %q, want %q", md["task_id"], task.ID)
	}
}

func TestDeleteTask_NoPrincipalRecordsEmpty(t *testing.T) {
	t.Parallel()

	svc, impl := newTaskServiceWithStore(t, NewInMemoryTaskStore())
	pub := &mockMessagingPublisher{}
	impl.SetMessaging(pub)

	ctx := context.Background()
	task, err := svc.CreateTask(ctx, &CreateTaskRequest{TenantID: "tenant-1", Subject: "work"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := svc.DeleteTask(ctx, "tenant-1", task.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}

	md := lastTaskDeletedEvent(t, pub)
	deletedBy, ok := md["deleted_by"]
	if !ok {
		t.Fatalf("deleted_by key missing from task_deleted metadata: %v", md)
	}
	if deletedBy != "" {
		t.Errorf("deleted_by = %q, want empty", deletedBy)
	}
	if md["task_id"] != task.ID {
		t.Errorf("task_id = %q, want %q", md["task_id"], task.ID)
	}
}
