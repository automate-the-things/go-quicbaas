//go:build mcp

package mcp

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// caToolGRPCMethods names, for every certificate authority MCP tool, the gRPC
// method that performs the same operation. Each tool must require exactly the
// permission its gRPC method requires in pkg/api/grpc/authz_mapping.go.
var caToolGRPCMethods = map[string]string{
	// go-xkms CAService, re-exported as quicbaas.trustedca.v1.TrustedCAService.
	"xkms.ca.getBundle":   "/quicbaas.trustedca.v1.TrustedCAService/GetCABundle",
	"xkms.ca.getCert":     "/quicbaas.trustedca.v1.TrustedCAService/GetCACertificate",
	"xkms.ca.isRevoked":   "/quicbaas.trustedca.v1.TrustedCAService/IsRevoked",
	"xkms.ca.signCSR":     "/quicbaas.trustedca.v1.TrustedCAService/SignCSR",
	"xkms.ca.issueCert":   "/quicbaas.trustedca.v1.TrustedCAService/IssueCertificate",
	"xkms.ca.revokeCert":  "/quicbaas.trustedca.v1.TrustedCAService/RevokeCertificate",
	"xkms.ca.generateCRL": "/quicbaas.trustedca.v1.TrustedCAService/GenerateCRL",

	// go-xkms TCGCAService verbs on the same gRPC service.
	"xkms.ca.tcg.issueEKCert": "/quicbaas.trustedca.v1.TrustedCAService/IssueEKCertificate",
	"xkms.ca.tcg.issueAKCert": "/quicbaas.trustedca.v1.TrustedCAService/IssueAKCertificate",
	"xkms.ca.tcg.signCSR":     "/quicbaas.trustedca.v1.TrustedCAService/SignTCGCSR",
	"xkms.ca.tcg.enroll":      "/quicbaas.trustedca.v1.TrustedCAService/EnrollDevice",

	// Certificate extension and trust tools.
	"quicbaas_certificate_cross_sign":            "/quicbaas.certificate.v1.CertificateService/CrossSign",
	"quicbaas_certificate_chain":                 "/quicbaas.certificate.v1.CertificateService/Chain",
	"quicbaas_certificate_issue_device_identity": "/quicbaas.certificate.v1.CertificateService/IssueDeviceIdentity",
	"quicbaas_trust_auto_import_aia":             "/quicbaas.certificate.v1.TrustService/AutoImportAIA",
	"quicbaas_trust_publish_dane":                "/quicbaas.certificate.v1.TrustService/PublishDANE",
}

// qrdbToolRow returns the tool's own row in the MCP permission tables: its
// exact entry, or a prefix entry spelled with the tool's full name. A tool that
// would only inherit a shorter prefix has no row of its own.
func qrdbToolRow(tool string) (qrdbToolResource, bool) {
	if row, ok := qrdbToolExactMapping[tool]; ok {
		return row, true
	}
	row, ok := qrdbToolPrefixMapping[tool]
	return row, ok
}

// grpcMethodPermissionsFromSource reads the grpcMethodPermissions table of
// pkg/api/grpc/authz_mapping.go. The table is unexported in another package,
// so the test reads it from the source rather than widening that package's API.
func grpcMethodPermissionsFromSource(t *testing.T) map[string]qrdbToolResource {
	t.Helper()
	path := filepath.Join("..", "grpc", "authz_mapping.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	unquote := func(e ast.Expr) (string, bool) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(lit.Value)
		return s, err == nil
	}
	perms := make(map[string]qrdbToolResource)
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "grpcMethodPermissions" || len(spec.Values) != 1 {
			return true
		}
		table, ok := spec.Values[0].(*ast.CompositeLit)
		if !ok {
			t.Fatalf("grpcMethodPermissions is not a composite literal")
		}
		for _, elt := range table.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			method, ok := unquote(kv.Key)
			if !ok {
				continue
			}
			val, ok := kv.Value.(*ast.CompositeLit)
			if !ok || len(val.Elts) != 2 {
				continue
			}
			resource, ok1 := unquote(val.Elts[0])
			action, ok2 := unquote(val.Elts[1])
			if ok1 && ok2 {
				perms[method] = qrdbToolResource{resource: resource, action: action}
			}
		}
		return false
	})
	if len(perms) == 0 {
		t.Fatalf("no grpcMethodPermissions rows read from %s", path)
	}
	return perms
}

// caParityProblems compares every tool of pairs with its gRPC method and
// returns one line per tool whose row is missing or differs.
func caParityProblems(pairs map[string]string, row func(string) (qrdbToolResource, bool), grpcPerms map[string]qrdbToolResource) []string {
	tools := make([]string, 0, len(pairs))
	for tool := range pairs {
		tools = append(tools, tool)
	}
	sort.Strings(tools)
	var problems []string
	for _, tool := range tools {
		method := pairs[tool]
		want, ok := grpcPerms[method]
		if !ok {
			problems = append(problems, "gRPC method "+method+" (for "+tool+") has no permission row")
			continue
		}
		got, ok := row(tool)
		if !ok {
			problems = append(problems, "MCP tool "+tool+" has no permission row, want "+want.resource+":"+want.action+" as "+method)
			continue
		}
		if got != want {
			problems = append(problems, "MCP tool "+tool+" requires "+got.resource+":"+got.action+", want "+want.resource+":"+want.action+" as "+method)
		}
	}
	return problems
}

// TestCAToolsRequireGRPCPermissions walks every certificate authority MCP tool
// and asserts it requires the same permission as the gRPC method for the same
// operation, both in the permission tables and in the tool list the node's
// module serves.
func TestCAToolsRequireGRPCPermissions(t *testing.T) {
	// Every registered xkms.ca.* tool must have a gRPC counterpart in the table,
	// so a new CA tool cannot land without a parity row.
	for name := range (&ToolRegistry{}).initXKMSHandlers() {
		if strings.HasPrefix(name, "xkms.ca.") {
			if _, ok := caToolGRPCMethods[name]; !ok {
				t.Errorf("CA tool %q has no gRPC counterpart in caToolGRPCMethods", name)
			}
		}
	}

	grpcPerms := grpcMethodPermissionsFromSource(t)
	for _, problem := range caParityProblems(caToolGRPCMethods, qrdbToolRow, grpcPerms) {
		t.Error(problem)
	}

	// The node serves what ModuleTools enumerates: a CA tool missing there is
	// registered by no module.
	enumerated := make(map[string]qrdbToolResource)
	for _, spec := range ModuleTools() {
		enumerated[spec.Name] = qrdbToolResource{resource: spec.Resource, action: spec.Action}
	}
	served := func(tool string) (qrdbToolResource, bool) {
		perm, ok := enumerated[tool]
		return perm, ok
	}
	for _, problem := range caParityProblems(caToolGRPCMethods, served, grpcPerms) {
		t.Errorf("ModuleTools: %s", problem)
	}
}

// TestCAToolsParityReportsMissingRow pins that the parity check fails a CA
// tool that has no permission row.
func TestCAToolsParityReportsMissingRow(t *testing.T) {
	grpcPerms := grpcMethodPermissionsFromSource(t)
	const dropped = "xkms.ca.tcg.enroll"
	without := func(tool string) (qrdbToolResource, bool) {
		if tool == dropped {
			return qrdbToolResource{}, false
		}
		return qrdbToolRow(tool)
	}
	problems := caParityProblems(caToolGRPCMethods, without, grpcPerms)
	if len(problems) != 1 || !strings.Contains(problems[0], dropped) {
		t.Fatalf("parity problems with %s removed = %q, want one line naming it", dropped, problems)
	}
}
