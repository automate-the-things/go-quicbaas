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

// goXKMSPkgPending lists the files outside pkg/server that still import the
// go-xkms pkg/ tree because go-xkms/sdk/go v0.49.1-alpha does not re-export
// what they use (docs/18 V1: the keyversion, webauthn, ssh/scope, acme, tpm2,
// attestation and ssh/session re-exports). The list only shrinks: a file
// leaves it when its re-export ships and the file moves onto the SDK.
var goXKMSPkgPending = map[string]bool{
	"pkg/iam/oidc_keymanager.go":                                      true,
	"pkg/iam/tenant_login_crossing_test.go":                           true,
	"pkg/iam/webauthn_add_credential.go":                              true,
	"pkg/iam/webauthn_add_credential_test.go":                         true,
	"pkg/iam/webauthn_credential_cascade_test.go":                     true,
	"pkg/iam/webauthn_credentials.go":                                 true,
	"pkg/iam/webauthn_credentials_test.go":                            true,
	"pkg/iam/webauthn_factor_writethrough.go":                         true,
	"pkg/iam/webauthn_factor_writethrough_test.go":                    true,
	"pkg/iam/webauthn_login_key_provenance_test.go":                   true,
	"pkg/iam/webauthn_module_credential_store_test.go":                true,
	"pkg/iam/webauthn_registrant_deleting_test.go":                    true,
	"pkg/iam/webauthn_rename_ownership_test.go":                       true,
	"pkg/iam/webauthn_writethrough_attestation_test.go":               true,
	"pkg/iam/webauthn_xkms_factory.go":                                true,
	"pkg/kms/xkms_key_name.go":                                        true,
	"pkg/kms/xkms_key_name_test.go":                                   true,
	"pkg/security/encryption.go":                                      true,
	"pkg/service/attestation_service.go":                              true,
	"pkg/sshstore/migrate.go":                                         true,
	"pkg/sshstore/migrate_test.go":                                    true,
	"pkg/testutil/tpmsim/tpmsim.go":                                   true,
	"sdk/go/client/ssh/client.go":                                     true,
	"sdk/go/client/ssh/client_dial_lifecycle_test.go":                 true,
	"sdk/go/client/ssh/session_dial.go":                               true,
	"sdk/go/transport/grpc/certificate_handler.go":                    true,
	"sdk/go/transport/grpc/certificate_happy_test.go":                 true,
	"sdk/go/transport/rest/security_handler.go":                       true,
	"sdk/go/transport/rest/security_handler_test.go":                  true,
	"sdk/go/xkms/acme/acme.go":                                        true,
	"sdk/go/xkms/acme/client/ari_reexport_test.go":                    true,
	"sdk/go/xkms/acme/client/client.go":                               true,
	"sdk/go/xkms/acme/deviceattest01/deviceattest01.go":               true,
	"sdk/go/xkms/acme/deviceattest01/deviceattest01_reexport_test.go": true,
	"sdk/go/xkms/acme/eab.go":                                         true,
	"sdk/go/xkms/acme/eab_reexport_test.go":                           true,
	"sdk/go/xkms/acme/tpm_adapter_reexport_test.go":                   true,
}

// TestNoGoXKMSPkgImportsOutsideComposer checks docs/00 L3 across the
// repository: outside the pkg/server composer (L7), only the files in
// goXKMSPkgPending import a go-xkms pkg/ path, and every pending file still
// does (so a moved file must leave the list).
func TestNoGoXKMSPkgImportsOutsideComposer(t *testing.T) {
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	importers := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "testdata", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "pkg/server/") {
			return nil
		}
		found, err := goXKMSPkgImports(path, nil)
		if err != nil {
			return err
		}
		if len(found) > 0 {
			importers[rel] = true
		}
		return nil
	})
	require.NoError(t, err)
	for rel := range importers {
		assert.True(t, goXKMSPkgPending[rel], "%s imports go-xkms pkg/: import go-xkms/sdk/go instead", rel)
	}
	for rel := range goXKMSPkgPending {
		assert.True(t, importers[rel], "%s no longer imports go-xkms pkg/: remove it from goXKMSPkgPending", rel)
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
