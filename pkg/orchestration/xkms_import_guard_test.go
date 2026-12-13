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

// goXKMSComposerDir is the one tree that may wire go-xkms's pkg/ tree
// directly: docs/00 L7 allows composer wiring in pkg/server only.
const goXKMSComposerDir = "pkg/server/"

// goXKMSPendingReexports lists the files outside pkg/server that still import
// go-xkms pkg/ because go-xkms/sdk/go v0.49.1-alpha does not re-export what they
// use (docs/18 V1, issue #2603). Each value names the missing re-export. The
// list only shrinks: a file that stops importing go-xkms pkg/ fails
// TestNoGoXKMSPkgImportsOutsideComposer until its entry is removed.
var goXKMSPendingReexports = map[string]string{
	"pkg/iam/oidc_keymanager.go":                                      "keyversion.BaseKeyID",
	"pkg/iam/tenant_login_crossing_test.go":                           "webauthn memory stores",
	"pkg/iam/webauthn_add_credential.go":                              "webauthn session account and handle helpers",
	"pkg/iam/webauthn_add_credential_test.go":                         "webauthn.HandleFromUserID",
	"pkg/iam/webauthn_credential_cascade_test.go":                     "webauthn memory stores and ErrCredentialNotFound",
	"pkg/iam/webauthn_credentials.go":                                 "webauthn not-found predicates",
	"pkg/iam/webauthn_credentials_test.go":                            "webauthn memory stores",
	"pkg/iam/webauthn_factor_writethrough.go":                         "webauthn.UserStore, sentinels and UserIDFromHandle",
	"pkg/iam/webauthn_factor_writethrough_test.go":                    "webauthn memory stores and UserStore",
	"pkg/iam/webauthn_login_key_provenance_test.go":                   "webauthn mock authenticator and memory stores",
	"pkg/iam/webauthn_module_credential_store_test.go":                "webauthn memory stores and ErrCredentialNotFound",
	"pkg/iam/webauthn_registrant_deleting_test.go":                    "webauthn memory stores and UserStore",
	"pkg/iam/webauthn_rename_ownership_test.go":                       "webauthn.UserIDFromHandle",
	"pkg/iam/webauthn_writethrough_attestation_test.go":               "webauthn memory stores",
	"pkg/iam/webauthn_xkms_factory.go":                                "webauthn.UserStore",
	"pkg/kms/xkms_key_name.go":                                        "validation.ValidateKeyID",
	"pkg/kms/xkms_key_name_test.go":                                   "validation.ValidateKeyID",
	"pkg/security/encryption.go":                                      "types.GCMNonceModeRandom",
	"pkg/service/attestation_service.go":                              "attestation.NewVerifier and its options",
	"pkg/sshstore/migrate.go":                                         "ssh/scope kinds",
	"pkg/sshstore/migrate_test.go":                                    "ssh/scope kinds",
	"pkg/testutil/tpmsim/tpmsim.go":                                   "tpm2.ProvisionFresh, PlatformSRKAttributesFromConfig and store.NewFileCertStore",
	"sdk/go/client/ssh/client.go":                                     "ssh/session.NewSession",
	"sdk/go/client/ssh/client_dial_lifecycle_test.go":                 "ssh/session errors",
	"sdk/go/client/ssh/session_dial.go":                               "ssh/session errors",
	"sdk/go/transport/grpc/certificate_handler.go":                    "xkmsv1 keystore client",
	"sdk/go/transport/grpc/certificate_happy_test.go":                 "xkmsv1 SignCSR messages",
	"sdk/go/transport/rest/security_handler.go":                       "webauthn/http wire types",
	"sdk/go/transport/rest/security_handler_test.go":                  "webauthn/http.HeaderSessionID",
	"sdk/go/xkms/acme/acme.go":                                        "acme/entities tenant statuses",
	"sdk/go/xkms/acme/client/ari_reexport_test.go":                    "acme/client and acme/entities",
	"sdk/go/xkms/acme/client/client.go":                               "acme/client",
	"sdk/go/xkms/acme/deviceattest01/deviceattest01.go":               "acme/challenges/device-attest-01",
	"sdk/go/xkms/acme/deviceattest01/deviceattest01_reexport_test.go": "acme/challenges/device-attest-01",
	"sdk/go/xkms/acme/eab.go":                                         "acme/entities EAB constants",
	"sdk/go/xkms/acme/eab_reexport_test.go":                           "acme/entities EAB constants",
	"sdk/go/xkms/acme/tpm_adapter_reexport_test.go":                   "acme/client errors",
}

// TestNoGoXKMSPkgImportsOutsideComposer checks docs/00 L3 across the
// repository: outside pkg/server, a Go file (test files included) imports
// go-xkms through go-xkms/sdk/go only, save the files listed in
// goXKMSPendingReexports.
func TestNoGoXKMSPkgImportsOutsideComposer(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	importing := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor") {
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
		if strings.HasPrefix(rel, goXKMSComposerDir) {
			return nil
		}
		found, err := goXKMSPkgImports(path, nil)
		if err != nil {
			return nil // a file go/parser rejects is not this guard's concern
		}
		if len(found) == 0 {
			return nil
		}
		importing[rel] = true
		if _, pending := goXKMSPendingReexports[rel]; !pending {
			t.Errorf("%s imports %v; outside pkg/server go-xkms is imported through go-xkms/sdk/go only (docs/00 L3)", rel, found)
		}
		return nil
	})
	require.NoError(t, err)
	for rel, missing := range goXKMSPendingReexports {
		assert.True(t, importing[rel], "%s no longer imports go-xkms pkg/ (was waiting on %s): remove it from goXKMSPendingReexports", rel, missing)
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
