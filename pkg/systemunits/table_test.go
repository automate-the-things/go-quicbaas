// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package systemunits

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// wantUnits is every go-quicbaas service outside the core, in start order.
var wantUnits = []string{"messaging", "orchestration", "sdlc", "agents", "scheduler", "cache", "objectstorage", "ociregistry"}

var testImage = serviceplane.Image{
	Reference:  "registry.quicbaas.internal/quicbaasd",
	Digest:     "sha256:" + strings.Repeat("ab", 32),
	Provenance: "slsa://registry.quicbaas.internal/quicbaasd/provenance",
}

// TestTable_ManifestsVerify: every unit of the system manifest carries a
// plugin manifest of ours in the system scope, its own sys- namespace and
// its own ext.<id> role, and its unit manifest signs and verifies through
// the service plane's keyring; a changed payload does not verify.
func TestTable_ManifestsVerify(t *testing.T) {
	units, err := Table()
	if err != nil {
		t.Fatalf("Table: %v", err)
	}
	var names []string
	for _, u := range units {
		names = append(names, u.Name)
	}
	if !slices.Equal(names, wantUnits) {
		t.Fatalf("units = %v, want %v", names, wantUnits)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyring := serviceplane.Keyring{"release": pub}
	roles := map[string]string{}
	for _, u := range units {
		t.Run(u.Name, func(t *testing.T) {
			if u.Namespace != "sys-"+u.Name || u.PluginID != "quicbaas."+u.Name || u.Role != "ext.quicbaas."+u.Name {
				t.Fatalf("unit = namespace %q, plugin %q, role %q", u.Namespace, u.PluginID, u.Role)
			}
			if u.Plugin.Scope != "system" || u.Plugin.APIVersion != PluginManifestAPIVersion {
				t.Fatalf("plugin manifest = scope %q, apiVersion %q", u.Plugin.Scope, u.Plugin.APIVersion)
			}
			if len(u.Permissions()) == 0 {
				t.Fatal("the unit has no grant")
			}
			if other, dup := roles[u.Role]; dup {
				t.Fatalf("role %q is held by %s and %s", u.Role, other, u.Name)
			}
			roles[u.Role] = u.Name

			m, err := u.Manifest(testImage)
			if err != nil {
				t.Fatalf("Manifest: %v", err)
			}
			if !qrdbsdk.IsSystemTenant(m.Tenant) || m.Tenant == "" || m.Role != u.Role || m.Namespace != u.Namespace ||
				len(m.Containers) != 1 || m.Containers[0] != (serviceplane.Container{Name: u.Name, Role: serviceplane.RoleMain, Image: testImage}) {
				t.Fatalf("manifest = tenant %q, role %q, namespace %q, containers %+v", m.Tenant, m.Role, m.Namespace, m.Containers)
			}
			sm, err := serviceplane.Sign(m, "release", priv)
			if err != nil {
				t.Fatalf("Sign: %v", err)
			}
			got, err := keyring.Verify(sm)
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if !reflect.DeepEqual(got, m) {
				t.Fatalf("verified manifest = %+v, want %+v", got, m)
			}

			// The signature covers the role: a unit's manifest changed to
			// another role does not verify.
			forged := *sm
			forged.Payload = bytes.Replace(sm.Payload, []byte(`"`+u.Role+`"`), []byte(`"operator"`), 1)
			if bytes.Equal(forged.Payload, sm.Payload) {
				t.Fatal("the payload does not carry the role")
			}
			var sigErr *serviceplane.SignatureError
			if _, err := keyring.Verify(&forged); !errors.As(err, &sigErr) {
				t.Fatalf("Verify(forged) = %v, want a signature error", err)
			}

			// What Manifest answers is a copy.
			m.Role = "operator"
			again, err := u.Manifest(testImage)
			if err != nil || again.Role != u.Role {
				t.Fatalf("Manifest after a caller's change = %+v, %v; want role %q", again, err, u.Role)
			}
			if _, err := u.Manifest(serviceplane.Image{}); err == nil {
				t.Fatal("Manifest with no image succeeded")
			}
		})
	}
}

// TestTable_RefusesABadManifest: each check of the system manifest, the
// plugin manifest and the unit template refuses the whole table, naming the
// file and the field.
func TestTable_RefusesABadManifest(t *testing.T) {
	cases := []struct {
		name, file, old, new, field string
	}{
		{"system apiVersion", "system.yaml", "automatethethings.com/v1", "automatethethings.com/v2", "apiVersion"},
		{"system unknown field", "system.yaml", "units:", "extra: 1\nunits:", "manifest"},
		{"no units", "system.yaml", "units:\n  - messaging\n  - orchestration\n  - sdlc\n  - agents\n  - scheduler\n  - cache\n  - objectstorage\n  - ociregistry\n", "units: []\n", "units"},
		{"unit twice", "system.yaml", "  - cache\n", "  - cache\n  - cache\n", "units"},
		{"unit not a label", "system.yaml", "  - cache\n", "  - Cache\n", "units"},
		{"unit with no plugin manifest", "system.yaml", "  - cache\n", "  - cache\n  - search\n", "file"},
		{"plugin unknown field", "cache/plugin.yaml", "scope: system", "scope: system\negress: []", "manifest"},
		{"plugin apiVersion", "cache/plugin.yaml", "apiVersion: plugin.automatethethings.com/v1", "apiVersion: plugin.automatethethings.com/v9", "apiVersion"},
		{"plugin id of another", "cache/plugin.yaml", "id: quicbaas.cache", "id: quicbaas.scheduler", "id"},
		{"plugin id outside ours", "cache/plugin.yaml", "id: quicbaas.cache", "id: com.example.cache", "id"},
		{"plugin tenant scope", "cache/plugin.yaml", "scope: system", "scope: tenant", "scope"},
		{"plugin tenancy", "cache/plugin.yaml", "tenancy: shared", "tenancy: global", "tenancy"},
		{"plugin runs", "cache/plugin.yaml", "runs: [in-process, sandboxed]", "runs: [in-process, wasm]", "runs"},
		{"plugin no version", "cache/plugin.yaml", "version: 1.0.0", "version: \"\"", "version"},
		{"plugin no contract", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: \"\"", "contract"},
		{"plugin no isolation", "cache/plugin.yaml", "isolation: container", "isolation: \"\"", "isolation"},
		{"plugin version not semver", "cache/plugin.yaml", "version: 1.0.0", "version: banana", "version"},
		{"plugin version two parts", "cache/plugin.yaml", "version: 1.0.0", "version: \"1.0\"", "version"},
		{"plugin contract latest", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: latest", "contract"},
		{"plugin contract bad bound", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: \">=1.0 <two\"", "contract"},
		{"plugin contract bounds crossed", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: \">=2.0 <1.0\"", "contract"},
		{"plugin contract bounds meet open", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: \">=1.0 <1.0\"", "contract"},
		{"plugin contract two exact versions", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: \"=1.0 =2.0\"", "contract"},
		{"plugin contract no patch between", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: \">1.0 <1.0.1\"", "contract"},
		{"plugin contract below the lowest version", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: \"<0.0\"", "contract"},
		{"plugin contract part out of range", "cache/plugin.yaml", "contract: \">=1.0 <2.0\"", "contract: \">=4294967296.0\"", "contract"},
		{"plugin isolation chroot", "cache/plugin.yaml", "isolation: container", "isolation: chroot", "isolation"},
		{"plugin wildcard call", "cache/plugin.yaml", `"kv:get",`, `"kv:*",`, "permissions.calls"},
		{"plugin call twice", "cache/plugin.yaml", `"kv:get",`, `"kv:get", "kv:get",`, "permissions.calls"},
		{"plugin no calls", "cache/plugin.yaml", `calls: ["kv:get", "kv:put", "kv:delete", "kv:list", "kv:exists", "kv:range"]`, `calls: []`, "permissions.calls"},
		{"plugin two units", "cache/plugin.yaml", "units: [unit.json]", "units: [unit.json, other.json]", "units"},
		{"template another role", "cache/unit.json", `"ext.quicbaas.cache"`, `"operator"`, "role"},
		{"template another name", "cache/unit.json", `"name": "cache"`, `"name": "scheduler"`, "name"},
		{"template unreserved namespace", "cache/unit.json", `"sys-cache"`, `"default"`, "namespace"},
		{"template names a tenant", "cache/unit.json", `"name": "cache",`, `"name": "cache", "tenant": "acme",`, "tenant"},
		{"template names a container", "cache/unit.json", `"name": "cache",`, `"name": "cache", "containers": [{"name": "cache", "image": {"reference": "x"}}],`, "containers"},
		{"template names the retired image", "cache/unit.json", `"name": "cache",`, `"name": "cache", "image": {"reference": "x"},`, "manifest"},
		{"template broker class", "cache/unit.json", `"name": "cache",`, `"name": "cache", "class": "broker",`, "class"},
		{"template unknown field", "cache/unit.json", `"name": "cache",`, `"name": "cache", "extra": 1,`, "manifest"},
		{"template no resources", "cache/unit.json", `"milli_cpu": 500`, `"milli_cpu": 0`, "manifest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fsys := embeddedCopy(t)
			f, ok := fsys[tc.file]
			if !ok || !bytes.Contains(f.Data, []byte(tc.old)) {
				t.Fatalf("%s does not hold %q", tc.file, tc.old)
			}
			fsys[tc.file] = &fstest.MapFile{Data: bytes.Replace(f.Data, []byte(tc.old), []byte(tc.new), 1)}
			units, err := load(fsys)
			var me *ManifestError
			if !errors.As(err, &me) {
				t.Fatalf("load = %d units, %v; want a manifest error", len(units), err)
			}
			wantFile := map[string]string{"unit with no plugin manifest": "search/plugin.yaml"}[tc.name]
			if wantFile == "" {
				wantFile = tc.file
			}
			if me.File != wantFile || me.Field != tc.field {
				t.Fatalf("error = %v (file %q, field %q), want file %s field %s", err, me.File, me.Field, wantFile, tc.field)
			}
		})
	}
	// The unchanged copy loads: each refusal above is the change's.
	if _, err := load(embeddedCopy(t)); err != nil {
		t.Fatalf("load of the embedded manifests: %v", err)
	}
}

// TestTable_AcceptsAContractRange: a contract range that some version
// satisfies loads, and the unit carries it as written.
func TestTable_AcceptsAContractRange(t *testing.T) {
	for _, r := range []string{"1.0", "=1.0.3", ">=1.0", "<=1.0 >=1.0", ">1.0 <1.0.2", "<2.0 >=1.0"} {
		t.Run(r, func(t *testing.T) {
			u := loadCacheWith(t, `contract: ">=1.0 <2.0"`, `contract: "`+r+`"`)
			if u.Plugin.Contract != r {
				t.Fatalf("contract = %q, want %q", u.Plugin.Contract, r)
			}
		})
	}
}

// TestTable_AcceptsEachIsolationClass: a plugin manifest of each supported
// isolation class loads, and the unit carries that class.
func TestTable_AcceptsEachIsolationClass(t *testing.T) {
	for _, class := range []string{"container", "vm", "confidential-vm"} {
		t.Run(class, func(t *testing.T) {
			u := loadCacheWith(t, "isolation: container", "isolation: "+class)
			if u.Plugin.Isolation != class {
				t.Fatalf("isolation = %q, want %q", u.Plugin.Isolation, class)
			}
		})
	}
}

// TestTable_RolesAreStored: StoreRoles stores each unit's role in the
// system tenant of an embedded node with exactly the unit's grant; the
// role resolves there and in no other tenant, a second StoreRoles changes
// nothing, and a role stored with another grant is refused and kept.
func TestTable_RolesAreStored(t *testing.T) {
	ctx := context.Background()
	units, err := Table()
	if err != nil {
		t.Fatal(err)
	}
	roles := newNodeRoles(t)
	first := units[0].Role
	if _, err := roles.GetRoleByName(ctx, &qrdbtransport.GetRoleByNameRequest{TenantID: qrdbsdk.SystemTenantID, Name: first}); !isRoleNotFound(err) {
		t.Fatalf("role %q before StoreRoles: %v, want not found", first, err)
	}
	if err := StoreRoles(ctx, roles, units); err != nil {
		t.Fatalf("StoreRoles: %v", err)
	}
	ids := map[string]string{}
	for _, u := range units {
		r, err := roles.GetRoleByName(ctx, &qrdbtransport.GetRoleByNameRequest{TenantID: qrdbsdk.SystemTenantID, Name: u.Role})
		if err != nil {
			t.Fatalf("role %q of %s: %v", u.Role, u.Name, err)
		}
		if got, want := sortedPermissions(r.Permissions), sortedPermissions(u.Permissions()); !slices.Equal(got, want) {
			t.Fatalf("role %q permissions = %v, want %v", u.Role, got, want)
		}
		if !qrdbsdk.IsSystemTenant(r.TenantID) {
			t.Fatalf("role %q is the tenant %q's", u.Role, r.TenantID)
		}
		ids[u.Role] = r.ID
		// go-qrdb confines a role read to the caller's tenant, so the read
		// in acme is made in acme.
		acme := qrdbsdk.ContextWithTenant(ctx, "acme")
		if _, err := roles.GetRoleByName(acme, &qrdbtransport.GetRoleByNameRequest{TenantID: "acme", Name: u.Role}); !isRoleNotFound(err) {
			t.Fatalf("role %q in tenant acme: %v, want not found", u.Role, err)
		}
	}
	if len(ids) != len(units) {
		t.Fatalf("%d roles for %d units", len(ids), len(units))
	}

	if err := StoreRoles(ctx, roles, units); err != nil {
		t.Fatalf("second StoreRoles: %v", err)
	}
	for _, u := range units {
		r, err := roles.GetRoleByName(ctx, &qrdbtransport.GetRoleByNameRequest{TenantID: qrdbsdk.SystemTenantID, Name: u.Role})
		if err != nil || r.ID != ids[u.Role] {
			t.Fatalf("role %q after a second StoreRoles = %+v, %v; want id %s", u.Role, r, err, ids[u.Role])
		}
	}

	t.Run("a drifted role is refused and kept", func(t *testing.T) {
		roles := newNodeRoles(t)
		last := units[len(units)-1]
		if _, err := roles.CreateRole(ctx, &qrdbtransport.CreateRoleRequest{
			Name: last.Role, TenantID: qrdbsdk.SystemTenantID, Permissions: []string{"kv:get"},
		}); err != nil {
			t.Fatal(err)
		}
		err := StoreRoles(ctx, roles, units)
		var drift *RoleDriftError
		if !errors.As(err, &drift) || drift.Role != last.Role {
			t.Fatalf("StoreRoles over a drifted role = %v, want a drift error naming %q", err, last.Role)
		}
		r, err := roles.GetRoleByName(ctx, &qrdbtransport.GetRoleByNameRequest{TenantID: qrdbsdk.SystemTenantID, Name: last.Role})
		if err != nil || !slices.Equal(r.Permissions, []string{"kv:get"}) {
			t.Fatalf("drifted role after StoreRoles = %+v, %v; want it unchanged", r, err)
		}
	})
}

// TestStoreRoles_RefusesWhatItCannotRead: no client, a read that fails, a
// read answering neither a role nor an error, and a unit with no grant are
// each refused; none stores a role.
func TestStoreRoles_RefusesWhatItCannotRead(t *testing.T) {
	ctx := context.Background()
	units, err := Table()
	if err != nil {
		t.Fatal(err)
	}
	if err := StoreRoles(ctx, nil, units); err == nil {
		t.Fatal("StoreRoles with no client succeeded")
	}
	boom := errors.New("store unreachable")
	if err := StoreRoles(ctx, &stubRoles{err: boom}, units); !errors.Is(err, boom) || !strings.Contains(err.Error(), units[0].Role) {
		t.Fatalf("StoreRoles over a failed read = %v, want it wrapped naming %q", err, units[0].Role)
	}
	stub := &stubRoles{}
	if err := StoreRoles(ctx, stub, units); err == nil {
		t.Fatal("StoreRoles over a read answering nothing succeeded")
	}
	bare := units[0]
	bare.Plugin.Permissions.Calls = nil
	if err := StoreRoles(ctx, stub, []Unit{bare}); err == nil {
		t.Fatal("StoreRoles of a unit with no grant succeeded")
	}
	if stub.created != 0 {
		t.Fatalf("%d roles created", stub.created)
	}
}

type stubRoles struct {
	qrdbtransport.RoleClient
	err     error
	created int
}

func (s *stubRoles) GetRoleByName(context.Context, *qrdbtransport.GetRoleByNameRequest) (*qrdbtransport.Role, error) {
	return nil, s.err
}

func (s *stubRoles) CreateRole(context.Context, *qrdbtransport.CreateRoleRequest) (*qrdbtransport.Role, error) {
	s.created++
	return nil, errors.New("not reached")
}

func isRoleNotFound(err error) bool {
	var nf *qrdbsdk.RoleNotFoundError
	return errors.As(err, &nf)
}

// newNodeRoles starts an embedded go-qrdb node and answers its role client.
func newNodeRoles(t *testing.T) qrdbtransport.RoleClient {
	t.Helper()
	cfg := &qrdbsdk.DaemonConfig{}
	cfg.Raft.DataDir = t.TempDir()
	cfg.Databases = []qrdbsdk.DaemonDatabaseConfig{{Name: "default", Backend: "memory"}}
	// The node answers the embedded client with no caller, as a node with
	// security.require_authz off does (buildQRDBConfig maps it to
	// auth.enabled): StoreRoles is checked against the role store, not the
	// caller's grant.
	cfg.Auth.Enabled = qrdbsdk.BoolPtr(false)
	node, err := qrdbnode.NewStandaloneNode(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("start an embedded node: %v", err)
	}
	t.Cleanup(func() { _ = node.Close() })
	c := node.Client()
	if c == nil {
		t.Fatal("the embedded node is sealed")
	}
	return c.Roles()
}

// loadCacheWith loads the embedded manifests with old replaced by repl in the
// cache's plugin manifest, and answers the cache unit.
func loadCacheWith(t *testing.T, old, repl string) Unit {
	t.Helper()
	const file = "cache/plugin.yaml"
	fsys := embeddedCopy(t)
	f, ok := fsys[file]
	if !ok || !bytes.Contains(f.Data, []byte(old)) {
		t.Fatalf("%s does not hold %q", file, old)
	}
	fsys[file] = &fstest.MapFile{Data: bytes.Replace(f.Data, []byte(old), []byte(repl), 1)}
	units, err := load(fsys)
	if err != nil {
		t.Fatalf("load with %s: %v", repl, err)
	}
	i := slices.IndexFunc(units, func(u Unit) bool { return u.Name == "cache" })
	if i < 0 {
		t.Fatal("no cache unit")
	}
	return units[i]
}

// embeddedCopy answers the embedded manifests as a map the test may change.
func embeddedCopy(t *testing.T) fstest.MapFS {
	t.Helper()
	sub, err := fs.Sub(manifests, "manifests")
	if err != nil {
		t.Fatal(err)
	}
	out := fstest.MapFS{}
	err = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(sub, p)
		if err != nil {
			return err
		}
		out[p] = &fstest.MapFile{Data: data}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
