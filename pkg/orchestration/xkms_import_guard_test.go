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

package orchestration

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goXKMSPkgPrefix is the import-path prefix of go-xkms's implementation
// tree. go-xkms is consumed through go-xkms/sdk/go only; its pkg/ tree is the
// implementation.
const goXKMSPkgPrefix = "github.com/jeremyhahn/go-xkms/pkg/"

// TestNoGoXKMSPkgImports checks that the files moved onto go-xkms/sdk/go
// import no go-xkms pkg/ path.
func TestNoGoXKMSPkgImports(t *testing.T) {
	patterns := []string{
		"*.go",
		"../../sdk/go/orchestration/*.go",
		"../service/attestationtest/*.go",
		"../service/attestation_verifier.go",
	}
	for _, pattern := range patterns {
		files, err := filepath.Glob(pattern)
		require.NoError(t, err)
		require.NotEmpty(t, files, "no files match %s", pattern)
		for _, name := range files {
			found, err := goXKMSPkgImports(name, nil)
			require.NoError(t, err)
			assert.Empty(t, found, "%s imports go-xkms pkg/", name)
		}
	}
}

func TestGoXKMSPkgImports(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{"plain pkg import", `import "github.com/jeremyhahn/go-xkms/pkg/tpm2"`, []string{"github.com/jeremyhahn/go-xkms/pkg/tpm2"}},
		{"named pkg import", `import xkmstpm2 "github.com/jeremyhahn/go-xkms/pkg/tpm2"`, []string{"github.com/jeremyhahn/go-xkms/pkg/tpm2"}},
		{"sdk root", `import xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"`, nil},
		{"sdk evidence", `import "github.com/jeremyhahn/go-xkms/sdk/go/evidence"`, nil},
		{"no imports", ``, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := goXKMSPkgImports("src.go", "package p\n"+tt.src)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestGoXKMSPkgImports_InvalidSource(t *testing.T) {
	_, err := goXKMSPkgImports("src.go", "not go")
	require.Error(t, err)
}

// goXKMSPkgImports returns the go-xkms pkg/ import paths of the Go source in
// name (or src, when non-nil).
func goXKMSPkgImports(name string, src any) ([]string, error) {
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
		if strings.HasPrefix(imported, goXKMSPkgPrefix) {
			found = append(found, imported)
		}
	}
	return found, nil
}

// goXKMSComposerDir is the one tree allowed to wire go-xkms pkg/ directly
// (docs/00 L7: composer wiring lives in pkg/server only).
const goXKMSComposerDir = "pkg/server/"

// goXKMSPendingImporters lists the files outside pkg/server that still import
// go-xkms pkg/ because go-xkms/sdk/go v0.49.1-alpha re-exports none of the
// symbols they use (keyversion, webauthn, ssh/scope, ssh/session, attestation,
// tpm2, webauthn/http, acme, xkmsv1 and validation). Each entry leaves this
// list when the go-xkms pin carries its re-export (docs/18 V1, issue #2603).
// The list only shrinks: a new importer fails TestGoXKMSPkgImportersArePending.
var goXKMSPendingImporters = map[string]struct{}{
	"pkg/iam/oidc_keymanager.go":                                      {},
	"pkg/iam/tenant_login_crossing_test.go":                           {},
	"pkg/iam/webauthn_add_credential.go":                              {},
	"pkg/iam/webauthn_add_credential_test.go":                         {},
	"pkg/iam/webauthn_credential_cascade_test.go":                     {},
	"pkg/iam/webauthn_credentials.go":                                 {},
	"pkg/iam/webauthn_credentials_test.go":                            {},
	"pkg/iam/webauthn_factor_writethrough.go":                         {},
	"pkg/iam/webauthn_factor_writethrough_test.go":                    {},
	"pkg/iam/webauthn_login_key_provenance_test.go":                   {},
	"pkg/iam/webauthn_module_credential_store_test.go":                {},
	"pkg/iam/webauthn_registrant_deleting_test.go":                    {},
	"pkg/iam/webauthn_rename_ownership_test.go":                       {},
	"pkg/iam/webauthn_writethrough_attestation_test.go":               {},
	"pkg/iam/webauthn_xkms_factory.go":                                {},
	"pkg/kms/xkms_key_name.go":                                        {},
	"pkg/kms/xkms_key_name_test.go":                                   {},
	"pkg/security/encryption.go":                                      {},
	"pkg/service/attestation_service.go":                              {},
	"pkg/sshstore/migrate.go":                                         {},
	"pkg/sshstore/migrate_test.go":                                    {},
	"pkg/testutil/tpmsim/tpmsim.go":                                   {},
	"sdk/go/client/ssh/client.go":                                     {},
	"sdk/go/client/ssh/client_dial_lifecycle_test.go":                 {},
	"sdk/go/client/ssh/session_dial.go":                               {},
	"sdk/go/transport/grpc/certificate_handler.go":                    {},
	"sdk/go/transport/grpc/certificate_happy_test.go":                 {},
	"sdk/go/transport/rest/security_handler.go":                       {},
	"sdk/go/transport/rest/security_handler_test.go":                  {},
	"sdk/go/xkms/acme/acme.go":                                        {},
	"sdk/go/xkms/acme/client/ari_reexport_test.go":                    {},
	"sdk/go/xkms/acme/client/client.go":                               {},
	"sdk/go/xkms/acme/deviceattest01/deviceattest01.go":               {},
	"sdk/go/xkms/acme/deviceattest01/deviceattest01_reexport_test.go": {},
	"sdk/go/xkms/acme/eab.go":                                         {},
	"sdk/go/xkms/acme/eab_reexport_test.go":                           {},
	"sdk/go/xkms/acme/tpm_adapter_reexport_test.go":                   {},
}

// TestGoXKMSPkgImportersArePending checks every Go file of the repository
// (both modules) outside pkg/server: a file importing a go-xkms pkg/ path must
// be on goXKMSPendingImporters, and every entry there must still import one.
func TestGoXKMSPkgImportersArePending(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	importers, err := goXKMSPkgImporters(root)
	require.NoError(t, err)
	for _, name := range importers {
		_, pending := goXKMSPendingImporters[name]
		assert.True(t, pending, "%s imports go-xkms pkg/: import go-xkms/sdk/go instead (docs/00 L3)", name)
	}
	found := make(map[string]struct{}, len(importers))
	for _, name := range importers {
		found[name] = struct{}{}
	}
	for name := range goXKMSPendingImporters {
		_, still := found[name]
		assert.True(t, still, "%s no longer imports go-xkms pkg/: remove it from goXKMSPendingImporters", name)
	}
}

func TestGoXKMSPkgImporters(t *testing.T) {
	root := t.TempDir()
	write := func(rel, src string) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	}
	pkgImport := "package p\nimport _ \"github.com/jeremyhahn/go-xkms/pkg/tpm2\"\n"
	write("pkg/a/a.go", pkgImport)
	write("pkg/a/a_test.go", pkgImport)
	write("pkg/b/b.go", "package p\nimport _ \"github.com/jeremyhahn/go-xkms/sdk/go\"\n")
	write("pkg/server/s.go", pkgImport)
	write("pkg/a/testdata/t.go", "not go")
	write("vendor/v/v.go", pkgImport)
	write(".hidden/h.go", pkgImport)
	write("pkg/a/notes.txt", pkgImport)

	got, err := goXKMSPkgImporters(root)
	require.NoError(t, err)
	assert.Equal(t, []string{"pkg/a/a.go", "pkg/a/a_test.go"}, got)

	write("pkg/c/c.go", "not go")
	_, err = goXKMSPkgImporters(root)
	require.Error(t, err)
}

// goXKMSPkgImporters returns, slash-separated and relative to root, the Go
// files under root outside pkg/server that import a go-xkms pkg/ path. It
// skips hidden, vendor, node_modules and testdata directories.
func goXKMSPkgImporters(root string) ([]string, error) {
	var importers []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			name := entry.Name()
			if rel != "." && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "testdata" || rel+"/" == goXKMSComposerDir) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") {
			return nil
		}
		found, err := goXKMSPkgImports(path, nil)
		if err != nil {
			return err
		}
		if len(found) > 0 {
			importers = append(importers, rel)
		}
		return nil
	})
	return importers, err
}
