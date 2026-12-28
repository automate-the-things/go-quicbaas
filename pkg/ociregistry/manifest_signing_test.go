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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
)

// newSigningTestRegistry builds a registry that signs through the SDK signer.
func newSigningTestRegistry(t *testing.T) (*Registry, *fakeSDKKMS) {
	t.Helper()
	storage, err := NewQuicBaaSStorage(newMockStorageClient())
	if err != nil {
		t.Fatalf("NewQuicBaaSStorage: %v", err)
	}
	sdkKMS := newFakeSDKKMS()
	sdkKMS.addECDSAKey(t, defaultSigningKeyID, elliptic.P256(), kms.AlgorithmECDSAP256)
	sdkKMS.addECDSAKey(t, "web-sign", elliptic.P256(), kms.AlgorithmECDSAP256)
	reg, err := NewRegistry(validTestConfig(), testLogger(), WithStorage(storage), WithSigner(newTestSDKSigner(t, sdkKMS)))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	return reg, sdkKMS
}

// signTestImage is an image with one layer per content.
func signTestImage(annotations map[string]string, layers ...[]byte) *Image {
	const layerType = "application/vnd.oci.image.layer.v1.tar"
	img := &Image{Manifest: &ImageManifest{
		SchemaVersion: 2,
		MediaType:     "application/vnd.oci.image.manifest.v1+json",
		Annotations:   annotations,
	}}
	for _, content := range layers {
		sum := sha256.Sum256(content)
		d := "sha256:" + hex.EncodeToString(sum[:])
		img.Layers = append(img.Layers, Layer{Digest: d, MediaType: layerType, Size: int64(len(content)), Content: content})
		img.Manifest.Layers = append(img.Manifest.Layers, Descriptor{MediaType: layerType, Digest: d, Size: int64(len(content))})
	}
	return img
}

// manifestSignatureVerifies rebuilds m's signing payload for ref, as a
// verifier holding the stored manifest would, and checks the recorded
// signature against the KMS's key for the recorded key ID.
func manifestSignatureVerifies(t *testing.T, sdkKMS *fakeSDKKMS, ref string, m *ImageManifest) bool {
	t.Helper()
	sig, err := base64.StdEncoding.DecodeString(m.Annotations[ManifestAnnotationSignature])
	if err != nil {
		t.Fatalf("decode signature annotation: %v", err)
	}
	payload, err := manifestSigningPayload(ref, m)
	if err != nil {
		t.Fatalf("manifestSigningPayload: %v", err)
	}
	digest := sha256.Sum256(payload)
	return ecdsa.VerifyASN1(sdkKMS.publicKey(t, m.Annotations[ManifestAnnotationSigningKeyID]), digest[:], sig)
}

func TestRegistryPush_SignatureCoversAnnotations(t *testing.T) {
	reg, sdkKMS := newSigningTestRegistry(t)
	ctx := context.Background()
	const ref = "apps/web:v1"
	const title = "org.opencontainers.image.title"

	err := reg.Push(ctx, ref, signTestImage(map[string]string{title: "web"}, []byte("layer-one")), PushOptions{SignImage: true})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	stored, err := reg.storage.GetManifest(ctx, ref)
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	want := map[string]string{
		ManifestAnnotationSigned:             "true",
		ManifestAnnotationSigningKeyID:       defaultSigningKeyID,
		ManifestAnnotationSignatureAlgorithm: SignatureAlgorithmECDSAP256SHA256,
		title:                                "web",
	}
	for k, v := range want {
		if got := stored.Annotations[k]; got != v {
			t.Errorf("annotation %s = %q, want %q", k, got, v)
		}
	}
	if !manifestSignatureVerifies(t, sdkKMS, ref, stored) {
		t.Fatal("the stored manifest's signature does not verify")
	}

	// The signature covers the pushed annotations: rewriting one breaks it.
	stored.Annotations[title] = "attacker"
	if manifestSignatureVerifies(t, sdkKMS, ref, stored) {
		t.Fatal("the signature does not cover the manifest annotations")
	}
}

// The annotation names are public: they are spelled out here. The registry
// writes the current ones only, still verifies a manifest signed under the
// earlier ones, and refuses any other set with the annotation it needs.
func TestRegistrySignatureAnnotationNames(t *testing.T) {
	reg, sdkKMS := newSigningTestRegistry(t)
	WithVerifier(ecdsaTestVerifier{t: t, sdkKMS: sdkKMS})(reg)
	ctx := context.Background()
	const ref = "apps/web:v1"
	const prefix = "com.automatethethings.quicbaas.registry."
	names := []string{"signed", "signing-key-id", "signature-algorithm", "signature"}

	if err := reg.Push(ctx, ref, signTestImage(nil, []byte("layer")), PushOptions{SignImage: true}); err != nil {
		t.Fatalf("Push: %v", err)
	}
	stored, err := reg.storage.GetManifest(ctx, ref)
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	if len(stored.Annotations) != len(names) {
		t.Errorf("annotations = %v, want the four signature annotations", stored.Annotations)
	}
	renamed := func(to string) *ImageManifest {
		m := *stored
		m.Annotations = make(map[string]string, len(names))
		for _, name := range names {
			value := stored.Annotations[prefix+name]
			if value == "" {
				t.Errorf("annotation %s is not set", prefix+name)
			}
			m.Annotations[to+name] = value
		}
		return &m
	}
	const earlier = "org.letstrust.registry."
	for _, accepted := range []*ImageManifest{stored, renamed(earlier)} {
		if err := reg.verifyManifest(ctx, ref, accepted, ""); err != nil {
			t.Fatalf("verifyManifest(%v): %v", accepted.Annotations, err)
		}
	}

	refused := map[string]*ImageManifest{
		"other names":                       renamed("org.example.registry."),
		"earlier names, content changed":    renamed(earlier),
		"earlier names, forged signature":   renamed(earlier),
		"earlier names, other key":          renamed(earlier),
		"earlier names, no signature":       renamed(earlier),
		"signed flag current, rest earlier": renamed(earlier),
	}
	refused["earlier names, content changed"].Annotations["team"] = "attacker"
	refused["earlier names, forged signature"].Annotations[earlier+"signature"] = base64.StdEncoding.EncodeToString([]byte("forged"))
	refused["earlier names, other key"].Annotations[earlier+"signing-key-id"] = "other-key"
	delete(refused["earlier names, no signature"].Annotations, earlier+"signature")
	refused["signed flag current, rest earlier"].Annotations[prefix+"signed"] = "true"
	for name, m := range refused {
		err := reg.verifyManifest(ctx, ref, m, "")
		if !errors.As(err, &SignatureVerificationFailedError{}) {
			t.Errorf("%s: verifyManifest error = %v, want SignatureVerificationFailedError", name, err)
		}
	}
	if err := reg.verifyManifest(ctx, ref, refused["other names"], ""); err == nil || !strings.Contains(err.Error(), prefix+"signed") {
		t.Errorf("verifyManifest error = %v, want it to name %s", err, prefix+"signed")
	}
}

// A caller can no more present the earlier signature annotations than the
// current ones: a push drops them and a manifest PUT that carries one is
// refused.
func TestRegistry_EarlierSignatureAnnotationsAreTheRegistrysOnly(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"signed", "signing-key-id", "signature-algorithm", "signature"} {
		key := "org.letstrust.registry." + name
		t.Run(name, func(t *testing.T) {
			reg, _ := newSigningTestRegistry(t)
			if err := reg.Push(ctx, "apps/web:v1", signTestImage(map[string]string{key: "true"}, []byte("layer")), PushOptions{}); err != nil {
				t.Fatalf("Push: %v", err)
			}
			stored, err := reg.storage.GetManifest(ctx, "apps/web:v1")
			if err != nil {
				t.Fatalf("GetManifest: %v", err)
			}
			if v, ok := stored.Annotations[key]; ok {
				t.Errorf("annotation %s = %q survived the push", key, v)
			}

			body := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",` +
				`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + sha256Digest(nil) + `","size":0},` +
				`"layers":[],"annotations":{"` + key + `":"true"}}`)
			_, err = reg.PutManifest(ctx, "apps/web", "v2", "application/vnd.oci.image.manifest.v1+json", body)
			var invalid InvalidManifestError
			if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "signature annotations") {
				t.Fatalf("PutManifest = %v, want InvalidManifestError for the signature annotations", err)
			}
		})
	}
}

func TestRegistryPush_SignsWithTheNamedKey(t *testing.T) {
	reg, sdkKMS := newSigningTestRegistry(t)
	ctx := context.Background()
	const ref = "apps/web:v2"

	if err := reg.Push(ctx, ref, signTestImage(nil, []byte("layer")), PushOptions{SignImage: true, SigningKeyID: "web-sign"}); err != nil {
		t.Fatalf("Push: %v", err)
	}
	stored, err := reg.storage.GetManifest(ctx, ref)
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	if got := stored.Annotations[ManifestAnnotationSigningKeyID]; got != "web-sign" {
		t.Fatalf("signing key ID = %q, want web-sign", got)
	}
	if !manifestSignatureVerifies(t, sdkKMS, ref, stored) {
		t.Fatal("signature does not verify under web-sign")
	}
}

func TestRegistryPush_StripsForgedSignatureAnnotations(t *testing.T) {
	forged := func() map[string]string {
		return map[string]string{
			ManifestAnnotationSigned:             "true",
			ManifestAnnotationSigningKeyID:       "registry-default",
			ManifestAnnotationSignatureAlgorithm: SignatureAlgorithmECDSAP256SHA256,
			ManifestAnnotationSignature:          base64.StdEncoding.EncodeToString([]byte("forged")),
			"org.example.owner":                  "web-team",
		}
	}

	t.Run("unsigned push stores no signature", func(t *testing.T) {
		reg, _ := newSigningTestRegistry(t)
		ctx := context.Background()
		if err := reg.Push(ctx, "apps/web:v1", signTestImage(forged(), []byte("layer")), PushOptions{}); err != nil {
			t.Fatalf("Push: %v", err)
		}
		stored, err := reg.storage.GetManifest(ctx, "apps/web:v1")
		if err != nil {
			t.Fatalf("GetManifest: %v", err)
		}
		for k := range signatureAnnotations {
			if v, ok := stored.Annotations[k]; ok {
				t.Errorf("forged annotation %s = %q survived an unsigned push", k, v)
			}
		}
		if got := stored.Annotations["org.example.owner"]; got != "web-team" {
			t.Errorf("caller annotation = %q, want web-team", got)
		}
	})

	t.Run("signed push replaces the forged signature", func(t *testing.T) {
		reg, sdkKMS := newSigningTestRegistry(t)
		ctx := context.Background()
		if err := reg.Push(ctx, "apps/web:v1", signTestImage(forged(), []byte("layer")), PushOptions{SignImage: true}); err != nil {
			t.Fatalf("Push: %v", err)
		}
		stored, err := reg.storage.GetManifest(ctx, "apps/web:v1")
		if err != nil {
			t.Fatalf("GetManifest: %v", err)
		}
		if stored.Annotations[ManifestAnnotationSignature] == forged()[ManifestAnnotationSignature] {
			t.Fatal("the forged signature was stored")
		}
		if !manifestSignatureVerifies(t, sdkKMS, "apps/web:v1", stored) {
			t.Fatal("the registry's signature does not verify")
		}
	})
}

// failingSigner is a SigningKMSClient whose KMS refuses every signature.
type failingSigner struct{}

var errSignerDown = errors.New("kms unavailable")

func (failingSigner) Sign(context.Context, string, []byte) ([]byte, string, error) {
	return nil, "", errSignerDown
}

func TestRegistryPush_SigningFailureStoresNothing(t *testing.T) {
	storage, err := NewQuicBaaSStorage(newMockStorageClient())
	if err != nil {
		t.Fatalf("NewQuicBaaSStorage: %v", err)
	}
	reg, err := NewRegistry(validTestConfig(), testLogger(), WithStorage(storage), WithSigner(failingSigner{}))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	ctx := context.Background()
	img := signTestImage(nil, []byte("layer"))

	err = reg.Push(ctx, "apps/web:v1", img, PushOptions{SignImage: true, SigningKeyID: "web-sign"})
	var signErr ManifestSigningFailedError
	if !errors.As(err, &signErr) {
		t.Fatalf("Push error = %v, want ManifestSigningFailedError", err)
	}
	if signErr.KeyID != "web-sign" || !errors.Is(err, errSignerDown) {
		t.Errorf("ManifestSigningFailedError = %+v, want key web-sign wrapping the KMS error", signErr)
	}
	if _, err := reg.storage.GetManifest(ctx, "apps/web:v1"); err == nil {
		t.Error("a manifest was stored for a push whose signing failed")
	}
	if _, err := reg.storage.GetBlob(ctx, img.Layers[0].Digest); err == nil {
		t.Error("a layer was stored for a push whose signing failed")
	}
}

// A push that names a key the SDK KMS does not hold is refused with the
// typed error; the registry never creates the key and stores nothing.
func TestRegistryPush_MissingSigningKeyIsRefused(t *testing.T) {
	reg, sdkKMS := newSigningTestRegistry(t)
	ctx := context.Background()
	img := signTestImage(nil, []byte("layer"))

	err := reg.Push(ctx, "apps/web:v1", img, PushOptions{SignImage: true, SigningKeyID: "no-such-key"})
	var unavailable SigningKeyUnavailableError
	if !errors.As(err, &unavailable) || unavailable.KeyID != "no-such-key" {
		t.Fatalf("Push error = %v, want SigningKeyUnavailableError for no-such-key", err)
	}
	if !errors.As(err, &ManifestSigningFailedError{}) {
		t.Errorf("Push error = %v, want it wrapped in ManifestSigningFailedError", err)
	}
	if sdkKMS.generated != 0 {
		t.Errorf("a signed push created %d KMS keys, want none", sdkKMS.generated)
	}
	if _, ok := sdkKMS.keys["no-such-key"]; ok {
		t.Error("the missing signing key now exists in the KMS")
	}
	if _, err := reg.storage.GetManifest(ctx, "apps/web:v1"); err == nil {
		t.Error("a manifest was stored for a push whose signing key is missing")
	}
}

func TestRegistryPush_SignWithoutSignerIsRefused(t *testing.T) {
	reg := newTestRegistry(t)
	err := reg.Push(context.Background(), "apps/web:v1", signTestImage(nil, []byte("layer")), PushOptions{SignImage: true})
	if !errors.As(err, &SigningNotConfiguredError{}) {
		t.Fatalf("Push error = %v, want SigningNotConfiguredError", err)
	}
}

func TestManifestSigningPayload(t *testing.T) {
	base := func() *ImageManifest {
		return signTestImage(map[string]string{"org.example.owner": "web-team"}, []byte("layer")).Manifest
	}
	want, err := manifestSigningPayload("apps/web:v1", base())
	if err != nil {
		t.Fatalf("manifestSigningPayload: %v", err)
	}

	t.Run("ignores timestamps and signature annotations", func(t *testing.T) {
		m := base()
		m.CreatedAt = time.Now()
		m.UpdatedAt = time.Now()
		m.Annotations[ManifestAnnotationSigned] = "true"
		m.Annotations[ManifestAnnotationSignature] = "c2ln"
		got, err := manifestSigningPayload("apps/web:v1", m)
		if err != nil {
			t.Fatalf("manifestSigningPayload: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("payload changed with timestamps or signature annotations:\n got %s\nwant %s", got, want)
		}
	})

	t.Run("the tag and digest of one repository sign alike", func(t *testing.T) {
		for _, ref := range []string{"apps/web:v2", "apps/web@" + sha256Digest([]byte("x")), "apps/web:" + sha256Digest([]byte("x"))} {
			got, err := manifestSigningPayload(ref, base())
			if err != nil {
				t.Fatalf("manifestSigningPayload(%q): %v", ref, err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("payload for %q differs from apps/web:v1's", ref)
			}
		}
	})

	t.Run("binds the repository and the other annotations", func(t *testing.T) {
		for _, ref := range []string{"apps/api:v1", "apps/api@" + sha256Digest([]byte("x")), "host:5000/apps/web:v1"} {
			other, err := manifestSigningPayload(ref, base())
			if err != nil {
				t.Fatalf("manifestSigningPayload(%q): %v", ref, err)
			}
			if bytes.Equal(other, want) {
				t.Errorf("payload for %q does not bind the repository", ref)
			}
		}
		m := base()
		m.Annotations["org.example.owner"] = "attacker"
		changed, err := manifestSigningPayload("apps/web:v1", m)
		if err != nil {
			t.Fatalf("manifestSigningPayload: %v", err)
		}
		if bytes.Equal(changed, want) {
			t.Error("payload does not cover caller annotations")
		}
	})
}

func TestWithoutSignatureAnnotations(t *testing.T) {
	if got := withoutSignatureAnnotations(nil); got != nil {
		t.Errorf("withoutSignatureAnnotations(nil) = %v, want nil", got)
	}
	onlySignature := map[string]string{ManifestAnnotationSigned: "true", ManifestAnnotationSignature: "c2ln"}
	if got := withoutSignatureAnnotations(onlySignature); got != nil {
		t.Errorf("only signature annotations: got %v, want nil", got)
	}
	const title = "org.opencontainers.image.title"
	in := map[string]string{ManifestAnnotationSigningKeyID: "k", title: "web"}
	got := withoutSignatureAnnotations(in)
	if len(got) != 1 || got[title] != "web" {
		t.Errorf("mixed annotations: got %v, want only the title annotation", got)
	}
	if _, ok := in[ManifestAnnotationSigningKeyID]; !ok {
		t.Error("withoutSignatureAnnotations modified its input")
	}
}

// ecdsaTestVerifier checks manifest signatures against the fake KMS's
// public keys.
type ecdsaTestVerifier struct {
	t      *testing.T
	sdkKMS *fakeSDKKMS
}

func (v ecdsaTestVerifier) Verify(_ context.Context, keyID, _ string, digest, signature []byte) error {
	if !ecdsa.VerifyASN1(v.sdkKMS.publicKey(v.t, keyID), digest, signature) {
		return errors.New("ecdsa signature does not verify")
	}
	return nil
}

func TestRegistryPull_VerifySignature(t *testing.T) {
	ctx := context.Background()
	const ref = "apps/web:v1"

	newVerifyingRegistry := func(t *testing.T) (*Registry, *fakeSDKKMS) {
		t.Helper()
		reg, sdkKMS := newSigningTestRegistry(t)
		WithVerifier(ecdsaTestVerifier{t: t, sdkKMS: sdkKMS})(reg)
		return reg, sdkKMS
	}
	assertVerifyFailed := func(t *testing.T, err error) {
		t.Helper()
		var target SignatureVerificationFailedError
		if !errors.As(err, &target) {
			t.Fatalf("Pull error = %v, want SignatureVerificationFailedError", err)
		}
	}

	t.Run("signed and untouched", func(t *testing.T) {
		reg, _ := newVerifyingRegistry(t)
		if err := reg.Push(ctx, ref, signTestImage(nil, []byte("layer-one")), PushOptions{SignImage: true}); err != nil {
			t.Fatalf("Push: %v", err)
		}
		img, err := reg.Pull(ctx, ref, PullOptions{VerifySignature: true})
		if err != nil {
			t.Fatalf("Pull: %v", err)
		}
		if !bytes.Equal(img.Layers[0].Content, []byte("layer-one")) {
			t.Fatalf("pulled layer = %q", img.Layers[0].Content)
		}
	})

	t.Run("annotation changed in storage", func(t *testing.T) {
		reg, _ := newVerifyingRegistry(t)
		if err := reg.Push(ctx, ref, signTestImage(map[string]string{"team": "web"}, []byte("layer-one")), PushOptions{SignImage: true}); err != nil {
			t.Fatalf("Push: %v", err)
		}
		m, err := reg.storage.GetManifest(ctx, ref)
		if err != nil {
			t.Fatalf("GetManifest: %v", err)
		}
		m.Annotations["team"] = "attacker"
		if err := reg.storage.StoreManifest(ctx, ref, m); err != nil {
			t.Fatalf("StoreManifest: %v", err)
		}
		_, err = reg.Pull(ctx, ref, PullOptions{VerifySignature: true})
		assertVerifyFailed(t, err)
	})

	t.Run("unsigned manifest", func(t *testing.T) {
		reg, _ := newVerifyingRegistry(t)
		if err := reg.Push(ctx, ref, signTestImage(nil, []byte("layer-one")), PushOptions{}); err != nil {
			t.Fatalf("Push: %v", err)
		}
		_, err := reg.Pull(ctx, ref, PullOptions{VerifySignature: true})
		assertVerifyFailed(t, err)
	})

	t.Run("no verifier configured", func(t *testing.T) {
		reg, _ := newSigningTestRegistry(t)
		if err := reg.Push(ctx, ref, signTestImage(nil, []byte("layer-one")), PushOptions{SignImage: true}); err != nil {
			t.Fatalf("Push: %v", err)
		}
		_, err := reg.Pull(ctx, ref, PullOptions{VerifySignature: true})
		assertVerifyFailed(t, err)
	})
}

func TestRegistryPull_RequiresTheExpectedSigningKey(t *testing.T) {
	ctx := context.Background()
	reg, sdkKMS := newSigningTestRegistry(t)
	sdkKMS.addECDSAKey(t, "other-key", elliptic.P256(), kms.AlgorithmECDSAP256)
	WithVerifier(ecdsaTestVerifier{t: t, sdkKMS: sdkKMS})(reg)

	const otherRef = "apps/web:other"
	if err := reg.Push(ctx, otherRef, signTestImage(nil, []byte("layer-one")), PushOptions{SignImage: true, SigningKeyID: "other-key"}); err != nil {
		t.Fatalf("Push signed with other-key: %v", err)
	}
	_, err := reg.Pull(ctx, otherRef, PullOptions{VerifySignature: true})
	var target SignatureVerificationFailedError
	if !errors.As(err, &target) {
		t.Fatalf("Pull with the default key = %v, want SignatureVerificationFailedError", err)
	}
	img, err := reg.Pull(ctx, otherRef, PullOptions{VerifySignature: true, SigningKeyID: "other-key"})
	if err != nil {
		t.Fatalf("Pull with SigningKeyID other-key: %v", err)
	}
	if !bytes.Equal(img.Layers[0].Content, []byte("layer-one")) {
		t.Fatalf("pulled layer = %q", img.Layers[0].Content)
	}

	const defaultRef = "apps/web:default"
	if err := reg.Push(ctx, defaultRef, signTestImage(nil, []byte("layer-two")), PushOptions{SignImage: true}); err != nil {
		t.Fatalf("Push signed with the default key: %v", err)
	}
	if _, err := reg.Pull(ctx, defaultRef, PullOptions{VerifySignature: true}); err != nil {
		t.Fatalf("Pull of a default-key image with default options: %v", err)
	}
}

// A manifest signed on a push by tag verifies when pulled by its digest,
// and its signature does not verify once moved to another repository.
func TestRegistryPull_SignedTagPushVerifiesByDigest(t *testing.T) {
	ctx := context.Background()
	reg, sdkKMS := newSigningTestRegistry(t)
	WithVerifier(ecdsaTestVerifier{t: t, sdkKMS: sdkKMS})(reg)

	if err := reg.Push(ctx, "apps/web:v1", signTestImage(nil, []byte("layer-one")), PushOptions{SignImage: true}); err != nil {
		t.Fatalf("Push: %v", err)
	}
	stored, err := reg.storage.GetManifest(ctx, "apps/web:v1")
	if err != nil {
		t.Fatalf("GetManifest: %v", err)
	}
	for _, ref := range []string{"apps/web:v1", "apps/web@" + stored.ContentDigest} {
		img, err := reg.Pull(ctx, ref, PullOptions{VerifySignature: true})
		if err != nil {
			t.Fatalf("Pull(%q) with VerifySignature: %v", ref, err)
		}
		if !bytes.Equal(img.Layers[0].Content, []byte("layer-one")) {
			t.Fatalf("Pull(%q) layer = %q", ref, img.Layers[0].Content)
		}
	}

	// The same signed record published under another repository does
	// not verify there.
	moved := *stored
	moved.Reference = "apps/other:v1"
	if err := reg.storage.StoreManifest(ctx, moved.Reference, &moved); err != nil {
		t.Fatalf("StoreManifest: %v", err)
	}
	_, err = reg.Pull(ctx, "apps/other:v1", PullOptions{VerifySignature: true})
	if !errors.As(err, &SignatureVerificationFailedError{}) {
		t.Fatalf("Pull of the moved manifest = %v, want SignatureVerificationFailedError", err)
	}
}

func TestPutManifest_RefusesSignatureAnnotations(t *testing.T) {
	ctx := context.Background()
	reg, _ := newSigningTestRegistry(t)
	zero := "sha256:" + hex.EncodeToString(func() []byte { s := sha256.Sum256(nil); return s[:] }())
	body := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json",` +
		`"config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"` + zero + `","size":0},` +
		`"layers":[],` +
		`"annotations":{"` + ManifestAnnotationSigned + `":"true","` + ManifestAnnotationSigningKeyID + `":"attacker-key"}}`)
	_, err := reg.PutManifest(ctx, "apps/web", "v1", "application/vnd.oci.image.manifest.v1+json", body)
	var invalid InvalidManifestError
	if !errors.As(err, &invalid) {
		t.Fatalf("PutManifest = %v, want InvalidManifestError", err)
	}
	if _, _, err := reg.GetManifest(ctx, "apps/web", "v1"); err == nil {
		t.Fatal("GetManifest found a manifest the refused PUT should not have stored")
	}
	if _, _, err := reg.GetManifest(ctx, "apps/web", sha256Digest(body)); err == nil {
		t.Fatal("GetManifest by digest found a manifest the refused PUT should not have stored")
	}
}
