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
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// goXKMSInternalPrefix is the import-path prefix of go-xkms's internal
// packages. docs/00 L3 allows go-quicbaas to import go-xkms only through its
// SDK (github.com/jeremyhahn/go-xkms/sdk/go); L7 lets the composer in
// pkg/server wire go-xkms itself (docs/18 V1, #2603).
const goXKMSInternalPrefix = "github.com/jeremyhahn/go-xkms/pkg/"

// goXKMSComposerDir is the one directory L7 lets import go-xkms pkg/*.
const goXKMSComposerDir = "pkg/server"

// goXKMSPkgImportPending names each file outside pkg/server that still
// imports go-xkms pkg/* because the pinned go-xkms SDK does not re-export a
// symbol it needs yet (the go-xkms re-export issue #2603 waits on). Each entry
// says what is missing. The list only shrinks: once the pin carries the
// re-export, the file moves onto the SDK and its entry goes, and
// TestGoXKMSPkgImportPendingIsCurrent fails while a stale entry stays.
var goXKMSPkgImportPending = map[string]string{
	"pkg/iam/oidc_keymanager.go":                                      "keyversion.BaseKeyID",
	"pkg/iam/tenant_login_crossing_test.go":                           "webauthn memory user and credential stores",
	"pkg/iam/webauthn_add_credential.go":                              "webauthn session account and user-handle helpers",
	"pkg/iam/webauthn_add_credential_test.go":                         "webauthn.HandleFromUserID",
	"pkg/iam/webauthn_credential_cascade_test.go":                     "webauthn memory stores and ErrCredentialNotFound",
	"pkg/iam/webauthn_credentials.go":                                 "webauthn.IsCredentialNotFound, webauthn.IsUserNotFound",
	"pkg/iam/webauthn_credentials_test.go":                            "webauthn memory user and credential stores",
	"pkg/iam/webauthn_factor_writethrough.go":                         "webauthn.UserStore, its sentinels and UserIDFromHandle",
	"pkg/iam/webauthn_factor_writethrough_test.go":                    "webauthn.UserStore and memory stores",
	"pkg/iam/webauthn_login_key_provenance_test.go":                   "webauthn mock authenticator and memory stores",
	"pkg/iam/webauthn_module_credential_store_test.go":                "webauthn memory stores and ErrCredentialNotFound",
	"pkg/iam/webauthn_registrant_deleting_test.go":                    "webauthn.UserStore and memory stores",
	"pkg/iam/webauthn_rename_ownership_test.go":                       "webauthn.UserIDFromHandle",
	"pkg/iam/webauthn_writethrough_attestation_test.go":               "webauthn memory user and credential stores",
	"pkg/iam/webauthn_xkms_factory.go":                                "webauthn.UserStore",
	"pkg/kms/xkms_key_name.go":                                        "validation.ValidateKeyID",
	"pkg/kms/xkms_key_name_test.go":                                   "validation.ValidateKeyID",
	"pkg/security/encryption.go":                                      "types.GCMNonceModeRandom",
	"pkg/service/attestation_service.go":                              "attestation.NewVerifier and its statement and options",
	"pkg/sshstore/migrate.go":                                         "ssh/scope Feature and Kind constants",
	"pkg/sshstore/migrate_test.go":                                    "ssh/scope.KindKeys",
	"pkg/testutil/tpmsim/tpmsim.go":                                   "tpm2.PlatformSRKAttributesFromConfig, tpm2/store file cert store",
	"sdk/go/client/ssh/client.go":                                     "ssh/session.NewSession",
	"sdk/go/client/ssh/client_dial_lifecycle_test.go":                 "ssh/session.TimeoutError",
	"sdk/go/client/ssh/session_dial.go":                               "ssh/session dial, handshake and timeout errors",
	"sdk/go/transport/grpc/certificate_handler.go":                    "xkmsv1 KeystoreService client",
	"sdk/go/transport/grpc/certificate_happy_test.go":                 "xkmsv1 SignCSR messages",
	"sdk/go/transport/rest/security_handler.go":                       "webauthn/http request and response types",
	"sdk/go/transport/rest/security_handler_test.go":                  "webauthn/http.HeaderSessionID",
	"sdk/go/xkms/acme/acme.go":                                        "acme/entities tenant status constants",
	"sdk/go/xkms/acme/client/ari_reexport_test.go":                    "acme/client ARI helpers",
	"sdk/go/xkms/acme/client/client.go":                               "acme/client ARI helpers",
	"sdk/go/xkms/acme/deviceattest01/deviceattest01.go":               "acme device-attest-01 challenge",
	"sdk/go/xkms/acme/deviceattest01/deviceattest01_reexport_test.go": "acme device-attest-01 challenge",
	"sdk/go/xkms/acme/eab.go":                                         "acme/entities EAB constants",
	"sdk/go/xkms/acme/eab_reexport_test.go":                           "acme/entities EAB constants",
	"sdk/go/xkms/acme/tpm_adapter_reexport_test.go":                   "acme/client TPM adapter errors",
	"test/integration/seal/tpm2_test.go":                              "tpm2/store.DEFAULT_PASSWORD",
}

// goXKMSPkgImporters walks the repository and returns every Go file outside
// pkg/server, slash-separated and relative to the repository root, mapped to
// the go-xkms pkg/* paths it imports.
func goXKMSPkgImporters(t *testing.T) map[string][]string {
	t.Helper()
	found := map[string][]string{}
	err := filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			if rel != "." && (strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			if rel == goXKMSComposerDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") {
			return nil
		}
		imports, err := goXKMSPkgImportsOf(path)
		if err != nil {
			t.Errorf("parse %s: %v", rel, err)
			return nil
		}
		if len(imports) > 0 {
			found[rel] = imports
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", repoRoot, err)
	}
	return found
}

// goXKMSPkgImportsOf returns the go-xkms pkg/* import paths of one Go file.
func goXKMSPkgImportsOf(path string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(p, goXKMSInternalPrefix) {
			out = append(out, p)
		}
	}
	return out, nil
}

// TestGoXKMSImportedOnlyThroughSDK fails on a file outside pkg/server that
// imports go-xkms pkg/* and is not on the pending list: it must import the
// go-xkms SDK instead (docs/00 L3, docs/18 V1).
func TestGoXKMSImportedOnlyThroughSDK(t *testing.T) {
	found := goXKMSPkgImporters(t)
	files := make([]string, 0, len(found))
	for file := range found {
		files = append(files, file)
	}
	slices.Sort(files)
	for _, file := range files {
		if _, pending := goXKMSPkgImportPending[file]; pending {
			continue
		}
		t.Errorf("%s imports %v: import github.com/jeremyhahn/go-xkms/sdk/go instead (docs/00 L3); only %s composes go-xkms itself",
			file, found[file], goXKMSComposerDir)
	}
}

// TestGoXKMSPkgImportPendingIsCurrent fails on a pending entry whose file no
// longer imports go-xkms pkg/*, so the list cannot hide a new importer behind
// a stale entry.
func TestGoXKMSPkgImportPendingIsCurrent(t *testing.T) {
	found := goXKMSPkgImporters(t)
	for file, missing := range goXKMSPkgImportPending {
		if strings.HasPrefix(file, goXKMSComposerDir+"/") {
			t.Errorf("%s is in %s, which may import go-xkms pkg/*: drop the entry", file, goXKMSComposerDir)
			continue
		}
		if _, ok := found[file]; !ok {
			t.Errorf("%s no longer imports go-xkms pkg/* (was waiting on %s): drop its pending entry", file, missing)
		}
	}
}

// TestGoXKMSPkgImportsOfReadsImportPaths proves the scanner sees a named and a
// plain go-xkms pkg/* import, and ignores the SDK and a path in a string.
func TestGoXKMSPkgImportsOfReadsImportPaths(t *testing.T) {
	dir := t.TempDir()
	src := `package x

import (
	"fmt"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/jeremyhahn/go-xkms/pkg/keyversion"
	xkmswebauthn "github.com/jeremyhahn/go-xkms/pkg/webauthn"
)

const s = "github.com/jeremyhahn/go-xkms/pkg/tpm2"

var _ = fmt.Sprint(xkmssdk.KeyVersion{}, keyversion.Version{}, xkmswebauthn.Config{}, s)
`
	path := filepath.Join(dir, "x.go")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	got, err := goXKMSPkgImportsOf(path)
	if err != nil {
		t.Fatalf("goXKMSPkgImportsOf: %v", err)
	}
	want := []string{"github.com/jeremyhahn/go-xkms/pkg/keyversion", "github.com/jeremyhahn/go-xkms/pkg/webauthn"}
	if !slices.Equal(got, want) {
		t.Fatalf("goXKMSPkgImportsOf = %v, want %v", got, want)
	}
}
