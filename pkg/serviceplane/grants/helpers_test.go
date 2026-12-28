package grants

import (
	"context"
	"crypto/x509"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// stubSecrets answers fixed Get and Destroy results and records stores.
type stubSecrets struct {
	getErr     error
	destroyErr error
	data       map[string][]byte
	stored     []string
	destroyed  []string
}

func (s *stubSecrets) Store(_ context.Context, path string, _ map[string][]byte, _ map[string]string) error {
	s.stored = append(s.stored, path)
	return nil
}
func (s *stubSecrets) Get(context.Context, string) (map[string][]byte, map[string]string, error) {
	return s.data, nil, s.getErr
}
func (s *stubSecrets) Destroy(_ context.Context, path string) error {
	s.destroyed = append(s.destroyed, path)
	return s.destroyErr
}
func (s *stubSecrets) List(context.Context, string) ([]string, error) { return nil, nil }

// TestSecretHelpers_ErrorPaths covers secretPath for the system and a
// customer tenant, destroyAbsent and replaced on a missing, failing and held
// secret, and wrapNonNil.
func TestSecretHelpers_ErrorPaths(t *testing.T) {
	ctx := callertest.APIContext()
	if got := secretPath(&serviceplane.Manifest{Tenant: "acme"}, "svc/web"); got != "tenant/acme/svc/web" {
		t.Errorf("secretPath(acme) = %q", got)
	}
	if got := secretPath(&serviceplane.Manifest{Tenant: qrdbsdk.SystemTenantID}, "svc/web"); got != "svc/web" {
		t.Errorf("secretPath(system) = %q", got)
	}

	boom := errors.New("vault sealed")
	notFound := &qberrors.QBError{Code: qberrors.ErrNotFound}
	cases := []struct {
		name       string
		store      *stubSecrets
		wantErr    error
		restoreErr error
		wantStore  bool
	}{
		{name: "absent", store: &stubSecrets{getErr: notFound, destroyErr: notFound}},
		{name: "absent, destroy fails", store: &stubSecrets{getErr: notFound, destroyErr: boom}, restoreErr: boom},
		{name: "read fails", store: &stubSecrets{getErr: boom}, wantErr: boom},
		{name: "held", store: &stubSecrets{data: map[string][]byte{"k": []byte("v")}}, wantStore: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restore, err := replaced(ctx, tc.store, "svc/web")
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) || restore != nil {
					t.Fatalf("replaced = %v, %v; want %v", restore != nil, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("replaced: %v", err)
			}
			if err := restore(ctx); !errors.Is(err, tc.restoreErr) {
				t.Fatalf("restore = %v, want %v", err, tc.restoreErr)
			}
			if tc.wantStore != (len(tc.store.stored) == 1) {
				t.Fatalf("stored %v, want a store: %v", tc.store.stored, tc.wantStore)
			}
		})
	}

	if err := wrapNonNil("revoke", nil); err != nil {
		t.Errorf("wrapNonNil(nil) = %v", err)
	}
	if err := wrapNonNil("revoke", boom); !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "revoke: ") {
		t.Errorf("wrapNonNil = %v", err)
	}
}

// TestSVIDFresh covers a missing certificate, a missing serial, another
// serial, a fresh SVID and one in its last third.
func TestSVIDFresh(t *testing.T) {
	now := time.Now()
	cert := &x509.Certificate{SerialNumber: big.NewInt(255), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(2 * time.Hour)}
	cases := []struct {
		name string
		cert *x509.Certificate
		ref  string
		at   time.Time
		want bool
	}{
		{"no certificate", nil, "ff@i", now, false},
		{"no serial", &x509.Certificate{}, "ff@i", now, false},
		{"other serial", cert, "fe@i", now, false},
		{"fresh", cert, "ff@i", now, true},
		{"last third", cert, "ff@i", now.Add(90 * time.Minute), false},
	}
	for _, tc := range cases {
		if got := svidFresh(tc.cert, tc.ref, tc.at); got != tc.want {
			t.Errorf("%s: svidFresh = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestClock: a grant's own clock is used as given, and none is time.Now.
func TestClock(t *testing.T) {
	at := time.Unix(1_800_000_000, 0)
	if got := clock(func() time.Time { return at })(); !got.Equal(at) {
		t.Errorf("clock(now)() = %v, want %v", got, at)
	}
	before := time.Now()
	if got := clock(nil)(); got.Before(before) || got.After(time.Now()) {
		t.Errorf("clock(nil)() = %v, want the present, from %v", got, before)
	}
}

// TestRBACRevoke_RefusesAMalformedRef: a reference without role@principal is
// refused before any role store call.
func TestRBACRevoke_RefusesAMalformedRef(t *testing.T) {
	g := &RBAC{}
	var refErr *RefError
	if err := g.revoke(callertest.APIContext(), &serviceplane.Manifest{Tenant: "acme"}, "no-principal"); !errors.As(err, &refErr) {
		t.Fatalf("revoke = %v, want RefError", err)
	}
}
