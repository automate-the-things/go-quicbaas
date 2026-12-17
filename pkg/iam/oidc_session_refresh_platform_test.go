package iam

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// The platform refresh route redeems only platform login sessions: a refresh
// credential minted for an OAuth client is refused there and is not consumed.
func TestRefreshSession_PlatformSessionOnlyRefusesClientToken(t *testing.T) {
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
	ctx := context.Background()

	opts := loginSession()
	opts.ClientID = "oauth-client-1"
	value, _, err := provider.IssueSessionRefresh(ctx, opts)
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}

	_, err = provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value, PlatformSessionOnly: true})
	var rejected *SessionRefreshRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("error = %v, want SessionRefreshRejectedError", err)
	}

	// The refusal consumed nothing: the client's own grant still redeems it.
	if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value}); err != nil {
		t.Fatalf("the refused credential was consumed: %v", err)
	}
}

// Concurrent redemptions of one refresh credential rotate it exactly once.
func TestRefreshSession_ConcurrentRotationIsAtomic(t *testing.T) {
	provider, _ := newSessionRefreshProvider(t, 15*time.Minute, time.Hour)
	ctx := context.Background()

	value, _, err := provider.IssueSessionRefresh(ctx, loginSession())
	if err != nil {
		t.Fatalf("IssueSessionRefresh: %v", err)
	}

	const callers = 16
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		successes int
	)
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := provider.RefreshSession(ctx, SessionRefreshRequest{RefreshToken: value}); err == nil {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	if successes != 1 {
		t.Fatalf("%d concurrent redemptions succeeded, want exactly 1", successes)
	}
}
