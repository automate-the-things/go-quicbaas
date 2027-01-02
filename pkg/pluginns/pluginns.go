// Package pluginns is the reservation table of the plugin namespaces (SPEC
// row plugin-namespace, docs/plugin-namespace/README.md; the rules are the
// plugin manifest contract, docs/plugin-manifest/engineering.md §4).
//
// It holds the two directions of the row in one place:
//
//   - a built-in (core) name never falls inside a reserved plugin namespace:
//     CheckCore refuses one with *ReservedNameError. The guard tests over the
//     live registries and the reserved-name guard of pkg/server/module_host.go
//     call it;
//   - a plugin's names never fall outside its own: Derive names a plugin on
//     every surface from its id, and Names.CheckDeclared refuses a declared
//     name outside them with *OutsideNamespaceError.
//
// The package has no dependency on the transports, so every registry can
// consult it without an import cycle.
package pluginns

import (
	"fmt"
	"net/url"
	"strings"
)

// Surface names a registry whose names the table governs.
type Surface string

// The surfaces of the row.
const (
	SurfaceREST       Surface = "REST route"
	SurfaceGRPC       Surface = "gRPC package"
	SurfaceMCP        Surface = "MCP tool"
	SurfacePermission Surface = "permission"
	SurfaceRole       Surface = "role"
	SurfaceStorage    Surface = "storage key"
	SurfaceDescriptor Surface = "descriptor namespace"
	SurfaceModule     Surface = "module name"
	SurfacePluginID   Surface = "plugin id"
)

// Reservation is one reserved prefix on one surface.
type Reservation struct {
	Surface Surface
	Prefix  string
}

// reservations is the table. Every reserved namespace of the row is listed
// here and nowhere else.
var reservations = []Reservation{
	{Surface: SurfaceREST, Prefix: "/api/v1/ext/"},
	{Surface: SurfaceGRPC, Prefix: "ext."},
	{Surface: SurfaceMCP, Prefix: "ext_"},
	{Surface: SurfacePermission, Prefix: "ext."},
	{Surface: SurfaceRole, Prefix: "ext."},
	{Surface: SurfaceStorage, Prefix: "ext/"},
	{Surface: SurfaceDescriptor, Prefix: "sys-"},
	{Surface: SurfaceDescriptor, Prefix: "ext-"},
	// A host module's name is its gRPC-style identity on the node; a name
	// in the plugin package space would shadow a plugin's.
	{Surface: SurfaceModule, Prefix: "ext."},
}

// Reservations returns a copy of the table.
func Reservations() []Reservation {
	out := make([]Reservation, len(reservations))
	copy(out, reservations)
	return out
}

// projectLabels are the reserved first labels of our plugins' ids: a plugin
// whose id begins with one is ours. go-qrdb plugin-contract owns the final
// list (plan 3555, slice 6); until the pin carries it, this one is used.
var projectLabels = map[string]struct{}{
	"quicbaas":         {},
	"qrdb":             {},
	"xkms":             {},
	"trusted-platform": {},
}

// coreProtoSecondLabels are the second labels of core's proto packages
// (quicbaas.<label>.v1, and quicbaas.v1 itself), read from api/proto. A
// plugin of ours shares the quicbaas. package space with core, so Derive
// refuses an id whose package would begin with one of these. The build gate
// test/buildgates/plugin_namespace_test.go fails when api/proto gains a label
// this list lacks.
var coreProtoSecondLabels = map[string]struct{}{
	"v1": {}, "account": {}, "agents": {}, "attestation": {}, "barrier": {},
	"ceremony": {}, "certificate": {}, "common": {}, "dynamicsecrets": {},
	"embedding": {}, "fido2": {}, "fleet": {}, "iam": {}, "idp": {}, "kms": {},
	"login": {}, "messaging": {}, "objectstorage": {}, "ociregistry": {},
	"ollama": {}, "orchestrator": {}, "parameterstore": {}, "piv": {},
	"policydocs": {}, "project": {}, "prompt": {}, "rag": {}, "registry": {},
	"scheduler": {}, "sdlc": {}, "services": {}, "spend": {}, "ssh": {},
	"tenant": {}, "vector": {},
}

// CoreProtoSecondLabels returns the recorded core proto second labels.
func CoreProtoSecondLabels() []string {
	out := make([]string, 0, len(coreProtoSecondLabels))
	for l := range coreProtoSecondLabels {
		out = append(out, l)
	}
	return out
}

// Reserved reports the reserved prefix name falls in on surface, if any.
func Reserved(surface Surface, name string) (string, bool) {
	for _, r := range reservations {
		if r.Surface == surface && inReservation(r, name) {
			return r.Prefix, true
		}
	}
	return "", false
}

// IsReserved reports whether name falls in a reserved prefix on surface.
func IsReserved(surface Surface, name string) bool {
	_, ok := Reserved(surface, name)
	return ok
}

// CheckCore refuses a built-in name, declared by owner, that falls inside a
// reserved plugin namespace. An empty name is refused too: a registry that
// cannot state a name cannot show it is outside the table.
func CheckCore(surface Surface, name, owner string) error {
	if strings.TrimSpace(name) == "" {
		return &ReservedNameError{Surface: surface, Name: name, Owner: owner, Reason: "empty name"}
	}
	if prefix, ok := Reserved(surface, name); ok {
		return &ReservedNameError{Surface: surface, Name: name, Prefix: prefix, Owner: owner}
	}
	return nil
}

func inReservation(r Reservation, name string) bool {
	switch r.Surface {
	case SurfaceREST:
		return restInPrefix(name, r.Prefix)
	case SurfaceDescriptor:
		return strings.HasPrefix(name, r.Prefix)
	case SurfacePermission:
		// A permission is resource:action; the resource is reserved.
		resource := name
		if i := strings.LastIndexByte(name, ':'); i >= 0 {
			resource = name[:i]
		}
		return hasPrefixOrBase(resource, r.Prefix)
	default:
		return hasPrefixOrBase(name, r.Prefix)
	}
}

// hasPrefixOrBase reports whether name begins with prefix or equals it less
// its trailing separator ("ext" for "ext.").
func hasPrefixOrBase(name, prefix string) bool {
	return strings.HasPrefix(name, prefix) || name == prefix[:len(prefix)-1]
}

// restInPrefix reports whether a route pattern can serve a path under prefix.
// It reads the pattern as chi does: a parameter ({id}, {id:regexp}) may stand
// anywhere in a segment and a catch-all (*) at the end of one, so
// /api/v1/{kind}/x and /api/v1/e{rest}/x both serve /api/v1/ext/x and count
// as inside. A regular expression is not evaluated: it counts as any text, so
// a pattern may be refused that chi would never match, never the reverse. A
// pattern it cannot read, such as one with a "{" that no "}" closes, counts as
// inside too. chi routes on the escaped path when a request has one, so a
// pattern is read both as written and with its escapes decoded: /api/v1%2Fext
// serves a path whose decoded form lies under /api/v1/ext/. Each reading is
// tried once more with its empty, "." and ".." segments resolved, as a client
// or proxy that cleans the path would send it: /api//v1/ext and
// /api/v1/x/../ext count as inside.
func restInPrefix(pattern, prefix string) bool {
	if unclosedParam(pattern) {
		return true
	}
	decoded, ok := unescapeLiterals(pattern)
	if !ok {
		return true
	}
	want := strings.Split(strings.Trim(prefix, "/"), "/")
	for _, p := range []string{pattern, decoded} {
		got := splitPattern(strings.TrimPrefix(p, "/"))
		if segmentsInPrefix(got, want) || segmentsInPrefix(cleanSegments(got), want) {
			return true
		}
	}
	return false
}

// cleanSegments resolves the empty, "." and ".." segments of a split pattern
// as path.Clean would; a ".." at the root is dropped.
func cleanSegments(segments []string) []string {
	clean := make([]string, 0, len(segments))
	for _, seg := range segments {
		switch seg {
		case "", ".":
		case "..":
			if len(clean) > 0 {
				clean = clean[:len(clean)-1]
			}
		default:
			clean = append(clean, seg)
		}
	}
	return clean
}

// unescapeLiterals decodes the percent escapes of pattern outside its
// parameters, whose regular expressions are kept as written. ok is false when
// an escape is malformed.
func unescapeLiterals(pattern string) (decoded string, ok bool) {
	var b strings.Builder
	start := 0
	flush := func(end int) bool {
		text, err := url.PathUnescape(pattern[start:end])
		b.WriteString(text)
		return err == nil
	}
	for i := 0; i < len(pattern); i++ {
		end := paramEnd(pattern, i)
		if end < 0 {
			continue
		}
		if !flush(i) {
			return "", false
		}
		b.WriteString(pattern[i : end+1])
		start, i = end+1, end
	}
	if !flush(len(pattern)) {
		return "", false
	}
	return b.String(), true
}

// segmentsInPrefix reports whether the pattern segments got can serve a path
// that begins with the segments want. A segment that can take the rest of the
// path (see segmentPieces) decides at once, and one that begins with "{" and
// ends with "}" matches any segment.
func segmentsInPrefix(got, want []string) bool {
	for i, w := range want {
		if i >= len(got) {
			return false
		}
		g := got[i]
		pieces, open := segmentPieces(g)
		if piecesMatch(pieces, w) {
			if open {
				return true
			}
			continue
		}
		if !strings.HasPrefix(g, "{") || !strings.HasSuffix(g, "}") {
			return false
		}
	}
	return true
}

// unclosedParam reports whether pattern holds a "{" that no "}" closes. chi
// refuses such a pattern; the check does not guess where its parameter ends.
func unclosedParam(pattern string) bool {
	for i := 0; i < len(pattern); i++ {
		if pattern[i] != '{' {
			continue
		}
		end := paramEnd(pattern, i)
		if end < 0 {
			return true
		}
		i = end
	}
	return false
}

// splitPattern splits a route pattern on each "/" outside a parameter: the
// regular expression of a parameter may hold one.
func splitPattern(pattern string) []string {
	var segments []string
	start := 0
	for i := 0; i < len(pattern); i++ {
		if end := paramEnd(pattern, i); end >= 0 {
			i = end
			continue
		}
		if pattern[i] == '/' {
			segments = append(segments, pattern[start:i])
			start = i + 1
		}
	}
	return append(segments, pattern[start:])
}

// segmentPieces returns the literal pieces of a pattern segment, any text
// (empty included) standing between two of them. open reports that the segment
// can take the rest of the path: it ends in a catch-all, or it holds a regexp
// parameter followed by more text, whose value runs to that text and may cross
// a "/". An open segment is cut there, and what is cut reads as any text.
func segmentPieces(segment string) (pieces []string, open bool) {
	start := 0
	for i := 0; i < len(segment); i++ {
		end := paramEnd(segment, i)
		if end < 0 {
			if segment[i] == '*' && i == len(segment)-1 {
				return append(pieces, segment[start:i], ""), true
			}
			continue
		}
		pieces = append(pieces, segment[start:i])
		if end < len(segment)-1 && strings.Contains(segment[i:end], ":") {
			return append(pieces, ""), true
		}
		start, i = end+1, end
	}
	return append(pieces, segment[start:]), false
}

// paramEnd returns the index of the "}" that closes a parameter opened at i,
// braces counted, or -1 when none opens there. An unclosed "{" is literal.
func paramEnd(s string, i int) int {
	if s[i] != '{' {
		return -1
	}
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

// piecesMatch reports whether text is the pieces in order, with any text
// between two of them. A single piece has no gap and must equal text.
func piecesMatch(pieces []string, text string) bool {
	if len(pieces) == 1 {
		return pieces[0] == text
	}
	rest, ok := strings.CutPrefix(text, pieces[0])
	if !ok {
		return false
	}
	last := len(pieces) - 1
	for _, piece := range pieces[1:last] {
		if _, rest, ok = strings.Cut(rest, piece); !ok {
			return false
		}
	}
	return strings.HasSuffix(rest, pieces[last])
}

// Publisher is the class of a plugin's publisher, read by the caller from the
// package signature, never claimed by the plugin.
type Publisher int

// The publisher classes.
const (
	PublisherOurs Publisher = iota + 1
	PublisherOutside
)

func (p Publisher) String() string {
	switch p {
	case PublisherOurs:
		return "ours"
	case PublisherOutside:
		return "outside"
	default:
		return fmt.Sprintf("Publisher(%d)", int(p))
	}
}

// Names are a plugin's names on every surface, derived from its id.
type Names struct {
	ID        string
	Publisher Publisher
	// ProtoPackage is <id>.v1 (ours) or ext.<id>.v1 (outside), a hyphen of
	// the id written as an underscore.
	ProtoPackage string
	// RESTPrefix is /api/v1/ext/<id>/ for an outside plugin. A plugin of
	// ours has none: its routes lie outside /api/v1/ext/ and every built-in
	// route.
	RESTPrefix string
	// MCPToolPrefix is the proto package less its version, as the MCP
	// transport writes a tool name, plus "_".
	MCPToolPrefix string
	// PermissionPrefix is ext.<id>. ; a permission is
	// ext.<id>.<resource>:<action>.
	PermissionPrefix string
	// Role is ext.<id>.
	Role string
	// StoragePrefix and KeyRingPrefix are ext/<id>/.
	StoragePrefix string
	KeyRingPrefix string
}

// Derive returns a plugin's names from its id and publisher class.
func Derive(id string, publisher Publisher) (Names, error) {
	labels, err := parseID(id)
	if err != nil {
		return Names{}, err
	}
	_, project := projectLabels[labels[0]]
	pkgID := strings.ReplaceAll(id, "-", "_")
	var n Names
	switch publisher {
	case PublisherOurs:
		if !project {
			return Names{}, &InvalidIDError{ID: id, Reason: fmt.Sprintf("a plugin of ours begins with a project label, not %q", labels[0])}
		}
		if labels[0] == "quicbaas" {
			if _, core := coreProtoSecondLabels[labels[1]]; core {
				return Names{}, &ReservedNameError{
					Surface: SurfaceGRPC, Name: pkgID + ".v1",
					Prefix: "quicbaas." + labels[1] + ".", Owner: "plugin " + id,
					Reason: "the proto package of a core service",
				}
			}
		}
		n.ProtoPackage = pkgID + ".v1"
	case PublisherOutside:
		if project {
			return Names{}, &ReservedNameError{
				Surface: SurfacePluginID, Name: id, Prefix: labels[0] + ".",
				Owner: "plugin " + id, Reason: "a project label is reserved to our plugins",
			}
		}
		n.ProtoPackage = "ext." + pkgID + ".v1"
		n.RESTPrefix = "/api/v1/ext/" + id + "/"
	default:
		return Names{}, &InvalidIDError{ID: id, Reason: "unknown publisher class " + publisher.String()}
	}
	n.ID = id
	n.Publisher = publisher
	n.MCPToolPrefix = strings.ReplaceAll(strings.TrimSuffix(n.ProtoPackage, ".v1"), ".", "_") + "_"
	n.PermissionPrefix = "ext." + id + "."
	n.Role = "ext." + id
	n.StoragePrefix = "ext/" + id + "/"
	n.KeyRingPrefix = n.StoragePrefix
	return n, nil
}

// ValidateID checks the form of a plugin id and nothing else: not its
// publisher, and not whether the name is reserved. It refuses one with
// *InvalidIDError.
func ValidateID(id string) error {
	_, err := parseID(id)
	return err
}

// parseID checks the id form: at least two labels, each a DNS label in lower
// case.
func parseID(id string) ([]string, error) {
	labels := strings.Split(id, ".")
	if len(labels) < 2 {
		return nil, &InvalidIDError{ID: id, Reason: "an id has at least two labels"}
	}
	for _, l := range labels {
		if !dnsLabel(l) {
			return nil, &InvalidIDError{ID: id, Reason: fmt.Sprintf("label %q is not a lower-case DNS label", l)}
		}
	}
	return labels, nil
}

func dnsLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// Declared are the names a plugin declares in its manifest.
type Declared struct {
	// GRPCServices are full service names (package.Service).
	GRPCServices []string
	// Routes are REST path patterns.
	Routes []string
	// Tools are MCP tool names as the transport registers them.
	Tools []string
	// Permissions are resource:action strings.
	Permissions []string
	// StoragePrefixes are storage and key prefixes.
	StoragePrefixes []string
}

// CheckDeclared refuses the first declared name that falls outside the
// plugin's own names, with *OutsideNamespaceError. Its callers are
// plugin-manifest at install and distribution-plugins at start-up.
func (n Names) CheckDeclared(d Declared) error {
	if n.ID == "" || n.ProtoPackage == "" {
		return &InvalidIDError{ID: n.ID, Reason: "names not derived (call Derive)"}
	}
	for _, svc := range d.GRPCServices {
		rest, ok := strings.CutPrefix(svc, n.ProtoPackage+".")
		if !ok || rest == "" || strings.Contains(rest, ".") {
			return n.outside(SurfaceGRPC, svc, n.ProtoPackage+".<Service>")
		}
	}
	for _, r := range d.Routes {
		if n.RESTPrefix != "" {
			if !strings.HasPrefix(r, n.RESTPrefix) || len(r) == len(n.RESTPrefix) {
				return n.outside(SurfaceREST, r, n.RESTPrefix+"...")
			}
			continue
		}
		if !strings.HasPrefix(r, "/") {
			return n.outside(SurfaceREST, r, "an absolute path outside /api/v1/ext/")
		}
		if _, reserved := Reserved(SurfaceREST, r); reserved {
			return n.outside(SurfaceREST, r, "a path outside /api/v1/ext/")
		}
	}
	for _, t := range d.Tools {
		if !strings.HasPrefix(t, n.MCPToolPrefix) || len(t) == len(n.MCPToolPrefix) {
			return n.outside(SurfaceMCP, t, n.MCPToolPrefix+"<tool>")
		}
	}
	for _, p := range d.Permissions {
		i := strings.LastIndexByte(p, ':')
		if i < 0 {
			return n.outside(SurfacePermission, p, n.PermissionPrefix+"<resource>:<action>")
		}
		resource, action := p[:i], p[i+1:]
		if action == "" || !strings.HasPrefix(resource, n.PermissionPrefix) || len(resource) == len(n.PermissionPrefix) {
			return n.outside(SurfacePermission, p, n.PermissionPrefix+"<resource>:<action>")
		}
	}
	for _, sp := range d.StoragePrefixes {
		if !strings.HasPrefix(sp, n.StoragePrefix) {
			return n.outside(SurfaceStorage, sp, n.StoragePrefix+"...")
		}
	}
	return nil
}

func (n Names) outside(surface Surface, name, want string) error {
	return &OutsideNamespaceError{Surface: surface, Name: name, Plugin: n.ID, Want: want}
}

// ReservedNameError refuses a name that falls inside a reserved plugin
// namespace, or one that its owner may not take.
type ReservedNameError struct {
	Surface Surface
	Name    string
	// Prefix is the reserved prefix the name falls in.
	Prefix string
	// Owner is who declared the name (go-quicbaas, a host module, a plugin).
	Owner  string
	Reason string
}

func (e *ReservedNameError) Error() string {
	msg := fmt.Sprintf("pluginns: %s %q of %s falls inside the reserved plugin namespace %q", e.Surface, e.Name, e.Owner, e.Prefix)
	if e.Prefix == "" {
		msg = fmt.Sprintf("pluginns: %s %q of %s is refused", e.Surface, e.Name, e.Owner)
	}
	if e.Reason != "" {
		msg += ": " + e.Reason
	}
	return msg
}

// OutsideNamespaceError refuses a plugin name outside the plugin's own.
type OutsideNamespaceError struct {
	Surface Surface
	Name    string
	Plugin  string
	Want    string
}

func (e *OutsideNamespaceError) Error() string {
	return fmt.Sprintf("pluginns: %s %q of plugin %s falls outside its namespace (want %s)", e.Surface, e.Name, e.Plugin, e.Want)
}

// InvalidIDError refuses a malformed plugin id.
type InvalidIDError struct {
	ID     string
	Reason string
}

func (e *InvalidIDError) Error() string {
	return fmt.Sprintf("pluginns: plugin id %q: %s", e.ID, e.Reason)
}
