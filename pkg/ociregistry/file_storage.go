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

package ociregistry

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// entityTypeRE is the shape of an entity type, which names a directory
// directly under the storage root.
var entityTypeRE = regexp.MustCompile("^[a-z0-9_-]+$")

// FileStorageClient is a single-node disk-backed QuicBaaSStorageClient
// suitable for Phase 5's first ship. Each entity type maps to a
// subdirectory; each (entityType, key) pair maps to one file whose
// content is the raw value bytes. Operations are protected by a
// process-local mutex.
//
// This is intentionally NOT a cluster-replicated store. When the
// cluster needs replicated image storage, build a QuicBaaSStorage-
// backed implementation against pkg/storage/quicbaas/Storage (which
// has different shape — string keys vs uint64 IDs — and so requires
// its own translation layer). The Registry's persistence contract is
// satisfied either way, so we can swap underneath without touching
// callers.
//
// Keys may contain URL-unsafe characters (e.g. tag references with
// slashes and colons); we percent-encode them to keep the on-disk
// names portable across Linux and macOS.

type FileStorageClient struct {
	root string
	mu   sync.Mutex
}

// NewFileStorageClient ensures root exists and returns a ready
// client. Returns an error if root cannot be created.
func NewFileStorageClient(root string) (*FileStorageClient, error) {
	if root == "" {
		return nil, &MessageError{Msg: "registry: file storage root cannot be empty"}
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, &WrappedError{Msg: fmt.Sprintf("registry: mkdir %s", root), Err: err}
	}
	return &FileStorageClient{root: root}, nil
}

// Put writes a value to <root>/<entityType>/<encodedKey>.
func (f *FileStorageClient) Put(_ context.Context, entityType, key string, value []byte, _ time.Duration) error {
	dir, full, err := f.path(entityType, key)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	// The temp file's name starts with "." and an encoded key never does,
	// so it cannot collide with any key's live file.
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(value); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, full); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// Get reads <root>/<entityType>/<encodedKey>. Missing files return
// (nil, false, nil); errors other than ErrNotExist propagate.
func (f *FileStorageClient) Get(_ context.Context, entityType, key string) ([]byte, bool, error) {
	_, full, err := f.path(entityType, key)
	if err != nil {
		return nil, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := os.ReadFile(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}

// Delete removes <root>/<entityType>/<encodedKey>. A missing file is
// not an error so callers can issue best-effort deletes.
func (f *FileStorageClient) Delete(_ context.Context, entityType, key string) error {
	_, full, err := f.path(entityType, key)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// List enumerates keys under <entityType> matching the supplied
// prefix. Results are sorted lexicographically. cursor is a key from
// a previous response; pagination starts strictly after it.
func (f *FileStorageClient) List(_ context.Context, entityType, prefix string, limit int, cursor string) ([]string, string, bool, error) {
	dir, err := f.dirFor(entityType)
	if err != nil {
		return nil, "", false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", false, nil
		}
		return nil, "", false, err
	}
	all := make([]string, 0, len(entries))
	for _, e := range entries {
		// Directories and in-flight temp files (".tmp-*") are not keys; an
		// encoded key never starts with ".".
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		k, err := decodeKey(e.Name())
		if err != nil {
			continue
		}
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		if cursor != "" && k <= cursor {
			continue
		}
		all = append(all, k)
	}
	sort.Strings(all)
	if limit > 0 && len(all) > limit {
		return all[:limit], all[limit-1], true, nil
	}
	return all, "", false, nil
}

func (f *FileStorageClient) path(entityType, key string) (dir, full string, err error) {
	if key == "" {
		return "", "", &MessageError{Msg: "registry: file storage: key is required"}
	}
	dir, err = f.dirFor(entityType)
	if err != nil {
		return "", "", err
	}
	full = filepath.Join(dir, encodeKey(key))
	if !strings.HasPrefix(full, dir+string(os.PathSeparator)) {
		return "", "", &MessageError{Msg: "registry: file storage: key escapes its entity directory"}
	}
	return dir, full, nil
}

// dirFor returns the directory holding entityType's keys. entityType must
// match entityTypeRE, and the directory must sit directly inside the root.
func (f *FileStorageClient) dirFor(entityType string) (string, error) {
	if !entityTypeRE.MatchString(entityType) {
		return "", &MessageError{Msg: fmt.Sprintf("registry: file storage: invalid entity type %q", entityType)}
	}
	root := filepath.Clean(f.root)
	dir := filepath.Join(root, entityType)
	if !strings.HasPrefix(dir, root+string(os.PathSeparator)) {
		return "", &MessageError{Msg: "registry: file storage: entity type escapes the root"}
	}
	return dir, nil
}

// encodeKey makes a key safe for use as a filename by percent-encoding
// every byte outside [A-Za-z0-9_-], so "." and "~" are encoded too: an
// encoded key never starts with ".", never contains "..", and never
// contains a path separator. Round-trips
// through decodeKey for List() to surface the original keys.
func encodeKey(k string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(k))
	for i := 0; i < len(k); i++ {
		c := k[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0f])
	}
	return b.String()
}

func decodeKey(name string) (string, error) {
	return url.PathUnescape(name)
}
