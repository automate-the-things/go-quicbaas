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

package catalog

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"testing"
)

// ExampleNewCatalogManager is the usage doc.go shows.
func ExampleNewCatalogManager() {
	storage, err := NewKVStorage(NewMemoryKV())
	if err != nil {
		log.Fatal(err)
	}
	mgr, err := NewCatalogManager(&ManagerConfig{Storage: storage})
	if err != nil {
		log.Fatal(err)
	}
	defer mgr.Close()

	ctx := context.Background()
	checksum := sha256.Sum256([]byte("report"))
	entry := NewCatalogEntry("tenant-acme:docs/report.pdf", 1024, checksum[:])
	entry.PrimaryStore = *NewStoreLocation("s3-primary", "obj/123")
	entry.TenantID = "tenant-acme"
	if err := mgr.Put(ctx, entry); err != nil {
		log.Fatal(err)
	}

	result, err := mgr.ListByTenant(ctx, "tenant-acme", &ListOptions{Limit: 100})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Keys)
	// Output: [tenant-acme:docs/report.pdf]
}

// TestDocStorageLayoutMatchesTheWrittenKeys compares the key prefixes the
// package documentation lists with the keys the storage writes, both ways.
func TestDocStorageLayoutMatchesTheWrittenKeys(t *testing.T) {
	st, storage, kv := newPendingDeletionStorage(t)
	ctx := context.Background()

	kept := createTestEntry("ns1:docs/kept")
	kept.TenantID = "tenant-acme"
	kept.Tags = map[string]string{"env": "prod"}
	kept.Encryption = &ObjectEncryption{Enabled: true, KeyID: "key-1", Algorithm: "AES-256-GCM"}
	removed := createTestEntry("ns1:docs/removed")
	for _, entry := range []*CatalogEntry{kept, removed} {
		if err := storage.PutEntry(ctx, entry); err != nil {
			t.Fatalf("PutEntry(%s): %v", entry.Key, err)
		}
	}
	if _, err := st.DeleteEntryRecordingBlobs(ctx, removed.Key); err != nil {
		t.Fatalf("DeleteEntryRecordingBlobs: %v", err)
	}

	documented := documentedKeyPrefixes(t)
	written := make(map[string]bool, len(documented))
	err := kv.Scan(ctx, nil, func(key, _ []byte) bool {
		for _, prefix := range documented {
			if strings.HasPrefix(string(key), prefix) {
				written[prefix] = true
				return true
			}
		}
		t.Errorf("key %q has no row in the storage layout of doc.go", key)
		return true
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	for _, prefix := range documented {
		if !written[prefix] {
			t.Errorf("doc.go lists the key prefix %q, which the storage does not write", prefix)
		}
	}
}

// documentedKeyPrefixes returns the literal start of every key pattern in the
// storage layout section of doc.go.
func documentedKeyPrefixes(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatalf("read doc.go: %v", err)
	}
	_, section, found := strings.Cut(string(src), "// # Storage Layout\n")
	if !found {
		t.Fatal("doc.go has no storage layout section")
	}
	section, _, _ = strings.Cut(section, "\n// # ")
	rows := regexp.MustCompile(`(?m)^//\t([a-z:]+)`).FindAllStringSubmatch(section, -1)
	if len(rows) == 0 {
		t.Fatal("the storage layout section of doc.go lists no key")
	}
	prefixes := make([]string, 0, len(rows))
	for _, row := range rows {
		prefixes = append(prefixes, row[1])
	}
	return prefixes
}
