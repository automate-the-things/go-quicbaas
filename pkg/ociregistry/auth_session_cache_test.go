package ociregistry

import (
	"context"
	"testing"
	"time"
)

// Session lookups never grow the manager's cache (Codex round 13 P1,
// successful session lookups retain expired sessions indefinitely).
func TestSessionManager_GetLeavesCacheEmpty(t *testing.T) {
	ctx := context.Background()
	m := NewSessionManager(newMockQuicBaaSClient(), time.Hour)
	now := time.Now()
	for _, id := range []string{"s1", "s2", "s3"} {
		if err := m.Store(ctx, &RegistrySession{SessionID: id, ValidFrom: now.Add(-time.Minute), ValidUntil: now.Add(time.Hour)}); err != nil {
			t.Fatalf("Store(%s) error = %v", id, err)
		}
	}
	for _, id := range []string{"s1", "s1", "s1", "s2", "s3"} {
		if _, err := m.Get(ctx, id); err != nil {
			t.Fatalf("Get(%s) error = %v", id, err)
		}
	}
	n := 0
	m.cache.Range(func(_, _ any) bool { n++; return true })
	if n != 0 {
		t.Fatalf("cache holds %d entries after lookups, want 0", n)
	}
}
