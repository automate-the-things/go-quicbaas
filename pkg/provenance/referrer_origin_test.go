package provenance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/provenance/provenancetest"
)

const registrySecret = "Bearer registry-secret"

// credentialTransport adds the registry credential to every request, the
// way a caller's RoundTripper carries registry credentials.
type credentialTransport struct{ next http.RoundTripper }

func (c credentialTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", registrySecret)
	return c.next.RoundTrip(req)
}

func credentialClient(srv *httptest.Server) *http.Client {
	return &http.Client{Transport: credentialTransport{next: srv.Client().Transport}}
}

type seenRequest struct {
	method, path, query, auth string
}

// recorder records each request a server received, then hands it to next.
type recorder struct {
	mu   sync.Mutex
	seen []seenRequest
	next http.Handler
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	rec.mu.Lock()
	rec.seen = append(rec.seen, seenRequest{req.Method, req.URL.Path, req.URL.RawQuery, req.Header.Get("Authorization")})
	rec.mu.Unlock()
	if rec.next == nil {
		w.WriteHeader(http.StatusCreated)
		return
	}
	rec.next.ServeHTTP(w, req)
}

func (rec *recorder) requests() []seenRequest {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]seenRequest(nil), rec.seen...)
}

func (rec *recorder) blobPuts() []seenRequest {
	var out []seenRequest
	for _, s := range rec.requests() {
		if s.method == http.MethodPut && strings.Contains(s.path, "/blobs/") {
			out = append(out, s)
		}
	}
	return out
}

// uploadLocation answers every upload POST with 202 and location(req), and
// hands every other request to fake.
func uploadLocation(fake http.Handler, location func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/blobs/uploads/") {
			w.Header().Set("Location", location(req))
			w.WriteHeader(http.StatusAccepted)
			return
		}
		fake.ServeHTTP(w, req)
	})
}

func signedFor(t *testing.T, image string) *Signed {
	t.Helper()
	key, chain := testSigner(t)
	stmt, err := NewImageStatement("app", image, testPredicate())
	if err != nil {
		t.Fatal(err)
	}
	signed, err := Sign(stmt, key, chain)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestRegistryOrigin_SameHostLocationCarriesCredential(t *testing.T) {
	fake := provenancetest.NewRegistry()
	image := fake.AddImage("app")
	rec := &recorder{next: fake}
	srv := httptest.NewTLSServer(rec)
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, credentialClient(srv))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Push(context.Background(), "team/app", image, signedFor(t, image)); err != nil {
		t.Fatalf("Push: %v", err)
	}
	puts := rec.blobPuts()
	if len(puts) == 0 {
		t.Fatal("the registry recorded no blob PUT")
	}
	for _, p := range puts {
		if p.auth != registrySecret {
			t.Fatalf("blob PUT %s carried Authorization %q, want the registry credential", p.path, p.auth)
		}
	}
}

// A relative Location without a leading slash resolves under the upload URL
// the client POSTed to, and the PUT there carries the registry credential.
func TestRegistryOrigin_RelativeLocationResolvesUnderUploadURL(t *testing.T) {
	fake := provenancetest.NewRegistry()
	image := fake.AddImage("app")
	rec := &recorder{next: uploadLocation(fake, func(*http.Request) string { return "up-1" })}
	srv := httptest.NewTLSServer(rec)
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, credentialClient(srv))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Push(context.Background(), "team/app", image, signedFor(t, image)); err != nil {
		t.Fatalf("Push: %v", err)
	}
	puts := rec.blobPuts()
	if len(puts) == 0 {
		t.Fatal("the registry recorded no blob PUT")
	}
	for _, p := range puts {
		if p.path != "/v2/team/app/blobs/uploads/up-1" {
			t.Fatalf("blob PUT went to %s, want /v2/team/app/blobs/uploads/up-1", p.path)
		}
		if !strings.HasPrefix(p.query, "digest=") {
			t.Fatalf("blob PUT %s had query %q, want digest=...", p.path, p.query)
		}
		if p.auth != registrySecret {
			t.Fatalf("blob PUT %s carried Authorization %q, want the registry credential", p.path, p.auth)
		}
	}
}

func TestRegistryOrigin_CrossHostLocationRefused(t *testing.T) {
	other := &recorder{}
	otherSrv := httptest.NewTLSServer(other)
	defer otherSrv.Close()

	fake := provenancetest.NewRegistry()
	image := fake.AddImage("app")
	srv := httptest.NewTLSServer(uploadLocation(fake, func(*http.Request) string {
		return otherSrv.URL + "/v2/team/app/blobs/uploads/steal"
	}))
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, credentialClient(srv))
	if err != nil {
		t.Fatal(err)
	}
	_, err = reg.Push(context.Background(), "team/app", image, signedFor(t, image))
	if !errors.Is(err, ErrLeavesRegistry) {
		t.Fatalf("Push with a cross-host Location: got %v, want ErrLeavesRegistry", err)
	}
	if got := other.requests(); len(got) != 0 {
		t.Fatalf("the other host received %d requests, want none: %+v", len(got), got)
	}
}

func TestRegistryOrigin_HTTPSDowngradeLocationRefused(t *testing.T) {
	fake := provenancetest.NewRegistry()
	image := fake.AddImage("app")
	rec := &recorder{}
	srv := httptest.NewTLSServer(rec)
	defer srv.Close()
	rec.next = uploadLocation(fake, func(req *http.Request) string {
		return "http://" + req.Host + "/v2/team/app/blobs/uploads/plain"
	})
	reg, err := NewRegistry(srv.URL, credentialClient(srv))
	if err != nil {
		t.Fatal(err)
	}
	_, err = reg.Push(context.Background(), "team/app", image, signedFor(t, image))
	if !errors.Is(err, ErrLeavesRegistry) {
		t.Fatalf("Push with an http:// Location: got %v, want ErrLeavesRegistry", err)
	}
	if puts := rec.blobPuts(); len(puts) != 0 {
		t.Fatalf("the registry received blob PUTs after a downgrade Location: %+v", puts)
	}
}

// A redirect from the https registry to an http server is refused by the
// client's CheckRedirect before the redirected request is sent.
func TestRegistryOrigin_HTTPRedirectRefusedBeforeItIsSent(t *testing.T) {
	plain := &recorder{}
	plainSrv := httptest.NewServer(plain)
	defer plainSrv.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, plainSrv.URL+req.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	client := credentialClient(srv)
	reg, err := NewRegistry(srv.URL, client)
	if err != nil {
		t.Fatal(err)
	}
	_, err = reg.Fetch(context.Background(), "team/app", "sha256:"+strings.Repeat("a", 64))
	if !errors.Is(err, ErrLeavesRegistry) {
		t.Fatalf("Fetch redirected to http://: got %v, want ErrLeavesRegistry", err)
	}
	if got := plain.requests(); len(got) != 0 {
		t.Fatalf("the http server received %d requests, want none: %+v", len(got), got)
	}
	if client.CheckRedirect != nil {
		t.Fatal("NewRegistry modified the caller's client")
	}
}

// A caller CheckRedirect that rewrites a same-origin redirect to another
// origin is refused: the URL actually sent is checked after the callback.
func TestRegistryOrigin_CallbackRewriteToAnotherOriginRefused(t *testing.T) {
	other := &recorder{}
	otherSrv := httptest.NewTLSServer(other)
	defer otherSrv.Close()
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, srv.URL+"/moved"+req.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	client := credentialClient(srv)
	client.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		req.URL.Host = otherSrv.Listener.Addr().String()
		return nil
	}
	reg, err := NewRegistry(srv.URL, client)
	if err != nil {
		t.Fatal(err)
	}
	_, err = reg.Fetch(context.Background(), "team/app", "sha256:"+strings.Repeat("a", 64))
	if !errors.Is(err, ErrLeavesRegistry) {
		t.Fatalf("Fetch with a callback that rewrites the origin: got %v, want ErrLeavesRegistry", err)
	}
	if got := other.requests(); len(got) != 0 {
		t.Fatalf("the other origin received %d requests, want none: %+v", len(got), got)
	}
}

// A refused redirect names neither the redirect target nor the configured
// base URL, and neither does a refused base URL.
func TestRegistryOrigin_NoURLInErrorOfARefusedRedirect(t *testing.T) {
	plain := &recorder{}
	plainSrv := httptest.NewServer(plain)
	defer plainSrv.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, plainSrv.URL+req.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, credentialClient(srv))
	if err != nil {
		t.Fatal(err)
	}
	_, err = reg.Fetch(context.Background(), "team/app", "sha256:"+strings.Repeat("a", 64))
	if !errors.Is(err, ErrLeavesRegistry) {
		t.Fatalf("Fetch redirected to http://: got %v, want ErrLeavesRegistry", err)
	}
	for _, leaked := range []string{plainSrv.Listener.Addr().String(), srv.Listener.Addr().String()} {
		if strings.Contains(err.Error(), leaked) {
			t.Fatalf("error %q names the URL %s", err, leaked)
		}
	}
	_, err = NewRegistry("http://registry.invalid.test:5000/v2", nil)
	if !errors.Is(err, ErrInvalidConfig) || strings.Contains(err.Error(), "registry.invalid.test") {
		t.Fatalf("NewRegistry(http) = %v, want ErrInvalidConfig that does not name the URL", err)
	}
}


// A redirect whose Location does not parse is refused with an error that does
// not quote the header, which may carry a signed query string or credentials.
func TestRegistryOrigin_MalformedRedirectKeepsLocationOutOfError(t *testing.T) {
	const marker = "SENSITIVE-MARKER-3726"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://user:"+marker+"@registry.invalid.test/%zz?sig="+marker)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, credentialClient(srv))
	if err != nil {
		t.Fatal(err)
	}
	_, err = reg.Fetch(context.Background(), "team/app", "sha256:"+strings.Repeat("a", 64))
	if !errors.Is(err, errMalformedRedirect) {
		t.Fatalf("Fetch with a malformed Location: got %v, want errMalformedRedirect", err)
	}
	if strings.Contains(err.Error(), marker) {
		t.Fatalf("error %q quotes the Location header", err)
	}
}

func TestRegistryOrigin_FetchRedirect(t *testing.T) {
	other := &recorder{}
	otherSrv := httptest.NewTLSServer(other)
	defer otherSrv.Close()

	fake := provenancetest.NewRegistry()
	image := fake.AddImage("app")
	var mu sync.Mutex
	redirectTo := ""
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		target := redirectTo
		mu.Unlock()
		if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/blobs/") && req.URL.Query().Get("hop") == "" && target != "" {
			http.Redirect(w, req, target+req.URL.Path+"?hop=1", http.StatusTemporaryRedirect)
			return
		}
		fake.ServeHTTP(w, req)
	}))
	defer srv.Close()
	reg, err := NewRegistry(srv.URL, credentialClient(srv))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := reg.Push(ctx, "team/app", image, signedFor(t, image)); err != nil {
		t.Fatalf("Push: %v", err)
	}

	// A same-origin 307 is followed.
	mu.Lock()
	redirectTo = srv.URL
	mu.Unlock()
	got, err := reg.Fetch(ctx, "team/app", image)
	if err != nil || len(got) != 1 {
		t.Fatalf("Fetch through a same-origin redirect: %d referrers, %v", len(got), err)
	}

	// A 307 to another host is refused before any request reaches it.
	mu.Lock()
	redirectTo = otherSrv.URL
	mu.Unlock()
	_, err = reg.Fetch(ctx, "team/app", image)
	if !errors.Is(err, ErrLeavesRegistry) {
		t.Fatalf("Fetch through a cross-host redirect: got %v, want ErrLeavesRegistry", err)
	}
	if got := other.requests(); len(got) != 0 {
		t.Fatalf("the other host received %d requests, want none: %+v", len(got), got)
	}
}

func TestNewRegistry_LeavesCallerClientUnchanged(t *testing.T) {
	client := &http.Client{}
	if _, err := NewRegistry("https://registry.example.com", client); err != nil {
		t.Fatal(err)
	}
	if client.CheckRedirect != nil {
		t.Fatal("NewRegistry must not set the caller's CheckRedirect")
	}
	if _, err := NewRegistry("https://registry.example.com", nil); err != nil {
		t.Fatal(err)
	}
	if http.DefaultClient.CheckRedirect != nil {
		t.Fatal("NewRegistry must not set http.DefaultClient's CheckRedirect")
	}
}

// The registry client carries credentials on every request, so it refuses
// any base URL that is not absolute https.
func TestNewRegistry_RefusesANonHTTPSBaseURL(t *testing.T) {
	for _, u := range []string{"http://registry.example.com", "HTTP://registry.example.com", "http://user:secret@127.0.0.1:5000", "ftp://registry.example.com", "registry.example.com", "https://", "https://:443", "https://:5000/v2", "://bad"} {
		_, err := NewRegistry(u, nil)
		if !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("NewRegistry(%q) = %v, want ErrInvalidConfig", u, err)
			continue
		}
		if strings.Contains(err.Error(), "secret") {
			t.Errorf("NewRegistry(%q) error %q shows the URL's password", u, err)
		}
	}
}

func TestNewRegistry_AcceptsAnHTTPSBaseURL(t *testing.T) {
	for _, u := range []string{"https://registry.example.com", "https://registry.example.com/", "https://127.0.0.1:5000"} {
		if _, err := NewRegistry(u, nil); err != nil {
			t.Errorf("NewRegistry(%q) = %v, want accepted", u, err)
		}
	}
}
