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
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// ociTestManifest is a minimal OCI image manifest the /v2/ backend accepts.
func ociTestManifest() []byte {
	return []byte(`{
		"schemaVersion": 2,
		"mediaType": "application/vnd.oci.image.manifest.v1+json",
		"config": {
			"mediaType": "application/vnd.oci.image.config.v1+json",
			"digest": "sha256:` + repeat64("c") + `",
			"size": 4
		},
		"layers": []
	}`)
}

func TestReferenceHelpers964(t *testing.T) {
	splits := []struct {
		ref, repo, tag string
		oci            bool
	}{
		{"apps/web:v1", "apps/web", "v1", false},
		{"apps/web", "apps/web", "", false},
		{"alpine:sha256:" + repeat64("a"), "alpine:sha256", repeat64("a"), false},
		{"host:5000/apps/web", "host:5000/apps/web", "", true},
	}
	for _, s := range splits {
		repo, tag := splitOCIRef(s.ref)
		if repo != s.repo || tag != s.tag {
			t.Errorf("splitOCIRef(%q) = (%q, %q), want (%q, %q)", s.ref, repo, tag, s.repo, s.tag)
		}
	}

	if got := refJoin("alpine", ""); got != "alpine" {
		t.Errorf("refJoin without reference = %q, want alpine", got)
	}
	if got := refJoin("alpine", "3.20"); got != "alpine:3.20" {
		t.Errorf("refJoin = %q, want alpine:3.20", got)
	}
}

func TestOCIDistBackend964_RefusesWithoutStorage(t *testing.T) {
	reg, err := NewRegistry(validTestConfig(), testLogger())
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	ctx := context.Background()
	digest := "sha256:" + repeat64("b")

	calls := map[string]func() error{
		"PutBlob":    func() error { return reg.PutBlob(ctx, "alpine", digest, []byte("x")) },
		"GetBlob":    func() error { _, err := reg.GetBlob(ctx, "alpine", digest); return err },
		"BlobExists": func() error { _, err := reg.BlobExists(ctx, "alpine", digest); return err },
		"PutManifest": func() error {
			_, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "3.20", "", ociTestManifest())
			return err
		},
		"GetManifest":      func() error { _, _, err := reg.GetManifest(ctx, "alpine", "3.20"); return err },
		"DeleteManifest":   func() error { return reg.DeleteManifest(ctx, "alpine", "3.20") },
		"ListRepositories": func() error { _, err := reg.ListRepositories(ctx, 10); return err },
		"ListTags":         func() error { _, err := reg.ListTags(ctx, "alpine"); return err },
	}
	for op, call := range calls {
		t.Run(op, func(t *testing.T) {
			var notConfigured StorageNotConfiguredError
			if err := call(); !errors.As(err, &notConfigured) {
				t.Fatalf("error = %v, want StorageNotConfiguredError", err)
			}
			if notConfigured.Op != op {
				t.Errorf("Op = %q, want %q", notConfigured.Op, op)
			}
		})
	}
}

func TestOCIDistBackend964_RefusesWhenClosed(t *testing.T) {
	reg := newTestRegistry(t)
	if err := reg.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	ctx := context.Background()
	digest := "sha256:" + repeat64("b")

	calls := map[string]func() error{
		"PutBlob":    func() error { return reg.PutBlob(ctx, "alpine", digest, []byte("x")) },
		"GetBlob":    func() error { _, err := reg.GetBlob(ctx, "alpine", digest); return err },
		"BlobExists": func() error { _, err := reg.BlobExists(ctx, "alpine", digest); return err },
		"PutManifest": func() error {
			_, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "3.20", "", ociTestManifest())
			return err
		},
		"GetManifest":    func() error { _, _, err := reg.GetManifest(ctx, "alpine", "3.20"); return err },
		"DeleteManifest": func() error { return reg.DeleteManifest(ctx, "alpine", "3.20") },
	}
	for op, call := range calls {
		t.Run(op, func(t *testing.T) {
			if err := call(); !errors.As(err, &RegistryClosedError{}) {
				t.Fatalf("error = %v, want RegistryClosedError", err)
			}
		})
	}
}

func TestOCIDistBackend964_DeleteManifestRemovesTheTag(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	if _, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "3.20", "application/vnd.oci.image.manifest.v1+json", ociTestManifest()); err != nil {
		t.Fatalf("PutManifest: %v", err)
	}
	if err := reg.DeleteManifest(ctx, "alpine", "3.20"); err != nil {
		t.Fatalf("DeleteManifest: %v", err)
	}
	if _, _, err := reg.GetManifest(ctx, "alpine", "3.20"); !errors.As(err, &ManifestNotFoundError{}) {
		t.Fatalf("GetManifest after delete error = %v, want ManifestNotFoundError", err)
	}
}

func TestOCIDistBackend964_PutManifestRefusesABadBody(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()

	_, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "3.20", "", nil)
	var ime InvalidManifestError
	if !errors.As(err, &ime) {
		t.Fatalf("empty body error = %v, want InvalidManifestError", err)
	}

	_, err = withLinkedBlobs(reg).PutManifest(ctx, "alpine", "3.20", "", []byte("{not json"))
	var bad InvalidManifestError
	if !errors.As(err, &bad) {
		t.Fatalf("bad JSON error = %v, want InvalidManifestError", err)
	}
	if !strings.HasPrefix(bad.Reason, "decode manifest: ") {
		t.Errorf("InvalidManifestError reason = %q", bad.Reason)
	}
}

func TestDecodeOCIManifest964_FillsTheMediaTypeFromTheRequest(t *testing.T) {
	const want = "application/vnd.docker.distribution.manifest.v2+json"
	m, err := decodeOCIManifest([]byte(`{"schemaVersion":2,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:`+repeat64("c")+`","size":4},"layers":[]}`), want)
	if err != nil {
		t.Fatalf("decodeOCIManifest: %v", err)
	}
	if m.MediaType != want {
		t.Errorf("MediaType = %q, want %q", m.MediaType, want)
	}
}

func TestErrorMessages964(t *testing.T) {
	cause := errors.New("boom")
	tests := []struct {
		err  error
		want []string
	}{
		{ImageAlreadyExistsError{Reference: "apps/web:v1"}, []string{"already exists", "apps/web:v1"}},
		{ManifestSigningFailedError{KeyID: "k1", Err: cause}, []string{"k1", "boom"}},
		{SigningClientRequiredError{}, []string{"KMS and crypto clients"}},
		{InvalidSigningRequestError{Reason: "empty key ID"}, []string{"invalid signing request", "empty key ID"}},
		{SigningKeyUnavailableError{KeyID: "k2"}, []string{"k2", "not found"}},
		{SigningKeyUnavailableError{KeyID: "k3", Err: cause}, []string{"k3", "not available", "boom"}},
		{SigningKeyUnsupportedError{KeyID: "k4", Reason: "RSA"}, []string{"k4", "RSA"}},
	}
	for _, tt := range tests {
		msg := tt.err.Error()
		for _, part := range tt.want {
			if !strings.Contains(msg, part) {
				t.Errorf("%T message %q does not contain %q", tt.err, msg, part)
			}
		}
	}
	if !errors.Is(ManifestSigningFailedError{KeyID: "k1", Err: cause}, cause) {
		t.Error("ManifestSigningFailedError does not unwrap to its cause")
	}
	if !errors.Is(SigningKeyUnavailableError{KeyID: "k3", Err: cause}, cause) {
		t.Error("SigningKeyUnavailableError does not unwrap to its cause")
	}
}

// storedSession marshals session into client the way SessionManager.Store
// would, bypassing the cache so Get must read storage.
func storedSession(t *testing.T, client *mockQuicBaaSClient, session *RegistrySession) {
	t.Helper()
	data, err := json.Marshal(session)
	if err != nil {
		t.Fatalf("marshal session: %v", err)
	}
	client.data[sessionEntityType+":"+session.SessionID] = data
}

func TestSessionManager964_GetReadsStorage(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	t.Run("valid stored session is returned and cached", func(t *testing.T) {
		client := newMockQuicBaaSClient()
		m := NewSessionManager(client, time.Hour)
		storedSession(t, client, &RegistrySession{SessionID: "s1", ClientID: "c1", ValidFrom: now.Add(-time.Minute), ValidUntil: now.Add(time.Hour)})
		got, err := m.Get(ctx, "s1")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.ClientID != "c1" {
			t.Errorf("ClientID = %q, want c1", got.ClientID)
		}
		if _, ok := m.cache.Load("s1"); ok {
			t.Error("a session lookup wrote the unread cache")
		}
	})
	t.Run("expired stored session is deleted", func(t *testing.T) {
		client := newMockQuicBaaSClient()
		m := NewSessionManager(client, time.Hour)
		storedSession(t, client, &RegistrySession{SessionID: "s2", ValidFrom: now.Add(-2 * time.Hour), ValidUntil: now.Add(-time.Hour)})
		if _, err := m.Get(ctx, "s2"); !errors.As(err, &SessionExpiredError{}) {
			t.Fatalf("Get error = %v, want SessionExpiredError", err)
		}
		if _, ok := client.data[sessionEntityType+":s2"]; ok {
			t.Error("expired session was left in storage")
		}
	})
	t.Run("expired cached session falls through to storage", func(t *testing.T) {
		client := newMockQuicBaaSClient()
		m := NewSessionManager(client, time.Hour)
		m.cache.Store("s3", &RegistrySession{SessionID: "s3", ValidFrom: now.Add(-2 * time.Hour), ValidUntil: now.Add(-time.Hour)})
		if _, err := m.Get(ctx, "s3"); !errors.As(err, &SessionNotFoundError{}) {
			t.Fatalf("Get error = %v, want SessionNotFoundError", err)
		}
		if _, ok := m.cache.Load("s3"); ok {
			t.Error("expired session was left in the cache")
		}
	})
	t.Run("corrupt stored session is a storage error", func(t *testing.T) {
		client := newMockQuicBaaSClient()
		m := NewSessionManager(client, time.Hour)
		client.data[sessionEntityType+":s4"] = []byte("{not json")
		var storageErr ErrStorageError
		if _, err := m.Get(ctx, "s4"); !errors.As(err, &storageErr) || storageErr.Operation != "unmarshal_session" {
			t.Fatalf("Get error = %v, want ErrStorageError unmarshal_session", err)
		}
	})
	t.Run("storage failure is a storage error", func(t *testing.T) {
		client := newMockQuicBaaSClient()
		client.getErr = errors.New("unreachable")
		m := NewSessionManager(client, time.Hour)
		var storageErr ErrStorageError
		if _, err := m.Get(ctx, "s5"); !errors.As(err, &storageErr) || storageErr.Operation != "get_session" {
			t.Fatalf("Get error = %v, want ErrStorageError get_session", err)
		}
	})
}

func TestSessionManager964_InputValidation(t *testing.T) {
	m := NewSessionManager(newMockQuicBaaSClient(), time.Hour)
	var nilCtx context.Context
	ctx := context.Background()
	tests := []struct {
		name string
		call func() error
		want error
	}{
		{"Get nil context", func() error { _, err := m.Get(nilCtx, "s"); return err }, NilContextError{Operation: "SessionManager.Get"}},
		{"Get empty ID", func() error { _, err := m.Get(ctx, ""); return err }, InvalidSessionError{Reason: "session ID is empty"}},
		{"Delete nil context", func() error { return m.Delete(nilCtx, "s") }, NilContextError{Operation: "SessionManager.Delete"}},
		{"Delete empty ID", func() error { return m.Delete(ctx, "") }, InvalidSessionError{Reason: "session ID is empty"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestSessionManager964_InvalidateRemovesTheSession(t *testing.T) {
	ctx := context.Background()
	client := newMockQuicBaaSClient()
	m := NewSessionManager(client, time.Hour)
	session := &RegistrySession{SessionID: "s1", ClientID: "c1", ValidFrom: time.Now().Add(-time.Minute), ValidUntil: time.Now().Add(time.Hour)}
	if err := m.Store(ctx, session); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if err := m.Invalidate(ctx, "s1"); err != nil {
		t.Fatalf("Invalidate: %v", err)
	}
	if _, err := m.Get(ctx, "s1"); !errors.As(err, &SessionNotFoundError{}) {
		t.Fatalf("Get after Invalidate error = %v, want SessionNotFoundError", err)
	}

	client.delErr = errors.New("unreachable")
	var storageErr ErrStorageError
	if err := m.Invalidate(ctx, "s1"); !errors.As(err, &storageErr) || storageErr.Operation != "delete_session" {
		t.Fatalf("Invalidate error = %v, want ErrStorageError delete_session", err)
	}
}
