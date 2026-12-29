package mount

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// hmacKey stands in for go-xkms: one key for every tenant.
type hmacKey []byte

func (k hmacKey) Sign(_ context.Context, _ string, payload []byte) (string, []byte, error) {
	m := hmac.New(sha256.New, k)
	m.Write(payload)
	return "test", m.Sum(nil), nil
}

func (k hmacKey) Verify(ctx context.Context, tenant, _ string, payload, sig []byte) error {
	_, want, _ := k.Sign(ctx, tenant, payload)
	if !hmac.Equal(want, sig) {
		return errors.New("mismatch")
	}
	return nil
}

func load(t *testing.T, spec string) (*policy.Engine, *policy.Loaded, error) {
	t.Helper()
	ctx := context.Background()
	key := hmacKey("mount-policy-test-key")
	e, err := policy.NewEngine(key, Evaluator{})
	if err != nil {
		t.Fatal(err)
	}
	sd, err := policy.Sign(ctx, key, policy.Document{
		Kind: policy.KindMount, Name: "mount", Tenant: "acme", Version: 1, Spec: json.RawMessage(spec),
	})
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, "acme", sd)
	return e, l, err
}

// roots makes three existing directories, a, b and c, and returns their
// resolved paths (a mount source must exist and resolve inside a root).
func roots(t *testing.T) (a, b, c string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dirs := make([]string, 3)
	for i, n := range []string{"a", "b", "c"} {
		dirs[i] = filepath.Join(base, n)
		if err := os.MkdirAll(filepath.Join(dirs[i], "src"), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	return dirs[0], dirs[1], dirs[2]
}

func specFor(t *testing.T, allowed ...string) string {
	t.Helper()
	if allowed == nil {
		allowed = []string{}
	}
	raw, err := json.Marshal(Spec{AllowedRoots: allowed})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestMountKindDecisions(t *testing.T) {
	a, b, c := roots(t)
	daemon := &orchestration.MountPolicy{AllowedRoots: []string{a, b}}
	mountOf := func(root string) []container.ContainerMount {
		return []container.ContainerMount{{Source: filepath.Join(root, "src"), Target: "/work", ReadOnly: true}}
	}
	cases := []struct {
		name   string
		spec   string
		req    Request
		allow  bool
		reason string
	}{
		{"root both list is allowed", specFor(t, a, c),
			Request{daemon, "acme", orchestration.MountFieldExtraMounts, mountOf(a)}, true, ""},
		{"daemon-only root denied once the document omits it", specFor(t, a, c),
			Request{daemon, "acme", orchestration.MountFieldExtraMounts, mountOf(b)}, false, "outside"},
		{"document-only root is never added", specFor(t, a, c),
			Request{daemon, "acme", orchestration.MountFieldExtraMounts, mountOf(c)}, false, "outside"},
		{"empty list keeps no operator roots", specFor(t),
			Request{daemon, "acme", orchestration.MountFieldExtraMounts, mountOf(a)}, false, "outside"},
		{"nil daemon policy denies", specFor(t, a),
			Request{nil, "acme", orchestration.MountFieldExtraMounts, mountOf(a)}, false, "no mount policy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, l, err := load(t, tc.spec)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			d, err := e.Evaluate(context.Background(), l, tc.req)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if d.Allow != tc.allow || !strings.Contains(d.Reason, tc.reason) || d.Kind != policy.KindMount {
				t.Errorf("decision = %+v, want allow=%v reason~%q", d, tc.allow, tc.reason)
			}
		})
	}
	if len(daemon.AllowedRoots) != 2 || daemon.AllowedRoots[0] != a || daemon.AllowedRoots[1] != b {
		t.Errorf("Evaluate changed the daemon's policy: %v", daemon.AllowedRoots)
	}
}

func TestMountKindRefusesBadSpec(t *testing.T) {
	for _, spec := range []string{`{}`, `{"allowed_roots":null}`, `{"allowed_roots":["relative/dir"]}`,
		`{"allowed_roots":[""]}`, `{"allowed_roots":["/srv/../etc"]}`, `{"allowed_roots":["/srv/"]}`, `[]`} {
		if _, _, err := load(t, spec); !errors.Is(err, policy.ErrInvalidSpec) {
			t.Errorf("spec %s: Load err = %v, want ErrInvalidSpec", spec, err)
		}
	}
	if _, _, err := load(t, `{"allowed_roots":[]}`); err != nil {
		t.Errorf("empty allowed_roots: Load err = %v, want nil", err)
	}
}

func TestMountKindRefusesWrongInput(t *testing.T) {
	e, l, err := load(t, `{"allowed_roots":["/srv"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Evaluate(context.Background(), l, "/srv"); err == nil {
		t.Error("Evaluate accepted a non-Request input")
	}
}
