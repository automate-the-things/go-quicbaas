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
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const agilityRepo = "agile/app"

func sha512Digest(b []byte) string {
	sum := sha512.Sum512(b)
	return "sha512:" + hex.EncodeToString(sum[:])
}

func TestDigestAlgorithms_DefaultIsSHA256(t *testing.T) {
	if DefaultDigestAlgorithm != "sha256" {
		t.Fatalf("DefaultDigestAlgorithm = %q, want sha256", DefaultDigestAlgorithm)
	}
	if got, want := DigestAlgorithms(), []string{"sha256", "sha512"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DigestAlgorithms() = %v, want %v", got, want)
	}
}

// TestParseDigest checks that a digest's algorithm is the identifier it
// carries, that an identifier outside the accepted set is refused rather
// than read as the default, and that the encoding is checked against the
// named algorithm's length.
func TestParseDigest(t *testing.T) {
	content := []byte("content")
	for _, tc := range []struct {
		digest    string
		algorithm string
	}{
		{sha256Digest(content), "sha256"},
		{sha512Digest(content), "sha512"},
	} {
		algorithm, encoded, err := ParseDigest(tc.digest)
		if err != nil {
			t.Fatalf("ParseDigest(%q): %v", tc.digest, err)
		}
		if algorithm != tc.algorithm || tc.algorithm+":"+encoded != tc.digest {
			t.Fatalf("ParseDigest(%q) = %q, %q", tc.digest, algorithm, encoded)
		}
	}
	for _, bad := range []string{
		"",
		strings.Repeat("a", 64),
		":" + strings.Repeat("a", 64),
		"sha384:" + strings.Repeat("a", 96),
		"md5:" + strings.Repeat("a", 32),
		"SHA256:" + strings.Repeat("a", 64),
		"sha256:" + strings.Repeat("a", 128),
		"sha512:" + strings.Repeat("a", 64),
		"sha256:" + strings.Repeat("A", 64),
		"sha256:" + strings.Repeat("g", 64),
	} {
		_, _, err := ParseDigest(bad)
		var invalid InvalidDigestError
		if !errors.As(err, &invalid) {
			t.Errorf("ParseDigest(%q) = %v, want InvalidDigestError", bad, err)
		}
		if IsDigest(bad) {
			t.Errorf("IsDigest(%q) = true", bad)
		}
	}
}

func TestComputeDigest(t *testing.T) {
	content := []byte("content")
	for algorithm, want := range map[string]string{"sha256": sha256Digest(content), "sha512": sha512Digest(content)} {
		got, err := ComputeDigest(algorithm, content)
		if err != nil || got != want {
			t.Fatalf("ComputeDigest(%s) = %q, %v; want %q", algorithm, got, err, want)
		}
	}
	if _, err := ComputeDigest("sha384", content); err == nil {
		t.Fatal("ComputeDigest(sha384) accepted an algorithm the registry does not")
	}
}

// pushAgilityImage pushes a layer and a config blob into agilityRepo and
// returns an image manifest naming them, with subject set when not empty.
func pushAgilityImage(t *testing.T, reg *Registry, layer, subject string) []byte {
	t.Helper()
	ctx := context.Background()
	config := []byte(`{"architecture":"amd64","os":"linux"}`)
	for _, b := range [][]byte{[]byte(layer), config} {
		if err := reg.PutBlob(ctx, agilityRepo, sha256Digest(b), b); err != nil {
			t.Fatalf("PutBlob: %v", err)
		}
	}
	m := `{"schemaVersion":2,"mediaType":"` + ociManifestType + `",` +
		`"config":{"mediaType":"` + ociConfigType + `","digest":"` + sha256Digest(config) + `","size":` + strconv.Itoa(len(config)) + `},` +
		`"layers":[{"mediaType":"` + plainLayerType + `","digest":"` + sha256Digest([]byte(layer)) + `","size":` + strconv.Itoa(len(layer)) + `}]`
	if subject != "" {
		m += `,"subject":{"mediaType":"` + ociManifestType + `","digest":"` + subject + `","size":1}`
	}
	return []byte(m + `}`)
}

// TestPutManifest_BySHA512Digest checks that a manifest put by a SHA-512
// digest is stored and served under that digest: the registry hashes the
// body with the algorithm the reference names, not with SHA-256.
func TestPutManifest_BySHA512Digest(t *testing.T) {
	reg := encryptedLayersRegistry(t, false)
	ctx := context.Background()
	body := pushAgilityImage(t, reg, "layer", "")
	ref := sha512Digest(body)

	digest, err := reg.PutManifest(ctx, agilityRepo, ref, ociManifestType, body)
	if err != nil {
		t.Fatalf("PutManifest by %s: %v", ref, err)
	}
	if digest != ref {
		t.Fatalf("PutManifest returned %q, want %q", digest, ref)
	}
	_, got, err := reg.GetManifest(ctx, agilityRepo, ref)
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	if string(got) != string(body) {
		t.Fatalf("GetManifest served %q, want the pushed bytes", got)
	}
	tags, err := reg.ListTags(ctx, agilityRepo)
	if err != nil || len(tags) != 0 {
		t.Fatalf("ListTags = %v, %v; a digest push makes no tag", tags, err)
	}
	repos, err := reg.ListRepositories(ctx, 0)
	if err != nil || !reflect.DeepEqual(repos, []string{agilityRepo}) {
		t.Fatalf("ListRepositories = %v, %v; want [%s]", repos, err, agilityRepo)
	}
	if err := reg.DeleteManifest(ctx, agilityRepo, ref); err != nil {
		t.Fatalf("DeleteManifest: %v", err)
	}
	if _, _, err := reg.GetManifest(ctx, agilityRepo, ref); err == nil {
		t.Fatal("GetManifest found a deleted manifest")
	}
}

// TestPutManifest_SHA512DigestMismatch checks that a body is checked
// against a SHA-512 reference under SHA-512.
func TestPutManifest_SHA512DigestMismatch(t *testing.T) {
	reg := encryptedLayersRegistry(t, false)
	body := pushAgilityImage(t, reg, "layer", "")
	_, err := reg.PutManifest(context.Background(), agilityRepo, sha512Digest([]byte("other")), ociManifestType, body)
	var mismatch DigestMismatchError
	if !errors.As(err, &mismatch) || mismatch.Actual != sha512Digest(body) {
		t.Fatalf("PutManifest = %v, want DigestMismatchError computed under sha512", err)
	}
}

// TestPutManifest_RefusesAnUnacceptedDigestAlgorithm checks that a digest
// reference naming an algorithm outside the accepted set is refused.
func TestPutManifest_RefusesAnUnacceptedDigestAlgorithm(t *testing.T) {
	reg := encryptedLayersRegistry(t, false)
	body := pushAgilityImage(t, reg, "layer", "")
	for _, ref := range []string{"sha384:" + strings.Repeat("a", 96), "md5:" + strings.Repeat("a", 32)} {
		_, err := reg.PutManifest(context.Background(), agilityRepo, ref, ociManifestType, body)
		var invalid InvalidDigestError
		if !errors.As(err, &invalid) {
			t.Fatalf("PutManifest by %s = %v, want InvalidDigestError", ref, err)
		}
	}
}

// TestPutManifest_TagUsesTheDefaultAlgorithm checks that a manifest put by
// tag is addressed by its SHA-256.
func TestPutManifest_TagUsesTheDefaultAlgorithm(t *testing.T) {
	reg := encryptedLayersRegistry(t, false)
	body := pushAgilityImage(t, reg, "layer", "")
	digest, err := reg.PutManifest(context.Background(), agilityRepo, "v1", ociManifestType, body)
	if err != nil || digest != sha256Digest(body) {
		t.Fatalf("PutManifest by tag = %q, %v; want %q", digest, err, sha256Digest(body))
	}
}

// TestListReferrers_FindsAReferrerPushedBySHA512 checks that a referrer
// stored under a SHA-512 digest is listed, under that digest, alongside
// one stored under SHA-256.
func TestListReferrers_FindsAReferrerPushedBySHA512(t *testing.T) {
	reg := encryptedLayersRegistry(t, false)
	ctx := context.Background()
	image := pushAgilityImage(t, reg, "image", "")
	subject, err := reg.PutManifest(ctx, agilityRepo, "v1", ociManifestType, image)
	if err != nil {
		t.Fatalf("PutManifest image: %v", err)
	}
	by256 := pushAgilityImage(t, reg, "sbom", subject)
	if _, err := reg.PutManifest(ctx, agilityRepo, sha256Digest(by256), ociManifestType, by256); err != nil {
		t.Fatalf("PutManifest sha256 referrer: %v", err)
	}
	by512 := pushAgilityImage(t, reg, "signature", subject)
	if _, err := reg.PutManifest(ctx, agilityRepo, sha512Digest(by512), ociManifestType, by512); err != nil {
		t.Fatalf("PutManifest sha512 referrer: %v", err)
	}

	refs, err := reg.ListReferrers(ctx, agilityRepo, subject, "")
	if err != nil {
		t.Fatalf("ListReferrers: %v", err)
	}
	got := map[string]bool{}
	for _, d := range refs {
		got[d.Digest] = true
	}
	want := map[string]bool{sha256Digest(by256): true, sha512Digest(by512): true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListReferrers digests = %v, want %v", got, want)
	}
}
