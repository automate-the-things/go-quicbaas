package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// memSecretStore is an in-memory grants.SecretStore. fallback, when set, is
// the bundle answered for any path nothing was stored at.
type memSecretStore struct {
	mu       sync.Mutex
	data     map[string]map[string][]byte
	fallback []byte
}

var errSecretNotFound = errors.New("secret not found")

func (s *memSecretStore) Store(_ context.Context, path string, data map[string][]byte, _ map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = map[string]map[string][]byte{}
	}
	s.data[path] = data
	return nil
}

func (s *memSecretStore) Get(_ context.Context, path string) (map[string][]byte, map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d, ok := s.data[path]; ok {
		return d, nil, nil
	}
	if s.fallback != nil {
		return map[string][]byte{"data": s.fallback}, nil, nil
	}
	return nil, nil, errSecretNotFound
}

func (s *memSecretStore) Destroy(_ context.Context, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, path)
	return nil
}

func (s *memSecretStore) List(_ context.Context, prefix string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for p := range s.data {
		if strings.HasPrefix(p, prefix) {
			out = append(out, p)
		}
	}
	return out, nil
}

// selfSignedBundle is a certificate-then-key PEM bundle, standing for the
// credentials the grants stored in launcher tests that do not exercise them.
func selfSignedBundle(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "launcher test"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	out := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return append(out, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
}

// testLauncher is a launcher on testServiceNode whose identity store answers
// a placeholder bundle for every service.
func testLauncher(t *testing.T, engine serviceContainers) *containerLauncher {
	t.Helper()
	store := &memSecretStore{fallback: selfSignedBundle(t)}
	return &containerLauncher{
		node:           testServiceNode,
		engine:         engine,
		credentials:    func() grants.SecretStore { return store },
		credentialRoot: t.TempDir(),
	}
}

func identityTestService(m serviceplane.Manifest) *serviceplane.Service {
	m.Tenant, m.Name = "acme", "web"
	m.Containers = []serviceplane.Container{{Name: "web", Image: serviceplane.Image{Reference: "registry.example/web", Digest: "sha256:abcd"}}}
	m.Resources.MilliCPU = 250
	m.Policy = serviceplane.PolicyRefs{Sandbox: "default", Mount: "rw-root", Network: "egress-allow"}
	return &serviceplane.Service{Tenant: m.Tenant, Name: m.Name, Manifest: m}
}

// The launched instance receives the SVID and TLS leaf its grants issued,
// read-only, and authenticates a secrets read with that SVID alone: the
// endpoint below derives the caller from the verified client chain, with no
// principal placed in any context on the workload's behalf.
func TestContainerLauncher_WorkloadIdentityAuthenticatesSecretsRead(t *testing.T) {
	ctx := context.Background()
	const trustDomain = "quicbaas.test"
	ca := xkmsca.New(t, "workload identity "+t.Name())
	store := &memSecretStore{}
	svc := identityTestService(serviceplane.Manifest{})
	m := &svc.Manifest
	if _, err := (&grants.Identity{CA: ca, Secrets: store, TrustDomain: trustDomain}).Grant(ctx, m, ""); err != nil {
		t.Fatalf("identity grant: %v", err)
	}
	if _, err := (&grants.Certificate{ACME: testGrantACME{ca: ca}, CA: ca, Secrets: store, Domain: "svc." + trustDomain}).Grant(ctx, m, ""); err != nil {
		t.Fatalf("certificate grant: %v", err)
	}
	secretPath := "tenant/acme/" + grants.SecretPrefix(m) + "db-password"
	if err := store.Store(ctx, secretPath, map[string][]byte{"data": []byte("s3cret")}, nil); err != nil {
		t.Fatal(err)
	}

	fake := &fakeServiceContainers{}
	root := t.TempDir()
	l := &containerLauncher{node: testServiceNode, engine: fake, credentials: func() grants.SecretStore { return store }, credentialRoot: root}
	if err := l.Launch(ctx, svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(fake.runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(fake.runs))
	}
	spec := fake.runs[0]
	var source string
	for _, mnt := range spec.Mounts {
		if mnt.Target == serviceIdentityMount {
			if !mnt.ReadOnly {
				t.Fatal("the identity mount is writable")
			}
			source = mnt.Source
		}
	}
	if source == "" {
		t.Fatalf("no identity mount in %+v", spec.Mounts)
	}
	if spec.Env[serviceEnvSVID] != serviceIdentityMount+"/svid.pem" || spec.Env[serviceEnvTLS] != serviceIdentityMount+"/tls.pem" {
		t.Fatalf("identity env = %v", spec.Env)
	}
	for _, f := range []string{"svid.pem", "tls.pem"} {
		info, err := os.Stat(filepath.Join(source, f))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o400 {
			t.Fatalf("%s mode %o, want 0400", f, perm)
		}
	}
	if _, err := tls.LoadX509KeyPair(filepath.Join(source, "tls.pem"), filepath.Join(source, "tls.pem")); err != nil {
		t.Fatalf("the delivered TLS leaf does not load: %v", err)
	}
	svid, err := tls.LoadX509KeyPair(filepath.Join(source, "svid.pem"), filepath.Join(source, "svid.pem"))
	if err != nil {
		t.Fatalf("the delivered SVID does not load: %v", err)
	}

	caCert, err := ca.CACertificate()
	if err != nil {
		t.Fatal(err)
	}
	clientCAs := x509.NewCertPool()
	clientCAs.AddCert(caCert)
	want := grants.SPIFFEID(trustDomain, m)
	api := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		leaf := r.TLS.VerifiedChains[0][0]
		if len(leaf.URIs) != 1 || leaf.URIs[0].String() != want {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		data, _, err := store.Get(r.Context(), secretPath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		_, _ = w.Write(data["data"])
	}))
	api.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clientCAs, MinVersion: tls.VersionTLS13}
	api.StartTLS()
	t.Cleanup(api.Close)

	read := func(certs []tls.Certificate) (string, error) {
		client := api.Client()
		tr := client.Transport.(*http.Transport).Clone()
		tr.TLSClientConfig.Certificates = certs
		client.Transport = tr
		resp, err := client.Get(api.URL + "/v1/secrets/db-password")
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return "", errors.New(resp.Status)
		}
		return string(body), nil
	}
	got, err := read([]tls.Certificate{svid})
	if err != nil {
		t.Fatalf("secrets read with the delivered SVID: %v", err)
	}
	if got != "s3cret" {
		t.Fatalf("secret = %q", got)
	}
	if _, err := read(nil); err == nil {
		t.Fatal("a secrets read without the delivered SVID succeeded")
	}

	if err := l.Halt(ctx, svc); err != nil {
		t.Fatalf("Halt: %v", err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("halted instance credentials remain: %v", err)
	}
}

// Without the SVID and TLS leaf the grants store, the instance is not
// started at all: it never runs without its initial identity.
func TestContainerLauncher_InitialIdentityMissingRefusesLaunch(t *testing.T) {
	for name, l := range map[string]*containerLauncher{
		"no store":       {node: testServiceNode, credentialRoot: t.TempDir()},
		"nothing stored": {node: testServiceNode, credentials: func() grants.SecretStore { return &memSecretStore{} }, credentialRoot: t.TempDir()},
		"no directory":   {node: testServiceNode, credentials: func() grants.SecretStore { return &memSecretStore{fallback: selfSignedBundle(t)} }},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeServiceContainers{}
			l.engine = fake
			if err := l.Launch(context.Background(), identityTestService(serviceplane.Manifest{})); err == nil {
				t.Fatal("Launch without the initial identity succeeded")
			}
			if len(fake.runs) != 0 {
				t.Fatalf("an instance ran without its identity: %d runs", len(fake.runs))
			}
		})
	}
}

// TestContainerLauncher_RefreshRenewedCredentials checks that the renewed
// SVID and TLS leaf replace the files in the running instance's read-only
// credential mount, and that an instance placed on another node is refused
// without touching the local directory.
func TestContainerLauncher_RefreshRenewedCredentials(t *testing.T) {
	ctx := context.Background()
	const trustDomain = "quicbaas.test"
	ca := xkmsca.New(t, "refresh "+t.Name())
	store := &memSecretStore{}
	svc := identityTestService(serviceplane.Manifest{})
	m := &svc.Manifest
	grant := func() {
		t.Helper()
		if _, err := (&grants.Identity{CA: ca, Secrets: store, TrustDomain: trustDomain}).Grant(ctx, m, ""); err != nil {
			t.Fatalf("identity grant: %v", err)
		}
		if _, err := (&grants.Certificate{ACME: testGrantACME{ca: ca}, CA: ca, Secrets: store, Domain: "svc." + trustDomain}).Grant(ctx, m, ""); err != nil {
			t.Fatalf("certificate grant: %v", err)
		}
	}
	grant()

	fake := &fakeServiceContainers{}
	l := &containerLauncher{node: testServiceNode, engine: fake, credentials: func() grants.SecretStore { return store }, credentialRoot: t.TempDir()}
	if err := l.Launch(ctx, svc); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	dir := l.credentialDir(svc)
	read := func() map[string][]byte {
		t.Helper()
		out := map[string][]byte{}
		for _, f := range []string{"svid.pem", "tls.pem"} {
			data, err := os.ReadFile(filepath.Join(dir, f))
			if err != nil {
				t.Fatal(err)
			}
			out[f] = data
		}
		return out
	}
	before := read()

	grant()
	svid, leaf, err := grants.WorkloadCredentials(ctx, store, m)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(svid, before["svid.pem"]) || bytes.Equal(leaf, before["tls.pem"]) {
		t.Fatal("the second grant did not renew the credentials")
	}

	other := *svc
	other.Node = "another-node"
	var unreachable *ServiceNodeUnreachableError
	if err := l.Refresh(ctx, &other); !errors.As(err, &unreachable) {
		t.Fatalf("Refresh of another node's instance = %v, want ServiceNodeUnreachableError", err)
	}
	if got := read(); !bytes.Equal(got["svid.pem"], before["svid.pem"]) || !bytes.Equal(got["tls.pem"], before["tls.pem"]) {
		t.Fatal("a refused Refresh changed the credential files")
	}

	if err := l.Refresh(ctx, svc); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	got := read()
	if !bytes.Equal(got["svid.pem"], svid) || !bytes.Equal(got["tls.pem"], leaf) {
		t.Fatal("the renewed credentials did not land in the credential directory")
	}
	for _, f := range []string{"svid.pem", "tls.pem"} {
		info, err := os.Stat(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o400 {
			t.Fatalf("%s mode %o, want 0400", f, perm)
		}
	}
	if _, err := tls.LoadX509KeyPair(filepath.Join(dir, "svid.pem"), filepath.Join(dir, "svid.pem")); err != nil {
		t.Fatalf("the renewed SVID does not load: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("credential directory holds %d entries, want only svid.pem and tls.pem", len(entries))
	}

	if err := l.Halt(ctx, svc); err != nil {
		t.Fatalf("Halt: %v", err)
	}
	if err := l.Refresh(ctx, svc); err == nil {
		t.Fatal("Refresh of a halted instance succeeded")
	}
}
