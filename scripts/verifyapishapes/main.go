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

// Command verifyapishapes verifies that the QuicBaaS TypeScript
// Barrier*/Ceremony*/Bootstrap* types match the go-qrdb canonical Go
// counterparts, by name and field by field.
//
// Every Go type needs a TypeScript counterpart of the same name, after the
// naming conventions in this file. For each such pair the JSON fields are
// compared: a field on one side only, a field of another type, and a response
// field that is optional on one side only are findings. In a request a field may
// be optional or required on either side. A difference that is meant has an entry
// in meantDifferences, which excuses that one difference of that one field.
//
// What it does not compare: a Go type without one of the prefixes above, such as
// the ClaimCert* types of the ceremony, and a type in knownUnmirrored.
//
// A declaration of a pair this command cannot read is a tool error, never a pass.
//
// GO-QRDB IS RESOLVED FROM THE MODULE GRAPH, NOT FROM A PATH. The shell gate
// this replaces defaulted its two Go inputs to an absolute NFS path on one
// developer's machine and exited 0 when that path was absent, so on every host
// that is not that one
// lab machine — which is every host, including CI — it had never compared
// anything and reported a pass (go-quicbaas#942). go-qrdb's SDK is a module this
// repository requires, so `go list -m` knows exactly where it is wherever the
// build works, and there is nothing left to default. A module that cannot be
// resolved is a typed error naming what is missing; it is never a skip.
//
// EXIT: 0 every Go type is mirrored with its fields · 1 one is not · 2 the gate
// could not run.
package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

// qrdbSDKModule is the module that owns the canonical barrier, ceremony and
// bootstrap transport types.
const qrdbSDKModule = "github.com/jeremyhahn/go-qrdb/sdk/go"

// qrdbTypeFiles are the files within that module the canonical names live in,
// relative to the module root.
var qrdbTypeFiles = []string{
	"transport/barrier_types.go",
	"transport/ceremony_types.go",
}

// defaultTSTypes is the TypeScript surface under test, relative to the
// repository root.
const defaultTSTypes = "sdk/typescript/src/types.ts"

// The prefixes of the type names each side is read for.
var (
	goPrefixes = []string{"Barrier", "Ceremony", "Bootstrap", "EnrollExternalOfficer"}
	tsPrefixes = []string{"Barrier", "Ceremony", "Bootstrap"}
)

// namingDrift normalizes the naming-convention differences between Go and
// TypeScript that are conventions rather than drift. The Go upstream uses the
// verbose `BarrierInitializeShamir*` while the TS SDK spelled it `BarrierShamir*`
// until #1830 removed the verb from the TS SDK (go-qrdb still declares it),
// and the ceremony officer is a bare `CeremonyOfficer` downstream. Both sides are
// collapsed to the same comparable form.
var namingDrift = []struct {
	from string
	to   string
}{
	{from: "BarrierInitializeShamir", to: "BarrierShamir"},
	{from: "CeremonyOfficerRequest", to: "CeremonyOfficer"},
}

// goPrefixRewrites make a Go name comparable before normalization. go-qrdb
// declares the external-officer enrollment types without the Ceremony prefix the
// TS SDK gives them.
var goPrefixRewrites = []struct {
	from string
	to   string
}{
	{from: "EnrollExternalOfficer", to: "CeremonyEnrollExternalOfficer"},
}

// knownUnmirrored are canonical Go names with no TypeScript counterpart that are
// NOT drift, plus the ones that are drift and are tracked rather than silenced.
//
// EVERY ENTRY IS A NAME NOBODY IS CHECKING, so every entry carries a reason.
// Today they are all upstream concepts the TS SDK represents inline through
// BarrierStatusResponse and CeremonyStatusResponse, or forms left over from
// normalization.
var knownUnmirrored = map[string]string{
	"CeremonyOfficer":          "represented inline in CeremonyStatusResponse",
	"EnrollExternalOfficer":    "prefixed form is what the TS SDK exports",
	"BarrierShamir":            "go-qrdb still declares BarrierInitializeShamir; the TS SDK dropped it (#1830)",
	"BarrierShamirRequest":     "go-qrdb still declares BarrierInitializeShamirRequest; the TS SDK dropped it (#1830)",
	"BarrierShamirResponse":    "go-qrdb still declares BarrierInitializeShamirResponse; the TS SDK dropped it (#1830)",
	"BarrierInitialize":        "TS SDK spells the verb BarrierInit",
	"BarrierInitializeRequest": "TS SDK exports it as BarrierInitRequest",
}

// fieldOf names one JSON field of a Go type.
type fieldOf struct {
	goType string
	field  string
}

// meantDifference is one difference between the sides that is intended: the
// finding as it is reported, and why it stays.
type meantDifference struct {
	difference string
	reason     string
}

// meantDifferences are the intended differences. An entry excuses only the
// difference it states; any other finding on the same field still fails.
var meantDifferences = map[fieldOf]meantDifference{
	{"BarrierUnsealRequest", "secret"}: {
		difference: "Go has string, TypeScript has Uint8Array",
		reason:     "the SDK takes the credential as bytes and its REST client writes the base64 string",
	},
	{"BarrierEnableEncryptionRequest", "passphrase"}: {
		difference: "Go has string, TypeScript has Uint8Array",
		reason:     "the SDK takes the credential as bytes and its REST client writes the base64 string",
	},
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// ModuleResolveError reports that the go-qrdb SDK module could not be located.
type ModuleResolveError struct {
	Module string
	Output string
	Err    error
}

func (e *ModuleResolveError) Error() string {
	msg := "cannot locate module " + e.Module + " (is it in go.mod, and has it been downloaded?): " + e.Err.Error()
	if trimmed := strings.TrimSpace(e.Output); trimmed != "" {
		msg += " (" + trimmed + ")"
	}
	return msg
}

func (e *ModuleResolveError) Unwrap() error { return e.Err }

// EmptyTypeSetError reports that a side of the comparison yielded no names. An
// empty set makes every comparison vacuously true, which is the shape of a gate
// that has stopped reading its input.
type EmptyTypeSetError struct {
	Side   string
	Source string
}

func (e *EmptyTypeSetError) Error() string {
	return "extracted no " + e.Side + " types from " + e.Source + "; the extraction has stopped matching the source"
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verifyapishapes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "repository root holding the TypeScript SDK")
	qrdbDir := fs.String("qrdb-dir", "", "go-qrdb sdk/go module root (default: resolved from the module graph)")
	tsTypes := fs.String("ts-types", "", "TypeScript types file (default: "+defaultTSTypes+" under -root)")
	if err := fs.Parse(args); err != nil {
		return gate.ExitToolError
	}

	dir := *qrdbDir
	if dir == "" {
		resolved, err := resolveModuleDir(*root, qrdbSDKModule)
		if err != nil {
			fmt.Fprintln(stderr, "verify-api-shapes FAIL:", err)
			return gate.ExitToolError
		}
		dir = resolved
	}
	tsPath := *tsTypes
	if tsPath == "" {
		tsPath = *root + string(os.PathSeparator) + defaultTSTypes
	}

	canonical, err := readGo(dir)
	if err != nil {
		fmt.Fprintln(stderr, "verify-api-shapes FAIL:", err)
		return gate.ExitToolError
	}
	mirror, err := readTS(tsPath)
	if err != nil {
		fmt.Fprintln(stderr, "verify-api-shapes FAIL:", err)
		return gate.ExitToolError
	}
	findings, err := fieldFindings(canonical, mirror)
	if err != nil {
		fmt.Fprintln(stderr, "verify-api-shapes FAIL:", err)
		return gate.ExitToolError
	}

	// The TS surface may be a strict superset of the Go surface — the QuicBaaS
	// SDK adds local convenience aliases — but any Go type with no TS
	// counterpart after normalization is drift.
	mirrored := map[string]bool{}
	for _, name := range mirror.names() {
		mirrored[normalize(name)] = true
	}
	var missing []string
	for _, name := range canonical.names() {
		name = normalize(name)
		if mirrored[name] {
			continue
		}
		if _, known := knownUnmirrored[name]; known {
			continue
		}
		missing = append(missing, name)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		fmt.Fprintln(stdout, "verify-api-shapes FAIL: Go types missing from TypeScript SDK:")
		for _, name := range missing {
			fmt.Fprintln(stdout, "  "+name)
		}
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "Add the type to sdk/typescript/src/types.ts, or — if the concept is genuinely")
		fmt.Fprintln(stdout, "unrepresentable downstream — record it in knownUnmirrored in")
		fmt.Fprintln(stdout, "scripts/verifyapishapes/main.go with the reason and the issue that owns it.")
	}
	if len(findings) > 0 {
		fmt.Fprintln(stdout, "verify-api-shapes FAIL: fields that differ between Go and the TypeScript SDK:")
		for _, finding := range findings {
			fmt.Fprintln(stdout, "  "+finding)
		}
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, "Correct sdk/typescript/src/types.ts to what the server sends, or — if the")
		fmt.Fprintln(stdout, "difference is meant — record it in meantDifferences in")
		fmt.Fprintln(stdout, "scripts/verifyapishapes/main.go with the reason.")
	}
	if len(missing) > 0 || len(findings) > 0 {
		return gate.ExitFindings
	}

	fmt.Fprintln(stdout, "verify-api-shapes OK: every Go barrier/ceremony/bootstrap type is mirrored in the TypeScript SDK, field by field")
	return gate.ExitClean
}

// resolveModuleDir asks the go tool where a required module's source is. This is
// what replaces the lab mount point: the answer is correct on a developer's
// machine, in a container and on a runner, and it is an error rather than an
// empty string when the module is not there.
func resolveModuleDir(root, module string) (string, error) {
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", module)
	cmd.Dir = root
	// The go tool's own complaint belongs in the error, not on the terminal
	// alongside it.
	var complaint strings.Builder
	cmd.Stderr = &complaint
	out, err := cmd.Output()
	if err != nil {
		return "", &ModuleResolveError{Module: module, Output: complaint.String(), Err: err}
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", &gate.MissingInputError{
			Input: "module " + module,
			Why:   "the go tool resolved it to no directory, so the canonical Go types cannot be read",
		}
	}
	return dir, nil
}

// goTypes returns the canonical Go type names, with the prefix rewrites applied
// that make them comparable with the TypeScript surface.
func goTypes(moduleDir string) ([]string, error) {
	source, err := readGo(moduleDir)
	if err != nil {
		return nil, err
	}
	return source.names(), nil
}

// tsTypesFrom returns the exported TypeScript type names under test.
func tsTypesFrom(path string) ([]string, error) {
	source, err := readTS(path)
	if err != nil {
		return nil, err
	}
	return source.names(), nil
}

// UnreadableError reports a declaration of a compared pair that this command
// cannot read. What was not read was not compared.
type UnreadableError struct {
	Where string
	What  string
}

func (e *UnreadableError) Error() string { return "cannot read " + e.Where + ": " + e.What }

// field is one JSON field as either side declares it, with its type written the
// TypeScript way.
type field struct {
	name     string
	typ      string
	optional bool
}

// fieldFindings compares the fields of every Go type with each TypeScript type
// it is matched with by name, and returns the differences, sorted.
func fieldFindings(canonical *goSource, mirror *tsSource) ([]string, error) {
	var findings []string
	for _, goName := range canonical.compared {
		for _, tsName := range mirror.exported {
			if normalize(tsName) != normalize(rewriteGoPrefix(goName)) {
				continue
			}
			if _, isStruct := canonical.decls[goName].(*ast.StructType); !isStruct {
				goType, err := canonical.typeOf(canonical.decls[goName])
				if err != nil {
					return nil, &UnreadableError{Where: "Go type " + goName, What: err.Error()}
				}
				tsType, err := (&tsReader{source: mirror, name: tsName}).named(tsName)
				if err != nil {
					return nil, err
				}
				if goType != tsType {
					findings = append(findings, tsName+": Go has "+goType+", TypeScript has "+tsType)
				}
				continue
			}
			goFields, err := canonical.fields(goName)
			if err != nil {
				return nil, err
			}
			tsFields, err := mirror.fields(tsName)
			if err != nil {
				return nil, err
			}
			for _, d := range compareFields(goFields, tsFields, strings.HasSuffix(goName, "Request")) {
				if meant, ok := meantDifferences[fieldOf{goName, d.field}]; ok && meant.difference == d.text {
					continue
				}
				findings = append(findings, tsName+"."+d.field+": "+d.text)
			}
		}
	}
	return sortUnique(findings), nil
}

// difference is one finding on one field.
type difference struct {
	field string
	text  string
}

// compareFields returns what differs between the two declarations of one
// payload. A request may declare a field optional on one side only: the server
// reads a field left out as its zero value.
func compareFields(goFields, tsFields []field, request bool) []difference {
	var out []difference
	add := func(name, text string) { out = append(out, difference{name, text}) }
	byName := func(fields []field, name string) int {
		return slices.IndexFunc(fields, func(f field) bool { return f.name == name })
	}
	for _, g := range goFields {
		i := byName(tsFields, g.name)
		if i < 0 {
			add(g.name, "only in Go")
			continue
		}
		t := tsFields[i]
		if g.typ != t.typ {
			add(g.name, "Go has "+g.typ+", TypeScript has "+t.typ)
		}
		switch {
		case request || g.optional == t.optional:
		case g.optional:
			add(g.name, "Go may leave it out, TypeScript requires it")
		default:
			add(g.name, "Go always sends it, TypeScript has it optional")
		}
	}
	for _, t := range tsFields {
		if byName(goFields, t.name) < 0 {
			add(t.name, "only in TypeScript")
		}
	}
	return out
}

// goSource is the type declarations of the canonical Go files.
type goSource struct {
	decls map[string]ast.Expr
	// compared are the declared names this command compares, sorted.
	compared []string
}

// readGo parses the canonical Go files.
func readGo(moduleDir string) (*goSource, error) {
	out := &goSource{decls: map[string]ast.Expr{}}
	for _, rel := range qrdbTypeFiles {
		path := moduleDir + string(os.PathSeparator) + rel
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, &gate.MissingInputError{
				Input: path,
				Why:   "it holds the canonical barrier/ceremony type names this gate compares against",
			}
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, raw, parser.SkipObjectResolution)
		if err != nil {
			return nil, &UnreadableError{Where: path, What: err.Error()}
		}
		for _, decl := range file.Decls {
			general, ok := decl.(*ast.GenDecl)
			if !ok || general.Tok != token.TYPE {
				continue
			}
			for _, spec := range general.Specs {
				declared, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				out.decls[declared.Name.Name] = declared.Type
				if hasPrefix(declared.Name.Name, goPrefixes) {
					out.compared = append(out.compared, declared.Name.Name)
				}
			}
		}
	}
	out.compared = sortUnique(out.compared)
	if len(out.compared) == 0 {
		return nil, &EmptyTypeSetError{Side: "Go", Source: moduleDir}
	}
	return out, nil
}

// names are the compared names as the TypeScript surface prefixes them.
func (g *goSource) names() []string {
	out := make([]string, 0, len(g.compared))
	for _, name := range g.compared {
		out = append(out, rewriteGoPrefix(name))
	}
	return sortUnique(out)
}

// fields returns the JSON fields of a struct, those of embedded structs
// included.
func (g *goSource) fields(name string) ([]field, error) {
	declared, ok := g.decls[name].(*ast.StructType)
	if !ok {
		return nil, &UnreadableError{Where: "Go type " + name, What: "it is not a struct declared in the canonical files"}
	}
	var own, promoted []field
	for _, f := range declared.Fields.List {
		var tag string
		if f.Tag != nil {
			raw, err := strconv.Unquote(f.Tag.Value)
			if err != nil {
				return nil, &UnreadableError{Where: "Go type " + name, What: "the tag " + f.Tag.Value}
			}
			tag = reflect.StructTag(raw).Get("json")
		}
		if tag == "-" {
			continue
		}
		jsonName, options, _ := strings.Cut(tag, ",")
		if len(f.Names) == 0 && jsonName == "" {
			embedded := f.Type
			if star, ok := embedded.(*ast.StarExpr); ok {
				embedded = star.X
			}
			ident, ok := embedded.(*ast.Ident)
			if !ok {
				return nil, &UnreadableError{Where: "Go type " + name, What: "an embedded type of another package"}
			}
			inner, err := g.fields(ident.Name)
			if err != nil {
				return nil, err
			}
			promoted = append(promoted, inner...)
			continue
		}
		names := []string{jsonName}
		if len(f.Names) > 0 {
			names = names[:0]
			for _, n := range f.Names {
				switch {
				case !n.IsExported():
				case jsonName == "":
					names = append(names, n.Name)
				default:
					names = append(names, jsonName)
				}
			}
		}
		if len(names) == 0 {
			continue
		}
		flags := strings.Split(options, ",")
		optional := slices.Contains(flags, "omitempty") || slices.Contains(flags, "omitzero")
		typ, err := g.typeOf(f.Type)
		if err != nil {
			return nil, &UnreadableError{Where: "Go field " + name + "." + names[0], What: err.Error()}
		}
		if slices.Contains(flags, "string") {
			typ = "string"
		}
		if _, pointer := f.Type.(*ast.StarExpr); pointer && !optional {
			typ += " | null"
		}
		for _, n := range names {
			own = append(own, field{name: n, typ: typ, optional: optional})
		}
	}
	// A field of the struct itself hides one of the same name it embeds.
	for _, p := range promoted {
		if !slices.ContainsFunc(own, func(f field) bool { return f.name == p.name }) {
			own = append(own, p)
		}
	}
	return own, nil
}

// typeOf writes the JSON form of a Go type the TypeScript way.
func (g *goSource) typeOf(expr ast.Expr) (string, error) {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return g.typeOf(t.X)
	case *ast.ArrayType:
		if item, ok := t.Elt.(*ast.Ident); ok && t.Len == nil && (item.Name == "byte" || item.Name == "uint8") {
			return "string", nil // encoding/json writes base64
		}
		item, err := g.typeOf(t.Elt)
		return arrayOf(item), err
	case *ast.MapType:
		key, err := g.typeOf(t.Key)
		if err != nil {
			return "", err
		}
		if key != "string" {
			return "", fmt.Errorf("a map with %s keys", key)
		}
		value, err := g.typeOf(t.Value)
		return recordOf(value), err
	case *ast.SelectorExpr:
		if pkg, ok := t.X.(*ast.Ident); ok && pkg.Name == "time" && t.Sel.Name == "Time" {
			return "string", nil
		}
	case *ast.Ident:
		switch t.Name {
		case "string":
			return "string", nil
		case "bool":
			return "boolean", nil
		case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64",
			"byte", "rune", "float32", "float64":
			return "number", nil
		}
		if declared, ok := g.decls[t.Name]; ok {
			if _, isStruct := declared.(*ast.StructType); isStruct {
				return normalize(rewriteGoPrefix(t.Name)), nil
			}
			return g.typeOf(declared)
		}
		return "", fmt.Errorf("the type %s is not declared in the canonical files", t.Name)
	}
	return "", fmt.Errorf("a type of the form %T", expr)
}

func arrayOf(item string) string {
	if strings.Contains(item, "|") {
		item = "(" + item + ")"
	}
	return item + "[]"
}

func recordOf(value string) string { return "Record<string, " + value + ">" }

// tsToken is one token of a TypeScript source. Strings keep their quotes.
type tsToken struct {
	text string
	line int
}

// tsTokens splits a TypeScript source into tokens, without its comments.
func tsTokens(path, src string) ([]tsToken, error) {
	var out []tsToken
	line := 1
	unterminated := func(what string) error {
		return &UnreadableError{Where: path + ":" + strconv.Itoa(line), What: what + " that does not end"}
	}
	for i := 0; i < len(src); {
		rest := src[i:]
		size := 1
		switch c := src[i]; {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
		case strings.HasPrefix(rest, "//"):
			if size = strings.IndexByte(rest, '\n'); size < 0 {
				size = len(rest)
			}
		case strings.HasPrefix(rest, "/*"):
			end := strings.Index(rest[2:], "*/")
			if end < 0 {
				return nil, unterminated("a comment")
			}
			size = end + 4
		case c == '\'' || c == '"' || c == '`':
			for size < len(rest) && rest[size] != c {
				if rest[size] == '\\' {
					size++
				}
				if size < len(rest) && rest[size] == '\n' && c != '`' {
					return nil, unterminated("a string")
				}
				size++
			}
			if size >= len(rest) {
				return nil, unterminated("a string")
			}
			size++
			out = append(out, tsToken{rest[:size], line})
		case isWordByte(c):
			for size < len(rest) && isWordByte(rest[size]) {
				size++
			}
			out = append(out, tsToken{rest[:size], line})
		default:
			out = append(out, tsToken{rest[:1], line})
		}
		line += strings.Count(rest[:size], "\n")
		i += size
	}
	return out, nil
}

func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// tsDecl is one interface or type alias: the tokens after its name.
type tsDecl struct {
	alias bool
	body  []tsToken
}

// tsSource is the type declarations of a TypeScript file.
type tsSource struct {
	path  string
	decls map[string]tsDecl
	// exported are the exported names this command compares, sorted.
	exported []string
}

// readTS reads the top-level declarations of the TypeScript types file.
func readTS(path string) (*tsSource, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, &gate.MissingInputError{
			Input: path,
			Why:   "it is the TypeScript surface this gate holds against the canonical Go types",
		}
	}
	tokens, err := tsTokens(path, string(raw))
	if err != nil {
		return nil, err
	}
	out := &tsSource{path: path, decls: map[string]tsDecl{}}
	depth := 0
	for i, t := range tokens {
		switch t.text {
		case "{", "(", "[":
			depth++
		case "}", ")", "]":
			if depth--; depth < 0 {
				return nil, &UnreadableError{Where: path + ":" + strconv.Itoa(t.line), What: "a " + t.text + " that closes nothing"}
			}
		case "interface", "type":
			if depth != 0 || i+1 == len(tokens) || !isWordByte(tokens[i+1].text[0]) {
				continue
			}
			name := tokens[i+1].text
			if _, twice := out.decls[name]; twice {
				return nil, &UnreadableError{Where: path + ":" + strconv.Itoa(t.line), What: name + " is declared twice"}
			}
			out.decls[name] = tsDecl{alias: t.text == "type", body: tokens[i+2:]}
			if i > 0 && tokens[i-1].text == "export" && hasPrefix(name, tsPrefixes) {
				out.exported = append(out.exported, name)
			}
		}
	}
	if depth != 0 {
		return nil, &UnreadableError{Where: path, What: "a bracket that is never closed"}
	}
	out.exported = sortUnique(out.exported)
	if len(out.exported) == 0 {
		return nil, &EmptyTypeSetError{Side: "TypeScript", Source: path}
	}
	return out, nil
}

// names are the compared TypeScript names.
func (s *tsSource) names() []string { return s.exported }

// fields returns the fields of an interface, those it extends included. An alias
// of anything but an interface or an object has none, so every field the Go type
// has is a finding.
func (s *tsSource) fields(name string) ([]field, error) {
	declared, ok := s.decls[name]
	if !ok {
		return nil, &UnreadableError{Where: s.path, What: "the type " + name + " is not declared in it"}
	}
	r := &tsReader{source: s, name: name, tokens: declared.body}
	if declared.alias {
		if err := r.expect("="); err != nil {
			return nil, err
		}
		if r.peek() != "{" {
			typ, err := r.typ()
			if err != nil {
				return nil, err
			}
			if err := r.endMember(); err != nil {
				return nil, err
			}
			if _, isType := s.decls[typ]; isType {
				return s.fields(typ)
			}
			return nil, nil
		}
		fields, err := r.members()
		if err != nil {
			return nil, err
		}
		return fields, r.endMember()
	}
	var inherited []field
	if r.take("extends") {
		for {
			base := r.next()
			more, err := s.fields(base)
			if err != nil {
				return nil, err
			}
			inherited = append(inherited, more...)
			if !r.take(",") {
				break
			}
		}
	}
	own, err := r.members()
	if err != nil {
		return nil, err
	}
	for _, f := range inherited {
		if !slices.ContainsFunc(own, func(o field) bool { return o.name == f.name }) {
			own = append(own, f)
		}
	}
	return own, nil
}

// tsReader reads one declaration. What it does not know is an error.
type tsReader struct {
	source *tsSource
	name   string
	tokens []tsToken
	pos    int
	// aliases are the aliases being resolved, to stop at one that names itself.
	aliases []string
}

func (r *tsReader) peek() string {
	if r.pos < len(r.tokens) {
		return r.tokens[r.pos].text
	}
	return ""
}

func (r *tsReader) next() string {
	text := r.peek()
	r.pos++
	return text
}

func (r *tsReader) take(text string) bool {
	if r.peek() != text {
		return false
	}
	r.pos++
	return true
}

func (r *tsReader) expect(text string) error {
	if !r.take(text) {
		return r.unreadable(strconv.Quote(r.peek()) + " where " + strconv.Quote(text) + " belongs")
	}
	return nil
}

func (r *tsReader) unreadable(what string) error {
	where := r.source.path
	if r.pos < len(r.tokens) {
		where += ":" + strconv.Itoa(r.tokens[r.pos].line)
	}
	return &UnreadableError{Where: where + " (" + r.name + ")", What: what}
}

// endMember reads the end of a member or an alias: a separator, or a new line
// with nothing that continues the type.
func (r *tsReader) endMember() error {
	if r.take(";") || r.take(",") || r.peek() == "}" || r.peek() == "" {
		return nil
	}
	if r.tokens[r.pos].line > r.tokens[r.pos-1].line && isWordByte(r.peek()[0]) {
		return nil
	}
	return r.unreadable("the type goes on with " + strconv.Quote(r.peek()))
}

// members reads the fields between the braces of an interface.
func (r *tsReader) members() ([]field, error) {
	if err := r.expect("{"); err != nil {
		return nil, err
	}
	var out []field
	for !r.take("}") {
		name := r.next()
		if name == "readonly" && r.peek() != ":" && r.peek() != "?" {
			name = r.next()
		}
		switch {
		case name != "" && isWordByte(name[0]):
		case len(name) > 1 && (name[0] == '\'' || name[0] == '"'):
			name = name[1 : len(name)-1]
		default:
			r.pos--
			return nil, r.unreadable("a member that is no field: " + strconv.Quote(name))
		}
		f := field{name: name, optional: r.take("?")}
		if err := r.expect(":"); err != nil {
			return nil, err
		}
		var err error
		if f.typ, err = r.typ(); err != nil {
			return nil, err
		}
		if err := r.endMember(); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out, func(o field) bool { return o.name == name }) {
			return nil, r.unreadable("the field " + name + " is declared twice")
		}
		out = append(out, f)
	}
	return out, nil
}

// typ reads a type: a union of string literals is a string, and a union with
// null keeps it.
func (r *tsReader) typ() (string, error) {
	r.take("|")
	var typ string
	null := false
	for {
		part, err := r.item()
		if err != nil {
			return "", err
		}
		switch {
		case part == "null":
			null = true
		case typ == "" || typ == part:
			typ = part
		default:
			return "", r.unreadable("a union of " + typ + " and " + part)
		}
		if !r.take("|") {
			break
		}
	}
	if typ == "" {
		return "null", nil
	}
	if null {
		typ += " | null"
	}
	return typ, nil
}

// item reads one member of a union, with its [] suffixes.
func (r *tsReader) item() (string, error) {
	r.take("readonly")
	var typ string
	switch text := r.next(); {
	case text == "":
		return "", r.unreadable("the file ends in a type")
	case text == "(":
		inner, err := r.typ()
		if err != nil {
			return "", err
		}
		if err := r.expect(")"); err != nil {
			return "", err
		}
		typ = inner
	case text == "{":
		// An inline object names no Go type, so it equals none.
		for depth := 1; depth > 0; {
			switch r.next() {
			case "{":
				depth++
			case "}":
				depth--
			case "":
				return "", r.unreadable("an object type that does not end")
			}
		}
		typ = "an inline object"
	case text[0] == '\'' || text[0] == '"':
		typ = "string"
	case text == "Record":
		if err := r.expect("<"); err != nil {
			return "", err
		}
		key, err := r.typ()
		if err != nil {
			return "", err
		}
		if err := r.expect(","); err != nil {
			return "", err
		}
		value, err := r.typ()
		if err != nil {
			return "", err
		}
		if err := r.expect(">"); err != nil {
			return "", err
		}
		if key != "string" {
			return "", r.unreadable("a Record with " + key + " keys")
		}
		typ = recordOf(value)
	case text == "Array" || text == "ReadonlyArray":
		if err := r.expect("<"); err != nil {
			return "", err
		}
		inner, err := r.typ()
		if err != nil {
			return "", err
		}
		if err := r.expect(">"); err != nil {
			return "", err
		}
		typ = arrayOf(inner)
	case text == "string" || text == "number" || text == "boolean" || text == "null" ||
		text == "unknown" || text == "Uint8Array":
		typ = text
	default:
		named, err := r.named(text)
		if err != nil {
			return "", err
		}
		typ = named
	}
	for r.take("[") {
		if err := r.expect("]"); err != nil {
			return "", err
		}
		typ = arrayOf(typ)
	}
	return typ, nil
}

// named resolves a type of the same file: an interface is its name, an alias
// what it stands for.
func (r *tsReader) named(name string) (string, error) {
	declared, ok := r.source.decls[name]
	if !ok {
		r.pos--
		return "", r.unreadable("the type " + strconv.Quote(name) + " is not declared in the file")
	}
	if !declared.alias || len(declared.body) > 1 && declared.body[1].text == "{" {
		return normalize(name), nil
	}
	if slices.Contains(r.aliases, name) {
		return "", r.unreadable("the alias " + name + " names itself")
	}
	alias := &tsReader{source: r.source, name: name, tokens: declared.body, aliases: append(slices.Clone(r.aliases), name)}
	if err := alias.expect("="); err != nil {
		return "", err
	}
	typ, err := alias.typ()
	if err != nil {
		return "", err
	}
	return typ, alias.endMember()
}

// hasPrefix reports whether name is one of the prefixes with more after it.
func hasPrefix(name string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool {
		return strings.HasPrefix(name, p) && name != p
	})
}

// rewriteGoPrefix gives a Go name the prefix its TypeScript counterpart carries.
func rewriteGoPrefix(name string) string {
	for _, rewrite := range goPrefixRewrites {
		if strings.HasPrefix(name, rewrite.from) {
			return rewrite.to + strings.TrimPrefix(name, rewrite.from)
		}
	}
	return name
}

// normalize collapses the naming-convention differences so both sides are
// comparable.
func normalize(name string) string {
	for _, rule := range namingDrift {
		name = strings.ReplaceAll(name, rule.from, rule.to)
	}
	return name
}

func sortUnique(in []string) []string {
	sort.Strings(in)
	out := in[:0]
	for i, v := range in {
		if i == 0 || in[i-1] != v {
			out = append(out, v)
		}
	}
	return out
}
