package iam

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// An expired token record left under the pre-upgrade global key is deleted by
// expiry cleanup, so later runs do not scan it again; a live one is kept.
func TestDeleteExpiredTokens_RemovesExpiredLegacyGlobalRecords(t *testing.T) {
	ctx := context.Background()
	kv := newNilOnMissingKVStore()
	storage := NewBackendStorage(kv)

	put := func(key string, tok Token) {
		t.Helper()
		data, err := json.Marshal(tok)
		if err != nil {
			t.Fatal(err)
		}
		if err := kv.Put(ctx, key, data); err != nil {
			t.Fatalf("Put %s: %v", key, err)
		}
	}
	expiredKey := KeyPrefixIAM + "token:" + "old-jti"
	liveKey := KeyPrefixIAM + "token:" + "live-jti"
	put(expiredKey, Token{JTI: "old-jti", TenantID: "acme", Expires: time.Now().Add(-time.Hour)})
	put(liveKey, Token{JTI: "live-jti", TenantID: "acme", Expires: time.Now().Add(time.Hour)})

	if err := storage.DeleteExpiredTokens(ctx); err != nil {
		t.Fatalf("DeleteExpiredTokens: %v", err)
	}

	left := map[string]bool{}
	if err := kv.Scan(ctx, KeyPrefixIAM+"token:", func(key string, _ []byte) error {
		left[key] = true
		return nil
	}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if left[expiredKey] {
		t.Fatalf("expired legacy record %s survived cleanup", expiredKey)
	}
	if !left[liveKey] {
		t.Fatalf("live legacy record %s was deleted", liveKey)
	}
}
