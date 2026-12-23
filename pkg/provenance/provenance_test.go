package provenance

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/provenance/provenancetest"
)

func testSigner(t *testing.T) (*ecdsa.PrivateKey, []*x509.Certificate) {
	t.Helper()
	// local-keygen-ok: stands in for a go-xkms image-signing key.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "factory"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return key, []*x509.Certificate{cert}
}

func testPredicate() *SLSAProvenance {
	return &SLSAProvenance{
		BuildDefinition: BuildDefinition{
			BuildType:          BuildTypeSoftwareFactory,
			ExternalParameters: map[string]any{"source": "git+https://example.com/app@refs/heads/main"},
		},
		RunDetails: RunDetails{Builder: Builder{ID: "https://example.com/factory"}},
	}
}

func TestPAE(t *testing.T) {
	// The DSSE v1 specification's example.
	if got := string(PAE("http://example.com/HelloWorld", []byte("hello world"))); got != "DSSEv1 29 http://example.com/HelloWorld 11 hello world" {
		t.Fatalf("PAE = %q", got)
	}
}

func TestSignAndStatement(t *testing.T) {
	key, chain := testSigner(t)
	const image = "sha256:" + "ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12"
	stmt, err := NewImageStatement("registry.example.com/app", image, testPredicate())
	if err != nil {
		t.Fatal(err)
	}
	signed, err := Sign(stmt, key, chain)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(signed.Envelope.PAE())
	if !ecdsa.VerifyASN1(&key.PublicKey, digest[:], signed.Envelope.Signatures[0].Sig) {
		t.Fatal("the signature must cover the SHA-256 of the PAE")
	}
	got, err := signed.Statement()
	if err != nil {
		t.Fatal(err)
	}
	if !got.Covers(image) || got.Covers("sha256:"+strings.Repeat("0", 64)) {
		t.Fatal("the statement must cover exactly its subject")
	}
	if pred, err := got.SLSA(); err != nil || pred.RunDetails.Builder.ID != "https://example.com/factory" {
		t.Fatalf("SLSA predicate: %+v, %v", pred, err)
	}

	signed.Envelope.PayloadType = "text/plain"
	if _, err := signed.Statement(); err == nil {
		t.Fatal("a non in-toto payload must be refused")
	}
	if _, err := Sign(stmt, key, nil); err == nil {
		t.Fatal("signing needs the signer chain")
	}
	if _, err := NewImageStatement("app", "nodigest", testPredicate()); err == nil {
		t.Fatal("a subject needs an <alg>:<hex> digest")
	}
	bad := *stmt
	bad.PredicateType = "https://slsa.dev/provenance/v0.2"
	if err := bad.Validate(); err == nil {
		t.Fatal("only SLSA v1 provenance is accepted")
	}
}

func TestRegistryPushAndFetch(t *testing.T) {
	fake := provenancetest.NewRegistry()
	srv := fake.Serve()
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	image := fake.AddImage("app")
	other := "sha256:" + strings.Repeat("e", 64)
	key, chain := testSigner(t)
	stmt, err := NewImageStatement("app", image, testPredicate())
	if err != nil {
		t.Fatal(err)
	}
	signed, err := Sign(stmt, key, chain)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if _, err := reg.Push(ctx, "team/app", other, signed); err == nil {
		t.Fatal("pushing a referrer of an image the registry lacks must fail")
	}
	ref, err := reg.Push(ctx, "team/app", image, signed)
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if !strings.HasPrefix(ref, "sha256:") {
		t.Fatalf("referrer digest %q", ref)
	}

	got, err := reg.Fetch(ctx, "team/app", image)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(got) != 1 || !bytes.Equal(got[0].Envelope.Payload, signed.Envelope.Payload) ||
		len(got[0].SignerChainPEM) != 1 || !bytes.Equal(got[0].SignerChainPEM[0], signed.SignerChainPEM[0]) {
		t.Fatalf("fetched %+v, want the pushed referrer", got)
	}
	if none, err := reg.Fetch(ctx, "team/app", other); err != nil || len(none) != 0 {
		t.Fatalf("another image has no referrers, got %d (%v)", len(none), err)
	}

	// A blob the registry altered no longer matches its digest.
	fake.TamperBlobs("payloadType")
	if _, err := reg.Fetch(ctx, "team/app", image); err == nil {
		t.Fatal("a tampered envelope blob must be refused")
	}

	var regErr *RegistryError
	missing := httptest.NewTLSServer(http.NotFoundHandler())
	defer missing.Close()
	broken, _ := NewRegistry(missing.URL, missing.Client())
	if _, err := broken.Fetch(ctx, "team/app", image); !errors.As(err, &regErr) {
		t.Fatalf("a registry error must be a RegistryError, got %v", err)
	}
	if _, err := NewRegistry("registry.example.com", nil); err == nil {
		t.Fatal("a relative registry URL must be refused")
	}
}

// A referrer that no longer decodes does not hide a valid one of the same
// image.
func TestFetch_SkipsMalformedReferrer(t *testing.T) {
	fake := provenancetest.NewRegistry()
	srv := fake.Serve()
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	image := fake.AddImage("app")
	key, chain := testSigner(t)
	stmt, err := NewImageStatement("app", image, testPredicate())
	if err != nil {
		t.Fatal(err)
	}
	valid, err := Sign(stmt, key, chain)
	if err != nil {
		t.Fatal(err)
	}
	const malformedType = "application/vnd.test.malformed+json"
	malformed, err := SignPayload(malformedType, []byte(`{"x":1}`), key, chain)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := reg.Push(ctx, "team/app", image, valid); err != nil {
		t.Fatalf("Push valid: %v", err)
	}
	if _, err := reg.Push(ctx, "team/app", image, malformed); err != nil {
		t.Fatalf("Push malformed: %v", err)
	}
	fake.TamperBlobs(malformedType)

	got, err := reg.Fetch(ctx, "team/app", image)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(got) != 1 || !bytes.Equal(got[0].Envelope.Payload, valid.Envelope.Payload) {
		t.Fatalf("fetched %d referrers, want only the valid one", len(got))
	}
}

// A valid referrer on the second page of a paginated referrers index is
// found by following the index's `Link: <...>; rel="next"` header.
func TestFetch_FollowsReferrersPagination(t *testing.T) {
	fake := provenancetest.NewRegistry()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/referrers/") && r.URL.Query().Get("page") == "" {
			q := r.URL.Query()
			q.Set("page", "2")
			w.Header().Set("Link", `<`+r.URL.Path+"?"+q.Encode()+`>; rel="next"`)
			w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
			_, _ = w.Write([]byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[]}`))
			return
		}
		fake.ServeHTTP(w, r)
	}))
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	image := fake.AddImage("app")
	key, chain := testSigner(t)
	stmt, err := NewImageStatement("app", image, testPredicate())
	if err != nil {
		t.Fatal(err)
	}
	signed, err := Sign(stmt, key, chain)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := reg.Push(ctx, "team/app", image, signed); err != nil {
		t.Fatalf("Push: %v", err)
	}
	got, err := reg.Fetch(ctx, "team/app", image)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(got) != 1 || !bytes.Equal(got[0].Envelope.Payload, signed.Envelope.Payload) {
		t.Fatalf("fetched %d referrers, want the one on page 2", len(got))
	}

	// A next link to another host is not followed.
	away := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Link", `<https://elsewhere.example/v2/x?page=2>; rel="next"`)
		_, _ = w.Write([]byte(`{"schemaVersion":2,"manifests":[]}`))
	}))
	defer away.Close()
	other, _ := NewRegistry(away.URL, away.Client())
	if _, err := other.Fetch(ctx, "team/app", image); err == nil {
		t.Fatal("a next link off the registry host must be refused")
	}
}

// SignPayload refuses a leaf certificate whose key is not the signer's.
func TestSignPayload_RefusesMismatchedLeaf(t *testing.T) {
	key, _ := testSigner(t)
	_, otherChain := testSigner(t)
	if _, err := SignPayload("application/vnd.test+json", []byte("{}"), key, otherChain); err == nil {
		t.Fatal("a leaf certificate of another key must be refused")
	}
}

// SignPayload refuses a nil chain entry with an error, not a panic.
func TestSignPayload_RefusesNilChainEntry(t *testing.T) {
	key, chain := testSigner(t)
	for name, c := range map[string][]*x509.Certificate{
		"nil leaf":         {nil},
		"nil intermediate": {chain[0], nil},
	} {
		if _, err := SignPayload("application/vnd.test+json", []byte("{}"), key, c); err == nil {
			t.Fatalf("%s: a nil chain entry must be refused", name)
		}
	}
}

func TestRepositoryOf(t *testing.T) {
	for image, want := range map[string]string{
		"registry.example.com/team/app@sha256:ab": "team/app",
		"localhost:5000/app:1.0":                  "app",
		"localhost/app":                           "app",
		"team/app:latest":                         "team/app",
		"alpine":                                  "alpine",
	} {
		if got := RepositoryOf(image); got != want {
			t.Errorf("RepositoryOf(%q) = %q, want %q", image, got, want)
		}
	}
}

var _ crypto.Signer = (*ecdsa.PrivateKey)(nil)
