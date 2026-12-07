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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// TestOCIDistBackend_BlobPutGet verifies the blob primitives the
// /v2/ router needs.
func TestOCIDistBackend_BlobPutGet(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()

	content := []byte("layer bytes")
	sum := sha256.Sum256(content)
	digest := "sha256:" + hex.EncodeToString(sum[:])

	if err := reg.PutBlob(ctx, "alpine", digest, content); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	exists, err := reg.BlobExists(ctx, "alpine", digest)
	if err != nil {
		t.Fatalf("BlobExists: %v", err)
	}
	if !exists {
		t.Fatal("expected blob to exist after PutBlob")
	}
	got, err := reg.GetBlob(ctx, "alpine", digest)
	if err != nil {
		t.Fatalf("GetBlob: %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("GetBlob = %q, want %q", got, content)
	}
}

// TestRegistry_BlobAndManifestScopedToRepo checks that a blob, and the
// bytes of a manifest, are readable only in a repository they were pushed
// to: the digest alone does not reach them from another repository.
func TestRegistry_BlobAndManifestScopedToRepo(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()

	content := []byte("private layer")
	d := sha256Digest(content)
	if err := reg.PutBlob(ctx, "a/x", d, content); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if _, err := reg.GetBlob(ctx, "b/y", d); err == nil {
		t.Fatal("GetBlob from another repository succeeded")
	}
	if exists, err := reg.BlobExists(ctx, "b/y", d); err != nil || exists {
		t.Fatalf("BlobExists from another repository = %v, %v; want false, nil", exists, err)
	}
	if got, err := reg.GetBlob(ctx, "a/x", d); err != nil || string(got) != string(content) {
		t.Fatalf("GetBlob in its own repository = %q, %v", got, err)
	}

	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[]}`)
	md, err := withLinkedBlobs(reg).PutManifest(ctx, "a/x", "v1", "application/vnd.oci.image.manifest.v1+json", manifest)
	if err != nil {
		t.Fatalf("PutManifest: %v", err)
	}
	if _, err := reg.GetBlob(ctx, "b/y", md); err == nil {
		t.Fatal("GetBlob of a manifest digest from another repository succeeded")
	}
	got, err := reg.GetBlob(ctx, "a/x", md)
	if err != nil {
		t.Fatalf("GetBlob of a manifest digest in its own repository: %v", err)
	}
	if string(got) != string(manifest) {
		t.Errorf("GetBlob = %q, want %q", got, manifest)
	}
}

// A manifest in one repository cannot reach another repository's blobs:
// a /v2 PUT naming them is refused, and Pull of a manifest record that
// names them does not return their content.
func TestRegistry_ManifestCannotReachAnotherRepositorysBlobs(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const mt = "application/vnd.oci.image.manifest.v1+json"

	cfg, layer := []byte("cfg!"), []byte("repo A's private layer")
	cfgDigest, layerDigest := sha256Digest(cfg), sha256Digest(layer)
	for _, b := range []struct {
		d string
		c []byte
	}{{cfgDigest, cfg}, {layerDigest, layer}} {
		if err := reg.PutBlob(ctx, "a/x", b.d, b.c); err != nil {
			t.Fatalf("PutBlob: %v", err)
		}
	}
	body := []byte(`{"schemaVersion":2,"mediaType":"` + mt + `",` +
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + cfgDigest + `","size":4},` +
		`"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":"` + layerDigest + `","size":` + fmt.Sprint(len(layer)) + `}]}`)

	if _, err := reg.PutManifest(ctx, "a/x", "v1", mt, body); err != nil {
		t.Fatalf("PutManifest in the blobs' own repository: %v", err)
	}
	if _, err := reg.Pull(ctx, "a/x:v1", PullOptions{}); err != nil {
		t.Fatalf("Pull in the blobs' own repository: %v", err)
	}

	_, err := reg.PutManifest(ctx, "b/y", "v1", mt, body)
	if !errors.As(err, &InvalidManifestError{}) {
		t.Fatalf("PutManifest in another repository = %v, want InvalidManifestError", err)
	}
	if _, _, err := reg.GetManifest(ctx, "b/y", "v1"); err == nil {
		t.Fatal("the refused PUT stored a manifest")
	}

	// A record written past the PUT check (an earlier build, a copy)
	// still does not serve repository A's blobs.
	m, err := reg.storage.GetManifest(ctx, "a/x:v1")
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	m.Reference = "b/y:v1"
	if err := reg.storage.StoreManifest(ctx, m.Reference, m); err != nil {
		t.Fatalf("StoreManifest: %v", err)
	}
	img, err := reg.Pull(ctx, "b/y:v1", PullOptions{})
	if !errors.As(err, &BlobNotFoundError{}) {
		t.Fatalf("Pull in another repository = %v (image %v), want BlobNotFoundError", err, img != nil)
	}
}

// TestOCIDistBackend_ManifestRoundTrip verifies the manifest
// primitives + the dual-reference (tag + digest) storage so GET by
// digest works.
func TestOCIDistBackend_ManifestRoundTrip(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()

	manifest := []byte(`{
		"schemaVersion": 2,
		"mediaType": "application/vnd.oci.image.manifest.v1+json",
		"config": {
			"mediaType": "application/vnd.oci.image.config.v1+json",
			"digest": "sha256:` + repeat64("c") + `",
			"size": 4
		},
		"layers": []
	}`)
	digest, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "3.20", "application/vnd.oci.image.manifest.v1+json", manifest)
	if err != nil {
		t.Fatalf("PutManifest: %v", err)
	}
	if digest == "" {
		t.Fatal("PutManifest returned empty digest")
	}

	// Tag lookup.
	mediaType, body, err := reg.GetManifest(ctx, "alpine", "3.20")
	if err != nil {
		t.Fatalf("GetManifest by tag: %v", err)
	}
	if mediaType == "" {
		t.Errorf("media type missing")
	}
	if len(body) == 0 {
		t.Errorf("manifest body empty")
	}

	// Digest lookup.
	_, _, err = reg.GetManifest(ctx, "alpine", digest)
	if err != nil {
		t.Fatalf("GetManifest by digest: %v", err)
	}
}

// TestOCIDistBackend_ReferenceAliasingRefused pins that a repository name
// ending ":sha256" cannot alias another repository's digest reference:
// ("repo:sha256", hex) would otherwise join to the same key as
// ("repo", "sha256:"+hex) and overwrite the manifest stored there.
func TestOCIDistBackend_ReferenceAliasingRefused(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const mt = "application/vnd.oci.image.manifest.v1+json"
	manifestA := []byte(`{"schemaVersion":2,"mediaType":"` + mt + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("a") + `","size":1},"layers":[]}`)
	manifestB := []byte(`{"schemaVersion":2,"mediaType":"` + mt + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("b") + `","size":1},"layers":[]}`)

	digestA, err := withLinkedBlobs(reg).PutManifest(ctx, "repo", "v1", mt, manifestA)
	if err != nil {
		t.Fatalf("PutManifest A: %v", err)
	}
	hexA := strings.TrimPrefix(digestA, "sha256:")

	_, err = withLinkedBlobs(reg).PutManifest(ctx, "repo:sha256", hexA, mt, manifestB)
	var invalid InvalidRepositoryNameError
	if !errors.As(err, &invalid) {
		t.Fatalf("PutManifest to an aliasing name: want InvalidRepositoryNameError, got %v", err)
	}

	_, body, err := reg.GetManifest(ctx, "repo", digestA)
	if err != nil {
		t.Fatalf("GetManifest A by digest: %v", err)
	}
	if string(body) != string(manifestA) {
		t.Fatalf("manifest A was overwritten: got %s", body)
	}
}

// TestOCIDistBackend_RepositoryNameValidation pins the distribution-spec
// repository name grammar across the backend's entry points.
func TestOCIDistBackend_RepositoryNameValidation(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()

	for _, name := range []string{"alpine", "apps/web", "a.b/c_d", "a__b", "a-b"} {
		if !ValidRepositoryName(name) {
			t.Errorf("ValidRepositoryName(%q) = false, want true", name)
		}
		if _, err := reg.ListTags(ctx, name); errors.As(err, &InvalidRepositoryNameError{}) {
			t.Errorf("ListTags(%q) refused a valid name: %v", name, err)
		}
	}
	if ValidRepositoryName(strings.Repeat("a", 256)) {
		t.Error("ValidRepositoryName accepted a 256-byte name")
	}

	content := []byte("blob")
	digest := sha256Digest(content)
	for _, name := range []string{"repo:sha256", "Apps", "a//b", "/a", "a/", "a@b", ""} {
		if ValidRepositoryName(name) {
			t.Errorf("ValidRepositoryName(%q) = true, want false", name)
		}
		if err := reg.PutBlob(ctx, name, digest, content); !errors.As(err, &InvalidRepositoryNameError{}) {
			t.Errorf("PutBlob(%q): want InvalidRepositoryNameError, got %v", name, err)
		}
		if _, _, err := reg.GetManifest(ctx, name, "v1"); !errors.As(err, &InvalidRepositoryNameError{}) {
			t.Errorf("GetManifest(%q): want InvalidRepositoryNameError, got %v", name, err)
		}
		if _, err := reg.ListTags(ctx, name); !errors.As(err, &InvalidRepositoryNameError{}) {
			t.Errorf("ListTags(%q): want InvalidRepositoryNameError, got %v", name, err)
		}
	}
}

// TestOCIDistBackend_PutManifestDigestReferenceMismatch checks that a
// manifest PUT by digest must hash to that digest, so it cannot replace
// the content another digest names.
func TestOCIDistBackend_PutManifestDigestReferenceMismatch(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const mt = "application/vnd.oci.image.manifest.v1+json"
	mk := func(c string) []byte {
		return []byte(`{"schemaVersion":2,"mediaType":"` + mt + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` +
			repeat64(c) + `","size":4},"layers":[]}`)
	}
	manifestA, manifestB := mk("a"), mk("b")
	sumA := sha256.Sum256(manifestA)
	digestA := "sha256:" + hex.EncodeToString(sumA[:])

	got, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", digestA, mt, manifestA)
	if err != nil {
		t.Fatalf("PutManifest A by its digest: %v", err)
	}
	if got != digestA {
		t.Fatalf("digest = %s, want %s", got, digestA)
	}
	_, before, err := reg.GetManifest(ctx, "alpine", digestA)
	if err != nil {
		t.Fatalf("GetManifest A: %v", err)
	}

	_, err = withLinkedBlobs(reg).PutManifest(ctx, "alpine", digestA, mt, manifestB)
	var mismatch DigestMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("PUT of B at A's digest: want DigestMismatchError, got %v", err)
	}
	_, after, err := reg.GetManifest(ctx, "alpine", digestA)
	if err != nil {
		t.Fatalf("GetManifest A after rejected PUT: %v", err)
	}
	if string(after) != string(before) {
		t.Errorf("content behind A's digest changed:\n%s\nwant\n%s", after, before)
	}

	_, err = withLinkedBlobs(reg).PutManifest(ctx, "alpine", "sha512:"+repeat64("a"), mt, manifestB)
	var invalid InvalidDigestError
	if !errors.As(err, &invalid) {
		t.Errorf("non-sha256 digest reference: want InvalidDigestError, got %v", err)
	}

	sumB := sha256.Sum256(manifestB)
	if _, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "sha256:"+hex.EncodeToString(sumB[:]), mt, manifestB); err != nil {
		t.Errorf("PUT of B by its own digest: %v", err)
	}
}

// TestOCIDistBackend_PutManifestRefusesBodyMediaType pushes, through the
// real Registry backend, manifests whose JSON mediaType is not a manifest
// type or disagrees with the push's Content-Type: each is refused and
// nothing is served for the tag, so raw JSON is never served as HTML.
func TestOCIDistBackend_PutManifestRefusesBodyMediaType(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const ociManifest = "application/vnd.oci.image.manifest.v1+json"
	const ociIndex = "application/vnd.oci.image.index.v1+json"
	body := func(mt string) []byte {
		return []byte(`{"schemaVersion":2,"mediaType":"` + mt + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` +
			repeat64("a") + `","size":4},"layers":[],"annotations":{"x":"<script>alert(1)</script>"}}`)
	}
	cases := []struct {
		name, header, bodyType string
	}{
		{"html body type", ociManifest, "text/html"},
		{"html body type with params", ociManifest, "text/html; charset=utf-8"},
		{"body disagrees with header", ociManifest, ociIndex},
		{"html header and body", "text/html", "text/html"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tag := "bad" + string(rune('a'+i))
			_, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", tag, tc.header, body(tc.bodyType))
			var invalid InvalidManifestError
			if !errors.As(err, &invalid) {
				t.Fatalf("PutManifest: want InvalidManifestError, got %v", err)
			}
			if _, _, err := reg.GetManifest(ctx, "alpine", tag); err == nil {
				t.Fatalf("GetManifest of refused tag %s succeeded", tag)
			}
		})
	}

	// An agreeing body type, with parameters on the header, is accepted
	// and served under the body's type.
	if _, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "good", ociManifest+"; charset=utf-8", body(ociManifest)); err != nil {
		t.Fatalf("PutManifest agreeing type: %v", err)
	}
	mt, _, err := reg.GetManifest(ctx, "alpine", "good")
	if err != nil {
		t.Fatalf("GetManifest good: %v", err)
	}
	if mt != ociManifest {
		t.Errorf("Content-Type = %q, want %q", mt, ociManifest)
	}
}

// TestOCIDistBackend_GetManifestServesOnlyManifestTypes stores a manifest
// with a non-manifest media type behind the distribution API's back and
// checks GetManifest never serves that type as Content-Type.
func TestOCIDistBackend_GetManifestServesOnlyManifestTypes(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const ociManifest = "application/vnd.oci.image.manifest.v1+json"
	content := []byte(`{"schemaVersion":2,"mediaType":"` + ociManifest + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[]}`)
	if _, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "v1", ociManifest, content); err != nil {
		t.Fatalf("PutManifest: %v", err)
	}
	m, err := reg.storage.GetManifest(ctx, "alpine:v1")
	if err != nil {
		t.Fatalf("storage.GetManifest: %v", err)
	}
	m.MediaType = "text/html"
	if err := reg.storage.StoreManifest(ctx, "alpine:v1", m); err != nil {
		t.Fatalf("StoreManifest: %v", err)
	}
	mt, _, err := reg.GetManifest(ctx, "alpine", "v1")
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	if mt != ociManifest {
		t.Errorf("Content-Type = %q, want %q", mt, ociManifest)
	}
}

// TestOCIDistBackend_ListReposAndTags walks repositories and tags.
func TestOCIDistBackend_ListReposAndTags(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	m := []byte(`{
		"schemaVersion": 2,
		"mediaType": "application/vnd.oci.image.manifest.v1+json",
		"config": {"mediaType": "application/vnd.oci.image.config.v1+json", "digest": "sha256:` + repeat64("c") + `", "size": 4},
		"layers": []
	}`)
	for _, ref := range []struct{ name, tag string }{
		{"alpine", "3.20"},
		{"alpine", "3.21"},
		{"distroless/static", "latest"},
	} {
		if _, err := withLinkedBlobs(reg).PutManifest(ctx, ref.name, ref.tag, "application/vnd.oci.image.manifest.v1+json", m); err != nil {
			t.Fatalf("PutManifest %s:%s: %v", ref.name, ref.tag, err)
		}
	}

	repos, err := reg.ListRepositories(ctx, 0)
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	wantRepos := map[string]bool{"alpine": true, "distroless/static": true}
	for _, r := range repos {
		delete(wantRepos, r)
	}
	if len(wantRepos) != 0 {
		t.Errorf("missing repos: %v (got %v)", wantRepos, repos)
	}

	tags, err := reg.ListTags(ctx, "alpine")
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags) != 2 {
		t.Errorf("expected 2 alpine tags, got %v", tags)
	}
}

// TestOCIDistBackend_ListRepositoriesDigestOnly checks that the catalog
// lists a repository pushed only by digest, and one whose last tag was
// deleted while its digest-keyed manifest remains.
func TestOCIDistBackend_ListRepositoriesDigestOnly(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const mediaType = "application/vnd.oci.image.manifest.v1+json"
	body := []byte(`{"schemaVersion":2,"mediaType":"` + mediaType + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[]}`)
	tagged := []byte(`{"schemaVersion":2,"mediaType":"` + mediaType + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[],"annotations":{"k":"v"}}`)

	if _, err := withLinkedBlobs(reg).PutManifest(ctx, "digestonly", sha256Digest(body), mediaType, body); err != nil {
		t.Fatalf("PutManifest by digest: %v", err)
	}
	digest, err := withLinkedBlobs(reg).PutManifest(ctx, "tagged", "v1", mediaType, tagged)
	if err != nil {
		t.Fatalf("PutManifest by tag: %v", err)
	}

	repos, err := reg.ListRepositories(ctx, 0)
	if err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(repos) != 2 || repos[0] != "digestonly" || repos[1] != "tagged" {
		t.Fatalf("ListRepositories = %v, want [digestonly tagged]", repos)
	}

	if err := reg.DeleteManifest(ctx, "tagged", "v1"); err != nil {
		t.Fatalf("DeleteManifest by tag: %v", err)
	}
	if _, _, err := reg.GetManifest(ctx, "tagged", digest); err != nil {
		t.Fatalf("GetManifest by digest after tag delete: %v", err)
	}
	repos, err = reg.ListRepositories(ctx, 0)
	if err != nil {
		t.Fatalf("ListRepositories after tag delete: %v", err)
	}
	if len(repos) != 2 || repos[0] != "digestonly" || repos[1] != "tagged" {
		t.Fatalf("ListRepositories after tag delete = %v, want [digestonly tagged]", repos)
	}
}

// TestOCIDistBackend_ListTagsBeyondFirstPage puts more manifests than one
// storage page holds ahead of the target repository, so its tags only
// appear on a later page: ListTags must follow the storage cursor.
func TestOCIDistBackend_ListTagsBeyondFirstPage(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	m := []byte(`{
		"schemaVersion": 2,
		"mediaType": "application/vnd.oci.image.manifest.v1+json",
		"config": {"mediaType": "application/vnd.oci.image.config.v1+json", "digest": "sha256:` + repeat64("c") + `", "size": 4},
		"layers": []
	}`)
	const fillers = 520
	for i := 0; i < fillers; i++ {
		tag := fmt.Sprintf("t%04d", i)
		if _, err := withLinkedBlobs(reg).PutManifest(ctx, "aaa/filler", tag, "application/vnd.oci.image.manifest.v1+json", m); err != nil {
			t.Fatalf("PutManifest aaa/filler:%s: %v", tag, err)
		}
	}
	for _, tag := range []string{"3.20", "3.21"} {
		if _, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", tag, "application/vnd.oci.image.manifest.v1+json", m); err != nil {
			t.Fatalf("PutManifest alpine:%s: %v", tag, err)
		}
	}

	tags, err := reg.ListTags(ctx, "alpine")
	if err != nil {
		t.Fatalf("ListTags alpine: %v", err)
	}
	if len(tags) != 2 || tags[0] != "3.20" || tags[1] != "3.21" {
		t.Errorf("ListTags alpine = %v, want [3.20 3.21]", tags)
	}

	filler, err := reg.ListTags(ctx, "aaa/filler")
	if err != nil {
		t.Fatalf("ListTags aaa/filler: %v", err)
	}
	if len(filler) != fillers {
		t.Errorf("ListTags aaa/filler returned %d tags, want %d", len(filler), fillers)
	}
}

// TestOCIDistBackend_RefusesPlaintextWhenEncryptByDefault checks that the
// distribution route, which stores the client's bytes as sent, refuses
// writes while encryption by default is on.
func TestOCIDistBackend_RefusesPlaintextWhenEncryptByDefault(t *testing.T) {
	ctx := context.Background()
	content := []byte("layer bytes")
	digest := sha256Digest(content)

	client := newMockStorageClient()
	storage, err := NewQuicBaaSStorage(client)
	if err != nil {
		t.Fatalf("NewQuicBaaSStorage: %v", err)
	}
	cfg := validTestConfig()
	cfg.Encryption.EncryptByDefault = true
	reg, err := NewRegistry(cfg, testLogger(), WithStorage(storage))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	stored := func() int {
		client.mu.RLock()
		defer client.mu.RUnlock()
		return len(client.data)
	}
	before := stored()

	var refused EncryptionNotConfiguredError
	if err := reg.PutBlob(ctx, "alpine", digest, content); !errors.As(err, &refused) {
		t.Fatalf("PutBlob error = %v, want EncryptionNotConfiguredError", err)
	}
	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[]}`)
	if _, err := reg.PutManifest(ctx, "alpine", "3.20", "application/vnd.oci.image.manifest.v1+json", manifest); !errors.As(err, &refused) {
		t.Fatalf("PutManifest error = %v, want EncryptionNotConfiguredError", err)
	}
	if after := stored(); after != before {
		t.Fatalf("refused /v2 writes stored %d entries", after-before)
	}
	exists, err := reg.BlobExists(ctx, "alpine", digest)
	if err != nil {
		t.Fatalf("BlobExists: %v", err)
	}
	if exists {
		t.Fatal("a refused PutBlob stored the blob")
	}

	if err := newTestRegistry(t).PutBlob(ctx, "alpine", digest, content); err != nil {
		t.Fatalf("PutBlob with encryption by default off: %v", err)
	}
}

// TestOCIDistBackend_DefaultConfigStoresNoPlaintext checks that the default
// configuration, which encrypts by default, refuses /v2 writes (the route has
// no encryption path yet) and stores nothing, rather than storing plaintext.
func TestOCIDistBackend_DefaultConfigStoresNoPlaintext(t *testing.T) {
	ctx := context.Background()
	content := []byte("distribution layer bytes stored only encrypted")
	digest := sha256Digest(content)
	config := []byte(`{"architecture":"amd64","os":"linux","marker":"plain config text"}`)
	configDigest := sha256Digest(config)

	client := newMockStorageClient()
	storage, err := NewQuicBaaSStorage(client)
	if err != nil {
		t.Fatalf("NewQuicBaaSStorage: %v", err)
	}
	cfg := DefaultRegistryConfig()
	cfg.TLS.Enabled = false
	cfg.Storage.Encrypted = false
	if !cfg.Encryption.EncryptByDefault {
		t.Fatal("the default configuration must encrypt by default")
	}
	kmsClient, _ := newTestSDKKMSClient(t)
	reg, err := NewRegistry(cfg, testLogger(), WithStorage(storage), WithKMS(kmsClient))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })

	if err := reg.PutBlob(ctx, "alpine", digest, content); err != nil {
		t.Fatalf("PutBlob with the default config: %v", err)
	}
	if err := reg.PutBlob(ctx, "alpine", configDigest, config); err != nil {
		t.Fatalf("PutBlob(config) with the default config: %v", err)
	}
	const mediaType = "application/vnd.oci.image.manifest.v1+json"
	manifest := []byte(`{"schemaVersion":2,"mediaType":"` + mediaType + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + configDigest + `","size":` + strconv.Itoa(len(config)) + `},"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":"` + digest + `","size":` + strconv.Itoa(len(content)) + `}],"annotations":{"marker":"plain manifest text"}}`)
	manifestDigest, err := reg.PutManifest(ctx, "alpine", "3.20", mediaType, manifest)
	if err != nil {
		t.Fatalf("PutManifest with the default config: %v", err)
	}

	// Nothing the client sent is stored in plain.
	client.mu.RLock()
	for key, value := range client.data {
		for _, plain := range [][]byte{content, config, manifest} {
			if bytes.Contains(value, plain) {
				client.mu.RUnlock()
				t.Fatalf("entry %s holds pushed bytes in plain", key)
			}
		}
	}
	client.mu.RUnlock()
	if _, err := storage.GetBlob(ctx, digest); err == nil {
		t.Fatal("the plaintext digest slot holds the blob")
	}

	// The distribution API returns the pushed bytes under their digests.
	got, err := reg.GetBlob(ctx, "alpine", digest)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("GetBlob = %q, %v; want the pushed layer", got, err)
	}
	if exists, err := reg.BlobExists(ctx, "alpine", digest); err != nil || !exists {
		t.Fatalf("BlobExists = %v, %v; want true", exists, err)
	}
	if size, err := reg.BlobSize(ctx, "alpine", digest); err != nil || size != int64(len(content)) {
		t.Fatalf("BlobSize = %d, %v; want %d", size, err, len(content))
	}
	for _, ref := range []string{"3.20", manifestDigest} {
		gotType, body, err := reg.GetManifest(ctx, "alpine", ref)
		if err != nil || gotType != mediaType || !bytes.Equal(body, manifest) {
			t.Fatalf("GetManifest(%s) = %s, %q, %v; want the pushed manifest", ref, gotType, body, err)
		}
	}

	// Deleting the blob removes its encrypted copy with it.
	envDigest, sealed, err := storage.SealedBlob(ctx, digest)
	if err != nil || !sealed {
		t.Fatalf("SealedBlob = %s, %v, %v; want the envelope digest", envDigest, sealed, err)
	}
	if err := storage.DeleteBlob(ctx, digest); err != nil {
		t.Fatalf("DeleteBlob: %v", err)
	}
	if exists, err := storage.BlobExists(ctx, envDigest); err != nil || exists {
		t.Fatalf("envelope exists after DeleteBlob = %v, %v; want false", exists, err)
	}
	if exists, err := storage.BlobExists(ctx, digest); err != nil || exists {
		t.Fatalf("BlobExists after DeleteBlob = %v, %v; want false", exists, err)
	}
	client.mu.RLock()
	for key := range client.data {
		if strings.Contains(key, entityTypeBlobSealed) && strings.Contains(key, strings.TrimPrefix(digest, "sha256:")) {
			client.mu.RUnlock()
			t.Fatalf("DeleteBlob left the sealed record %s", key)
		}
	}
	client.mu.RUnlock()
}

// TestOCIDistBackend_ManifestBytesRoundTrip checks that a manifest GET
// serves the bytes that were pushed, so they hash to the digest.
func TestOCIDistBackend_ManifestBytesRoundTrip(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const mediaType = "application/vnd.oci.image.manifest.v1+json"
	body := []byte("{\n   \"layers\" : [ ],\n\t\"mediaType\":\"" + mediaType + "\",  \"schemaVersion\": 2,\n" +
		"  \"config\": {\"size\": 4, \"digest\": \"sha256:" + repeat64("c") + "\", \"mediaType\": \"application/vnd.oci.image.config.v1+json\"}\n}\n")

	digest, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "3.20", mediaType, body)
	if err != nil {
		t.Fatalf("PutManifest: %v", err)
	}
	if digest != sha256Digest(body) {
		t.Fatalf("digest = %s, want %s", digest, sha256Digest(body))
	}
	for _, ref := range []string{"3.20", digest} {
		_, got, err := reg.GetManifest(ctx, "alpine", ref)
		if err != nil {
			t.Fatalf("GetManifest %s: %v", ref, err)
		}
		if string(got) != string(body) {
			t.Fatalf("GetManifest %s served\n%s\nwant\n%s", ref, got, body)
		}
		if sha256Digest(got) != digest {
			t.Fatalf("GetManifest %s bytes hash to %s, want %s", ref, sha256Digest(got), digest)
		}
	}
}

// TestOCIDistBackend_IndexRoundTrip checks that an image index keeps its
// child descriptors.
func TestOCIDistBackend_IndexRoundTrip(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const mediaType = "application/vnd.oci.image.index.v1+json"
	childA := "sha256:" + repeat64("a")
	childB := "sha256:" + repeat64("b")
	body := []byte(`{"schemaVersion":2,"mediaType":"` + mediaType + `","manifests":[` +
		`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + childA + `","size":10,"platform":{"architecture":"amd64","os":"linux"}},` +
		`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"` + childB + `","size":11,"platform":{"architecture":"arm64","os":"linux"}}]}`)

	digest, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "multi", mediaType, body)
	if err != nil {
		t.Fatalf("PutManifest: %v", err)
	}
	gotType, got, err := reg.GetManifest(ctx, "alpine", "multi")
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	if string(got) != string(body) {
		t.Fatalf("GetManifest served\n%s\nwant\n%s", got, body)
	}
	if gotType != mediaType {
		t.Errorf("media type = %q, want %q", gotType, mediaType)
	}
	for _, ref := range []string{"multi", digest} {
		m, err := reg.storage.GetManifest(ctx, refJoin("alpine", ref))
		if err != nil {
			t.Fatalf("storage.GetManifest %s: %v", ref, err)
		}
		if len(m.Manifests) != 2 || m.Manifests[0].Digest != childA || m.Manifests[1].Digest != childB {
			t.Fatalf("stored index %s children = %+v, want %s and %s", ref, m.Manifests, childA, childB)
		}
	}
}

// TestOCIDistBackend_DeleteByDigestRemovesTags checks that deleting a
// manifest by digest leaves no tag resolving to it.
func TestOCIDistBackend_DeleteByDigestRemovesTags(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const mediaType = "application/vnd.oci.image.manifest.v1+json"
	body := []byte(`{"schemaVersion":2,"mediaType":"` + mediaType + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[]}`)
	other := []byte(`{"schemaVersion":2,"mediaType":"` + mediaType + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[],"annotations":{"k":"v"}}`)

	var digest string
	for _, tag := range []string{"a", "b"} {
		d, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", tag, mediaType, body)
		if err != nil {
			t.Fatalf("PutManifest %s: %v", tag, err)
		}
		digest = d
	}
	// A tag naming other content survives.
	if _, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "c", mediaType, other); err != nil {
		t.Fatalf("PutManifest c: %v", err)
	}

	if err := reg.DeleteManifest(ctx, "alpine", digest); err != nil {
		t.Fatalf("DeleteManifest by digest: %v", err)
	}
	for _, ref := range []string{"a", "b", digest} {
		if _, _, err := reg.GetManifest(ctx, "alpine", ref); err == nil {
			t.Errorf("GetManifest %s still resolves after delete by digest", ref)
		}
	}
	tags, err := reg.ListTags(ctx, "alpine")
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags) != 1 || tags[0] != "c" {
		t.Fatalf("ListTags = %v, want [c]", tags)
	}
	if _, _, err := reg.GetManifest(ctx, "alpine", "c"); err != nil {
		t.Fatalf("GetManifest c: %v", err)
	}
}

// retagAfterListClient runs afterList once, right after the first read
// of a manifest key ending in tagKey that follows arming it. Delete by
// digest lists the keys and then reads each manifest, so a test arms it
// before the delete to move the tag between the scan reading it and the
// deletes.
type retagAfterListClient struct {
	*mockStorageClient
	tagKey    string
	armed     atomic.Bool
	afterList func()
}

func (c *retagAfterListClient) Get(ctx context.Context, entityType, key string) ([]byte, bool, error) {
	value, found, err := c.mockStorageClient.Get(ctx, entityType, key)
	if entityType == entityTypeManifest && strings.HasSuffix(key, c.tagKey) && c.armed.CompareAndSwap(true, false) {
		c.afterList()
	}
	return value, found, err
}

// TestOCIDistBackend_DeleteByDigestKeepsRetaggedTag moves a tag to other
// content after delete-by-digest listed it: the tag now names other
// content and must survive.
func TestOCIDistBackend_DeleteByDigestKeepsRetaggedTag(t *testing.T) {
	ctx := context.Background()
	const mediaType = "application/vnd.oci.image.manifest.v1+json"
	body := []byte(`{"schemaVersion":2,"mediaType":"` + mediaType + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[]}`)
	other := []byte(`{"schemaVersion":2,"mediaType":"` + mediaType + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4},"layers":[],"annotations":{"k":"v"}}`)

	client := &retagAfterListClient{mockStorageClient: newMockStorageClient(), tagKey: "alpine:v1", afterList: func() {}}
	storage, err := NewQuicBaaSStorage(client)
	if err != nil {
		t.Fatalf("NewQuicBaaSStorage: %v", err)
	}
	reg, err := NewRegistry(validTestConfig(), testLogger(), WithStorage(storage))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })

	digest, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "v1", mediaType, body)
	if err != nil {
		t.Fatalf("PutManifest v1: %v", err)
	}
	client.afterList = func() {
		if _, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", "v1", mediaType, other); err != nil {
			t.Errorf("retag v1: %v", err)
		}
	}
	client.armed.Store(true)
	if err := reg.DeleteManifest(ctx, "alpine", digest); err != nil {
		t.Fatalf("DeleteManifest by digest: %v", err)
	}
	_, got, err := reg.GetManifest(ctx, "alpine", "v1")
	if err != nil {
		t.Fatalf("GetManifest v1 after retag: %v", err)
	}
	if string(got) != string(other) {
		t.Fatalf("v1 = %s, want the retagged manifest", got)
	}
	if _, _, err := reg.GetManifest(ctx, "alpine", digest); err == nil {
		t.Error("the deleted digest still resolves")
	}
}

// TestOCIDistBackend_PutManifestRefusesNonManifestJSON pushes JSON that is
// not an OCI image manifest or index: each is refused with
// InvalidManifestError and nothing is stored for the tag.
func TestOCIDistBackend_PutManifestRefusesNonManifestJSON(t *testing.T) {
	reg := newTestRegistry(t)
	ctx := context.Background()
	const ociManifest = "application/vnd.oci.image.manifest.v1+json"
	const ociIndex = "application/vnd.oci.image.index.v1+json"
	config := `"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4}`
	cases := []struct {
		name, mediaType, body string
	}{
		{"null", ociManifest, `null`},
		{"empty object", ociManifest, `{}`},
		{"schemaVersion 1", ociManifest, `{"schemaVersion":1,"mediaType":"` + ociManifest + `",` + config + `,"layers":[]}`},
		{"bad layer digest", ociManifest, `{"schemaVersion":2,"mediaType":"` + ociManifest + `",` + config +
			`,"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar","digest":"sha256:zz","size":1}]}`},
		{"index without manifests", ociIndex, `{"schemaVersion":2,"mediaType":"` + ociIndex + `"}`},
		{"layers absent", ociManifest, `{"schemaVersion":2,"mediaType":"` + ociManifest + `",` + config + `}`},
		{"layers null", ociManifest, `{"schemaVersion":2,"mediaType":"` + ociManifest + `",` + config + `,"layers":null}`},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tag := fmt.Sprintf("bad%d", i)
			_, err := withLinkedBlobs(reg).PutManifest(ctx, "alpine", tag, tc.mediaType, []byte(tc.body))
			var invalid InvalidManifestError
			if !errors.As(err, &invalid) {
				t.Fatalf("PutManifest: want InvalidManifestError, got %v", err)
			}
			if _, _, err := reg.GetManifest(ctx, "alpine", tag); err == nil {
				t.Fatalf("GetManifest of refused tag %s succeeded", tag)
			}
		})
	}
}

// TestCheckManifestShape_LayersArray pins that an image manifest must carry a
// layers array: an absent or null layers key is refused, an empty array is
// accepted.
func TestCheckManifestShape_LayersArray(t *testing.T) {
	const ociManifest = "application/vnd.oci.image.manifest.v1+json"
	head := `{"schemaVersion":2,"mediaType":"` + ociManifest + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + repeat64("c") + `","size":4}`
	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"absent", head + `}`, true},
		{"null", head + `,"layers":null}`, true},
		{"empty", head + `,"layers":[]}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkManifestShape([]byte(tc.body), ociManifest)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("checkManifestShape = %v, want nil", err)
				}
				return
			}
			var invalid InvalidManifestError
			if !errors.As(err, &invalid) {
				t.Fatalf("checkManifestShape = %v, want InvalidManifestError", err)
			}
		})
	}
}
