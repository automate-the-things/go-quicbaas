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

package buildgates

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goXKMSPkg is the import-path prefix of go-xkms's implementation tree.
// docs/00 L3: go-quicbaas imports go-xkms through go-xkms/sdk/go only.
const goXKMSPkg = "github.com/jeremyhahn/go-xkms/pkg/"

// goXKMSComposerDir is the one directory that may wire go-xkms pkg/ directly
// (docs/00 L7: composer wiring lives in pkg/server only). Its subdirectories
// are not exempt: a package under pkg/server/ needs a waiver like any other.
const goXKMSComposerDir = "pkg/server"

// goXKMSPkgWaivers lists, per go-xkms pkg/ path (relative to goXKMSPkg), the
// files outside pkg/server that still import it because go-xkms/sdk/go at the
// pinned tag does not re-export what they use (issue #2603, docs/18 V1). The
// list only shrinks: a file that stops importing its path fails the gate until
// its entry is removed, and no file may be added. A waiver is per file and
// path, not per symbol: a waived file may use more symbols of a path it
// already imports without failing the gate.
var goXKMSPkgWaivers = map[string][]string{
	"acme/challenges/device-attest-01": {
		"sdk/go/xkms/acme/deviceattest01/deviceattest01.go",
		"sdk/go/xkms/acme/deviceattest01/deviceattest01_reexport_test.go",
	},
	"acme/challenges/validation": {
		"sdk/go/xkms/acme/deviceattest01/deviceattest01_reexport_test.go",
	},
	"acme/client": {
		"sdk/go/xkms/acme/acme.go",
		"sdk/go/xkms/acme/client/ari_reexport_test.go",
		"sdk/go/xkms/acme/client/client.go",
		"sdk/go/xkms/acme/tpm_adapter_reexport_test.go",
	},
	"acme/common": {
		"sdk/go/xkms/acme/deviceattest01/deviceattest01_reexport_test.go",
	},
	"acme/entities": {
		"sdk/go/xkms/acme/acme.go",
		"sdk/go/xkms/acme/client/ari_reexport_test.go",
		"sdk/go/xkms/acme/eab.go",
		"sdk/go/xkms/acme/eab_reexport_test.go",
	},
	"api/grpc/pbconv": {
		"sdk/go/transport/grpc/tpm_policy_handler.go",
	},
	"api/grpc/proto/xkmsv1": {
		"sdk/go/transport/grpc/certificate_handler.go",
		"sdk/go/transport/grpc/certificate_happy_test.go",
		"sdk/go/transport/grpc/tpm_policy_handler.go",
		"sdk/go/transport/grpc/tpm_policy_handler_test.go",
		"sdk/go/transport/unix/transport_tpm_policy_test.go",
	},
	"attestation": {
		"pkg/service/attestation_service.go",
		"pkg/service/image_verifier.go",
	},
	"keyversion": {
		"pkg/iam/oidc_keymanager.go",
	},
	"signing/store": {
		"sdk/go/xkms/signer_store.go",
		"sdk/go/xkms/signer_store_reexport_test.go",
	},
	"ssh/scope": {
		"pkg/sshstore/migrate.go",
		"pkg/sshstore/migrate_test.go",
	},
	"ssh/session": {
		"sdk/go/client/ssh/client.go",
		"sdk/go/client/ssh/client_dial_lifecycle_test.go",
		"sdk/go/client/ssh/session_dial.go",
	},
	"storage": {
		"sdk/go/xkms/storage/storage_test.go",
	},
	"tpm2": {
		"pkg/testutil/tpmsim/tpmsim.go",
	},
	"tpm2/store": {
		"pkg/testutil/tpmsim/tpmsim.go",
	},
	"types": {
		"pkg/security/encryption.go",
	},
	"validation": {
		"pkg/kms/xkms_key_name.go",
		"pkg/kms/xkms_key_name_test.go",
	},
	"webauthn": {
		"pkg/iam/tenant_login_crossing_test.go",
		"pkg/iam/webauthn_add_credential.go",
		"pkg/iam/webauthn_add_credential_test.go",
		"pkg/iam/webauthn_credential_cascade_test.go",
		"pkg/iam/webauthn_credentials.go",
		"pkg/iam/webauthn_credentials_test.go",
		"pkg/iam/webauthn_factor_writethrough.go",
		"pkg/iam/webauthn_factor_writethrough_test.go",
		"pkg/iam/webauthn_login_key_provenance_test.go",
		"pkg/iam/webauthn_module_credential_store_test.go",
		"pkg/iam/webauthn_registrant_deleting_test.go",
		"pkg/iam/webauthn_rename_ownership_test.go",
		"pkg/iam/webauthn_writethrough_attestation_test.go",
		"pkg/iam/webauthn_xkms_factory.go",
	},
	"webauthn/http": {
		"sdk/go/transport/rest/security_handler.go",
		"sdk/go/transport/rest/security_handler_test.go",
	},
	"xkms": {
		"sdk/go/transport/embedded/handlers_tpm_policy_test.go",
	},
}

// TestGoXKMSImportedThroughSDKOnly checks docs/00 L3 across the repository:
// outside pkg/server, no Go file imports a go-xkms pkg/ path, save the
// waivers above, and every waiver still names a live import.
func TestGoXKMSImportedThroughSDKOnly(t *testing.T) {
	found, err := goXKMSPkgImportsUnder(repoRoot)
	require.NoError(t, err)
	require.NotEmpty(t, found[goXKMSComposerDir+"/xkms_module_resolver.go"],
		"the walk must see the composer's go-xkms imports")
	for _, problem := range goXKMSImportProblems(found, goXKMSPkgWaivers) {
		t.Error(problem)
	}
}

func TestGoXKMSImportProblems(t *testing.T) {
	waivers := map[string][]string{"tpm2": {"pkg/a/a.go"}}
	tests := []struct {
		name  string
		found map[string][]string
		want  []string
	}{
		{"waived import", map[string][]string{"pkg/a/a.go": {goXKMSPkg + "tpm2"}}, nil},
		{"composer import", map[string][]string{
			"pkg/a/a.go":      {goXKMSPkg + "tpm2"},
			"pkg/server/s.go": {goXKMSPkg + "types"},
		}, nil},
		{"composer subdirectory", map[string][]string{
			"pkg/a/a.go":          {goXKMSPkg + "tpm2"},
			"pkg/server/sub/s.go": {goXKMSPkg + "types"},
		}, []string{"pkg/server/sub/s.go imports " + goXKMSPkg + "types: import it through go-xkms/sdk/go (docs/00 L3)"}},
		{"new importer", map[string][]string{
			"pkg/a/a.go": {goXKMSPkg + "tpm2"},
			"pkg/b/b.go": {goXKMSPkg + "tpm2"},
		}, []string{"pkg/b/b.go imports " + goXKMSPkg + "tpm2: import it through go-xkms/sdk/go (docs/00 L3)"}},
		{"new path in a waived file", map[string][]string{
			"pkg/a/a.go": {goXKMSPkg + "tpm2", goXKMSPkg + "types"},
		}, []string{"pkg/a/a.go imports " + goXKMSPkg + "types: import it through go-xkms/sdk/go (docs/00 L3)"}},
		{"stale waiver", map[string][]string{}, []string{
			"pkg/a/a.go no longer imports " + goXKMSPkg + "tpm2: remove its waiver",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, goXKMSImportProblems(tt.found, waivers))
		})
	}
}

func TestGoXKMSPkgImportsOf(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{"plain pkg import", `import "github.com/jeremyhahn/go-xkms/pkg/tpm2"`, []string{goXKMSPkg + "tpm2"}},
		{"named pkg import", `import x "github.com/jeremyhahn/go-xkms/pkg/ssh/scope"`, []string{goXKMSPkg + "ssh/scope"}},
		{"sdk root", `import xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"`, nil},
		{"xkey module", `import "github.com/jeremyhahn/go-xkms/xkey"`, nil},
		{"path in a comment", "// import \"github.com/jeremyhahn/go-xkms/pkg/types\"", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := goXKMSPkgImportsOf("src.go", "package p\n"+tt.src)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
	_, err := goXKMSPkgImportsOf("src.go", "not go")
	require.Error(t, err)
}

func TestGoXKMSPkgImportsUnder(t *testing.T) {
	root := t.TempDir()
	src := "package p\nimport \"" + goXKMSPkg + "tpm2\"\n"
	for _, rel := range []string{
		"pkg/a/a.go",
		"pkg/server/s.go",
		".hidden/h.go",
		"_skip/u.go",
		"vendor/v/v.go",
		"node_modules/n/n.go",
		"pkg/a/testdata/t.go",
	} {
		file := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(src), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "pkg/a/clean.go"), []byte("package p\n"), 0o600))
	found, err := goXKMSPkgImportsUnder(root)
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{
		"pkg/a/a.go":      {goXKMSPkg + "tpm2"},
		"pkg/server/s.go": {goXKMSPkg + "tpm2"},
	}, found)
}

// goXKMSImportProblems reports every go-xkms pkg/ import outside the composer
// directory that has no waiver, and every waiver whose import is gone.
func goXKMSImportProblems(found, waivers map[string][]string) []string {
	waived := map[string]bool{}
	for path, files := range waivers {
		for _, file := range files {
			waived[file+" "+goXKMSPkg+path] = true
		}
	}
	live := map[string]bool{}
	var problems []string
	for _, file := range sortedKeys(found) {
		for _, imported := range found[file] {
			live[file+" "+imported] = true
			if path.Dir(file) == goXKMSComposerDir || waived[file+" "+imported] {
				continue
			}
			problems = append(problems, file+" imports "+imported+": import it through go-xkms/sdk/go (docs/00 L3)")
		}
	}
	for _, path := range sortedKeys(waivers) {
		for _, file := range waivers[path] {
			if !live[file+" "+goXKMSPkg+path] {
				problems = append(problems, file+" no longer imports "+goXKMSPkg+path+": remove its waiver")
			}
		}
	}
	return problems
}

// goXKMSPkgImportsUnder maps every Go file under root (slash path relative to
// root) to its go-xkms pkg/ imports. As the go tool does, it skips hidden
// (".") and "_"-prefixed directories, and also vendor, node_modules and
// testdata.
func goXKMSPkgImportsUnder(root string) (map[string][]string, error) {
	found := map[string][]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
				name == "vendor" || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") {
			return nil
		}
		imports, err := goXKMSPkgImportsOf(path, nil)
		if err != nil || len(imports) == 0 {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		found[filepath.ToSlash(rel)] = imports
		return nil
	})
	return found, err
}

// goXKMSPkgImportsOf returns the go-xkms pkg/ import paths of the Go source in
// name (or src, when non-nil).
func goXKMSPkgImportsOf(name string, src any) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, spec := range file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(imported, goXKMSPkg) {
			found = append(found, imported)
		}
	}
	return found, nil
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
