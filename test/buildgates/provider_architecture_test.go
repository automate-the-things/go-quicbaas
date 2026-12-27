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
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SPEC row provider-registry, two rules read from the source tree:
//
//  1. A file that imports a cloud provider's SDK does not build unless one of
//     that provider's build tags is on.
//  2. Core code does not decide by a provider's name.
//
// Both cover the root module and sdk/go. Skipped: test files, which drive a
// provider under its tag or name one as data; generated files, whose source is
// checked where it is written; vendor, node_modules, testdata and hidden
// directories, and nested modules, which are not this repository's code.

// architectureProvider is one provider: the tags that compile its backends in
// (the Makefile's BUILD_TAGS), its SDK's import paths, and the names
// configuration gives the provider and its backends, in lower case.
type architectureProvider struct {
	tags  []string
	sdks  []string
	names []string
}

// architectureProviders holds every provider the rules know. MinIO is left out
// on purpose: its name is being removed from the code by separate work.
var architectureProviders = map[string]architectureProvider{
	"aws": {
		tags:  []string{"awskms", "awss3", "glacier"},
		sdks:  []string{"github.com/aws"},
		names: []string{"aws", "awskms", "aws_kms", "aws-kms", "awss3", "s3", "glacier"},
	},
	"gcp": {
		tags:  []string{"gcpkms", "gcpstorage"},
		sdks:  []string{"cloud.google.com/go", "google.golang.org/api", "github.com/GoogleCloudPlatform"},
		names: []string{"gcp", "gcpkms", "gcp_kms", "gcp-kms", "gcpstorage", "gcs"},
	},
	"azure": {
		tags:  []string{"azurekv", "azureblob", "azurearchive"},
		sdks:  []string{"github.com/Azure", "github.com/AzureAD"},
		names: []string{"azure", "azurekv", "azure_kv", "azure-kv", "azureblob", "azurearchive"},
	},
	"vault": {
		tags:  []string{"vault"},
		sdks:  []string{"github.com/hashicorp/vault"},
		names: []string{"vault"},
	},
}

// notCoreCode lists what the second rule does not read, each a directory or a
// file. A provider's own tagged file is not core code either; providerNameUses
// reads that from the build line.
var notCoreCode = []string{
	// Configuration, which lists the backends an operator can name.
	"pkg/config",
	"pkg/backup/config.go",
	// The registry: the backend types and the tag that compiles each in.
	"pkg/server/backend_resolver.go",
	// Not part of the product: sample programs, build tools, test support.
	"examples",
	"scripts",
	"test",
}

// providerNameException is one place that decides by a provider's name today.
type providerNameException struct {
	file, name, reason string
}

// providerNameExceptions only gets shorter: an entry whose file no longer
// decides by the name fails the gate until it is removed.
var providerNameExceptions = []providerNameException{
	{"cmd/quicbaas/backup_storage.go", "azure", "the CLI builds each backup store's settings from its own flags"},
	{"cmd/quicbaas/backup_storage.go", "gcs", "the CLI builds each backup store's settings from its own flags"},
	{"cmd/quicbaas/backup_storage.go", "s3", "the CLI builds each backup store's settings from its own flags"},
	{"cmd/quicbaas/iam_federation.go", "azure", "a sign-in preset for an identity provider, not a backend"},
	{"cmd/quicbaasd/canonical.go", "awskms", "the init flag's list of barrier strategies"},
	{"cmd/quicbaasd/canonical.go", "azurekv", "the init flag's list of barrier strategies"},
	{"cmd/quicbaasd/canonical.go", "gcpkms", "the init flag's list of barrier strategies"},
	{"cmd/quicbaasd/canonical.go", "vault", "the init flag's list of barrier strategies"},
	{"pkg/api/grpc/server_objectstorage.go", "azure", "converts the backend type to its closed proto enum"},
	{"pkg/api/grpc/server_objectstorage.go", "gcs", "converts the backend type to its closed proto enum"},
	{"pkg/api/grpc/server_objectstorage.go", "s3", "converts the backend type to its closed proto enum"},
	{"pkg/backup/storage_local.go", "azure", "refuses credentials the storage library would ignore"},
	{"pkg/backup/storage_local.go", "s3", "checks the session token and endpoint the storage library does not"},
	{"pkg/security/encryption.go", "awskms", "the keyring names the initializer each key provider needs"},
	{"pkg/security/encryption.go", "azurekv", "the keyring names the initializer each key provider needs"},
	{"pkg/security/encryption.go", "gcpkms", "the keyring names the initializer each key provider needs"},
	{"pkg/security/encryption.go", "vault", "the keyring names the initializer each key provider needs"},
	{"pkg/service/objectstorage_backend_settings.go", "azure", "the settings each backend reads, until a capability descriptor gives them"},
	{"pkg/service/objectstorage_backend_settings.go", "gcs", "the settings each backend reads, until a capability descriptor gives them"},
	{"pkg/service/objectstorage_backend_settings.go", "s3", "the settings each backend reads, until a capability descriptor gives them"},
	{"sdk/go/transport/internal/osadminconv/convert.go", "azure", "converts the wire name to the SDK's closed enum"},
	{"sdk/go/transport/internal/osadminconv/convert.go", "gcs", "converts the wire name to the SDK's closed enum"},
	{"sdk/go/transport/internal/osadminconv/convert.go", "s3", "converts the wire name to the SDK's closed enum"},
}

// parseArchitectureSource parses name (or src, when non-nil) with comments.
func parseArchitectureSource(name string, src any) (*ast.File, error) {
	return parser.ParseFile(token.NewFileSet(), name, src, parser.ParseComments|parser.SkipObjectResolution)
}

// architectureSources parses every file the rules read, keyed by its path from
// the repository root.
func architectureSources(t *testing.T) map[string]*ast.File {
	t.Helper()
	files := map[string]*ast.File{}
	for _, name := range sourceFiles(t, ".go", ".", "sdk/go") {
		if strings.HasSuffix(name, "_test.go") || strings.Contains("/"+name, "/node_modules/") {
			continue
		}
		file, err := parseArchitectureSource(filepath.Join(repoRoot, name), nil)
		require.NoError(t, err)
		if !ast.IsGenerated(file) {
			files[name] = file
		}
	}
	return files
}

// buildLine returns the file's //go:build expression, or nil without one.
func buildLine(file *ast.File) (constraint.Expr, error) {
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		for _, comment := range group.List {
			if constraint.IsGoBuild(comment.Text) {
				return constraint.Parse(comment.Text)
			}
		}
	}
	return nil, nil
}

// constraintTags adds every tag expr names to tags.
func constraintTags(expr constraint.Expr, tags map[string]bool) {
	switch e := expr.(type) {
	case *constraint.TagExpr:
		tags[e.Tag] = true
	case *constraint.NotExpr:
		constraintTags(e.X, tags)
	case *constraint.AndExpr:
		constraintTags(e.X, tags)
		constraintTags(e.Y, tags)
	case *constraint.OrExpr:
		constraintTags(e.X, tags)
		constraintTags(e.Y, tags)
	}
}

// needsProviderTag reports whether expr is false for every setting of its
// other tags while all of the provider's tags are off. A file without a build
// line (nil) always builds.
func needsProviderTag(expr constraint.Expr, providerTags []string) bool {
	if expr == nil {
		return false
	}
	free := map[string]bool{}
	constraintTags(expr, free)
	for _, tag := range providerTags {
		delete(free, tag)
	}
	others := make([]string, 0, len(free))
	for tag := range free {
		others = append(others, tag)
	}
	on := map[string]bool{}
	var builds func(i int) bool
	builds = func(i int) bool {
		if i == len(others) {
			return expr.Eval(func(tag string) bool { return on[tag] })
		}
		for _, value := range []bool{false, true} {
			on[others[i]] = value
			if builds(i + 1) {
				return true
			}
		}
		return false
	}
	return !builds(0)
}

// untaggedSDKImports reports each cloud SDK import of a file that can build
// with the provider's tags off.
func untaggedSDKImports(name string, file *ast.File) ([]string, error) {
	expr, err := buildLine(file)
	if err != nil {
		return nil, fmt.Errorf("%s: build line: %w", name, err)
	}
	var problems []string
	for _, spec := range file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: import %s: %w", name, spec.Path.Value, err)
		}
		for _, id := range sortedProviders() {
			provider := architectureProviders[id]
			for _, sdk := range provider.sdks {
				if (imported == sdk || strings.HasPrefix(imported, sdk+"/")) && !needsProviderTag(expr, provider.tags) {
					problems = append(problems, fmt.Sprintf("%s imports %s: its build line must need one of the tags %s",
						name, imported, strings.Join(provider.tags, ", ")))
				}
			}
		}
	}
	return problems, nil
}

func sortedProviders() []string {
	ids := make([]string, 0, len(architectureProviders))
	for id := range architectureProviders {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// decisionLiteral returns the string literal expr is, in parentheses or in a
// conversion such as BackendType("s3") or not, and whether it is one.
func decisionLiteral(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return decisionLiteral(e.X)
	case *ast.CallExpr:
		if len(e.Args) == 1 {
			return decisionLiteral(e.Args[0])
		}
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			value, err := strconv.Unquote(e.Value)
			return value, err == nil
		}
	}
	return "", false
}

// providerNameUses returns, sorted and once each, the provider names the file
// decides by: a literal compared with == or != or strings.EqualFold, a switch
// case, a key of a map literal, or a map index. Any other literal (a message,
// a list, a struct tag) and every comment is ignored, and so is a comparison
// with a named constant. A name of a provider whose tag the file needs is
// that provider's own.
func providerNameUses(name string, file *ast.File) ([]string, error) {
	expr, err := buildLine(file)
	if err != nil {
		return nil, fmt.Errorf("%s: build line: %w", name, err)
	}
	foreign := map[string]bool{}
	for _, provider := range architectureProviders {
		if needsProviderTag(expr, provider.tags) {
			continue
		}
		for _, providerName := range provider.names {
			foreign[providerName] = true
		}
	}
	used := map[string]bool{}
	check := func(exprs ...ast.Expr) {
		for _, e := range exprs {
			if value, ok := decisionLiteral(e); ok && foreign[strings.ToLower(value)] {
				used[strings.ToLower(value)] = true
			}
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.BinaryExpr:
			if n.Op == token.EQL || n.Op == token.NEQ {
				check(n.X, n.Y)
			}
		case *ast.CallExpr:
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "EqualFold" {
				check(n.Args...)
			}
		case *ast.CaseClause:
			check(n.List...)
		case *ast.KeyValueExpr:
			// Only a map literal can have a string for a key.
			check(n.Key)
		case *ast.IndexExpr:
			check(n.Index)
		}
		return true
	})
	uses := make([]string, 0, len(used))
	for providerName := range used {
		uses = append(uses, providerName)
	}
	sort.Strings(uses)
	return uses, nil
}

// isCoreCode reports whether the second rule reads the file.
func isCoreCode(name string) bool {
	for _, path := range notCoreCode {
		if name == path || strings.HasPrefix(name, path+"/") {
			return false
		}
	}
	return true
}

// providerNameProblems reports every use without an exception, and every
// exception without a use, a reason, or listed twice.
func providerNameProblems(uses map[string][]string, exceptions []providerNameException) []string {
	type place struct{ file, name string }
	listed := map[place]bool{}
	live := map[place]bool{}
	var problems []string
	for _, e := range exceptions {
		p := place{e.file, e.name}
		if listed[p] {
			problems = append(problems, fmt.Sprintf("%s %q is listed twice", e.file, e.name))
		}
		if e.reason == "" {
			problems = append(problems, fmt.Sprintf("%s %q is listed without a reason", e.file, e.name))
		}
		listed[p] = true
	}
	for _, file := range sortedKeys(uses) {
		for _, name := range uses[file] {
			p := place{file, name}
			live[p] = true
			if !listed[p] {
				problems = append(problems, fmt.Sprintf(
					"%s decides by the provider name %q: ask the provider's registration instead", file, name))
			}
		}
	}
	for _, e := range exceptions {
		if !live[place{e.file, e.name}] {
			problems = append(problems, fmt.Sprintf(
				"%s no longer decides by %q: remove its entry from providerNameExceptions", e.file, e.name))
		}
	}
	return problems
}

func TestProviderSDKImportsNeedTheirTag(t *testing.T) {
	files := architectureSources(t)
	// A walk that misses either module proves nothing.
	require.Contains(t, files, "pkg/objectstore/objectstore.go")
	require.Contains(t, files, "sdk/go/transport/internal/osadminconv/convert.go")
	for name, file := range files {
		problems, err := untaggedSDKImports(name, file)
		require.NoError(t, err)
		for _, problem := range problems {
			t.Error(problem)
		}
	}
}

func TestProviderNamesStayOutOfCoreCode(t *testing.T) {
	uses := map[string][]string{}
	for name, file := range architectureSources(t) {
		if !isCoreCode(name) {
			continue
		}
		names, err := providerNameUses(name, file)
		require.NoError(t, err)
		if len(names) > 0 {
			uses[name] = names
		}
	}
	for _, problem := range providerNameProblems(uses, providerNameExceptions) {
		t.Error(problem)
	}
}

// TestProviderTagsAreTheMakefiles: the tags the rules accept are the cloud
// tags the Makefile composes, and Vault's.
func TestProviderTagsAreTheMakefiles(t *testing.T) {
	var tags []string
	for _, provider := range architectureProviders {
		tags = append(tags, provider.tags...)
	}
	assert.ElementsMatch(t, append([]string{"vault"}, cloudTags...), tags)
}

func TestProviderSDKImportRule(t *testing.T) {
	const (
		awsSDK   = "github.com/aws/aws-sdk-go-v2/service/kms"
		gcpSDK   = "cloud.google.com/go/kms/apiv1"
		gcpAPI   = "google.golang.org/api/option"
		azureSDK = "github.com/Azure/azure-sdk-for-go/sdk/azcore"
		vaultSDK = "github.com/hashicorp/vault/api"
	)
	tests := []struct {
		name, build, imported string
		bad                   bool
	}{
		{"aws tagged", "//go:build awskms", awsSDK, false},
		{"aws untagged", "", awsSDK, true},
		{"gcp tagged", "//go:build gcpkms", gcpSDK, false},
		{"gcp untagged", "", gcpSDK, true},
		{"gcp api tagged", "//go:build gcpstorage", gcpAPI, false},
		{"gcp api untagged", "", gcpAPI, true},
		{"azure tagged", "//go:build azurekv", azureSDK, false},
		{"azure untagged", "", azureSDK, true},
		{"vault tagged", "//go:build vault", vaultSDK, false},
		{"vault untagged", "", vaultSDK, true},
		{"tag and another", "//go:build linux && awskms", awsSDK, false},
		{"tag or another", "//go:build linux || awskms", awsSDK, true},
		{"two tags of the provider", "//go:build awskms || awss3", awsSDK, false},
		{"negated tag", "//go:build !awskms", awsSDK, true},
		{"another provider's tag", "//go:build gcpkms", awsSDK, true},
		{"builds only with a mix of other tags", "//go:build awskms || (linux && !cgo)", awsSDK, true},
		{"tag named in a comment only", "// build with -tags awskms", awsSDK, true},
		{"path that only starts alike", "", "google.golang.org/apiextensions", false},
		{"other hashicorp module", "", "github.com/hashicorp/go-msgpack/v2/codec", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := parseArchitectureSource("src.go", tt.build+"\n\npackage p\n\nimport _ \""+tt.imported+"\"\n")
			require.NoError(t, err)
			problems, err := untaggedSDKImports("src.go", file)
			require.NoError(t, err)
			if !tt.bad {
				assert.Empty(t, problems)
				return
			}
			require.Len(t, problems, 1)
			assert.Contains(t, problems[0], "src.go imports "+tt.imported)
		})
	}

	file, err := parseArchitectureSource("src.go", "//go:build awskms &&\n\npackage p\n")
	require.NoError(t, err)
	_, err = untaggedSDKImports("src.go", file)
	require.Error(t, err, "a build line that does not parse is an error, not a pass")
}

func TestProviderNameRule(t *testing.T) {
	tests := []struct {
		name, build, body string
		want              []string
	}{
		{"equal", "", `var x = b == "s3"`, []string{"s3"}},
		{"equal, another name", "", `var x = b == "local"`, nil},
		{"not equal, literal first", "", `var x = "gcs" != b`, []string{"gcs"}},
		{"not equal, another name", "", `var x = "local" != b`, nil},
		{"upper case", "", `var x = b == "AWS"`, []string{"aws"}},
		{"conversion", "", `var x = b == Backend(("azure"))`, []string{"azure"}},
		{"fold", "", `var x = strings.EqualFold(b, "vault")`, []string{"vault"}},
		{"fold, another name", "", `var x = strings.EqualFold(b, "local")`, nil},
		{"case", "", `func f() { switch b { case "local", "awskms": } }`, []string{"awskms"}},
		{"case, another name", "", `func f() { switch b { case "local", "tpm2": } }`, nil},
		{"map key", "", `var x = map[string]bool{"gcpkms": true, "azurekv": true}`, []string{"azurekv", "gcpkms"}},
		{"map key, another name", "", `var x = map[string]bool{"local": true}`, nil},
		{"map index", "", `var x = m["glacier"]`, []string{"glacier"}},
		{"map index, another name", "", `var x = m["local"]`, nil},
		{"map value", "", `var x = map[string]string{"example": "s3"}`, nil},
		{"message", "", `var x = errors.New("s3")`, nil},
		{"comment", "", `var x = b == c // "s3"`, nil},
		{"struct field and tag", "", "type T struct { S3 string `json:\"s3\"` }\nvar x = T{S3: \"s3\"}", nil},
		{"longer text", "", `var x = b == "s3 is down"`, nil},
		{"own tagged file", "//go:build awskms", `var x = b == "awskms"`, nil},
		{"another provider's tagged file", "//go:build gcpkms", `var x = b == "awskms"`, []string{"awskms"}},
		{"file of the build without the tag", "//go:build !awskms", `var x = b == "awskms"`, []string{"awskms"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := parseArchitectureSource("src.go", tt.build+"\n\npackage p\n\n"+tt.body+"\n")
			require.NoError(t, err)
			got, err := providerNameUses("src.go", file)
			require.NoError(t, err)
			assert.ElementsMatch(t, tt.want, got)
		})
	}
}

func TestProviderNameProblems(t *testing.T) {
	listed := providerNameException{"pkg/a/a.go", "s3", "why"}
	uses := map[string][]string{"pkg/a/a.go": {"s3"}}
	tests := []struct {
		name       string
		uses       map[string][]string
		exceptions []providerNameException
		want       string
	}{
		{"listed", uses, []providerNameException{listed}, ""},
		{"not listed", uses, nil, `pkg/a/a.go decides by the provider name "s3"`},
		{"another name in a listed file", map[string][]string{"pkg/a/a.go": {"gcs", "s3"}},
			[]providerNameException{listed}, `pkg/a/a.go decides by the provider name "gcs"`},
		{"stale", nil, []providerNameException{listed}, `pkg/a/a.go no longer decides by "s3"`},
		{"twice", uses, []providerNameException{listed, listed}, `pkg/a/a.go "s3" is listed twice`},
		{"no reason", uses, []providerNameException{{"pkg/a/a.go", "s3", ""}}, `pkg/a/a.go "s3" is listed without a reason`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := providerNameProblems(tt.uses, tt.exceptions)
			if tt.want == "" {
				assert.Empty(t, problems)
				return
			}
			require.Len(t, problems, 1)
			assert.Contains(t, problems[0], tt.want)
		})
	}
}

func TestProviderCoreCode(t *testing.T) {
	for name, want := range map[string]bool{
		"pkg/security/encryption.go":       true,
		"sdk/go/client/client.go":          true,
		"cmd/quicbaas/main.go":             true,
		"pkg/configuration/x.go":           true,
		"pkg/backup/storage_local.go":      true,
		"pkg/config/storage.go":            false,
		"pkg/backup/config.go":             false,
		"pkg/server/backend_resolver.go":   false,
		"examples/client/lease/main.go":    false,
		"scripts/cloudfreedeps/main.go":    false,
		"test/integration/harness/main.go": false,
	} {
		assert.Equal(t, want, isCoreCode(name), name)
	}
}
