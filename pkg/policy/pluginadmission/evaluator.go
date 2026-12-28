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

// Package pluginadmission evaluates plugin admission policy documents
// (docs/plugin-capabilities/engineering.md §7): whether a plugin's package
// may be admitted on this platform. It decides on facts it is given and
// verifies nothing: go-xkms verifies the signature, the log proof, the
// provenance and the SBOM, and the caller hands their result over as Facts.
//
// With no document written the built-in default decides (EvaluateDefault):
// only a package signed for one of the build's release anchors is admitted,
// with a transparency-log entry and provenance, at the isolation floor.
//
// Evaluate decides the publisher, transparency, provenance, SBOM, isolation,
// scope and tenancy. The other fields (ceiling, egress, inspection,
// conformance, providers, attestation, launchSet) are validated and kept in
// the signed document for the decisions that read them; Evaluate does not
// decide them.
package pluginadmission

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Class is the publisher class of a package.
type Class string

// The publisher classes. A package is ClassOurs only when its key is one of
// the build's anchors, ClassVerified when its publisher's identity is
// verified and its conformance result counts, and ClassOutside otherwise.
const (
	ClassOurs     Class = "ours"
	ClassVerified Class = "verified"
	ClassOutside  Class = "outside"
)

// Isolation is the isolation class a package's units run in. There is no
// class for a bare process: a plugin never runs as one.
type Isolation string

// The isolation classes, weakest first.
const (
	IsolationContainer      Isolation = "container"
	IsolationVM             Isolation = "vm"
	IsolationConfidentialVM Isolation = "confidential-vm"
)

// Requirement is whether a package must carry a fact to be admitted.
type Requirement string

// The requirements.
const (
	Required Requirement = "required"
	Optional Requirement = "optional"
)

// The scopes a plugin is enabled at.
const (
	ScopeSystem = "system"
	ScopeTenant = "tenant"
)

// The tenancies of a plugin. A policy that says TenancyShared allows both.
const (
	TenancyTenant = "tenant"
	TenancyShared = "shared"
)

// Publishers names the publishers admitted: a package passes when its class
// is listed or its publisher's certificate is. A package that is not ours
// must also chain to one of Roots.
type Publishers struct {
	Classes []Class `json:"classes,omitempty"`
	// Certificates and Roots hold one PEM certificate per entry.
	Certificates []string `json:"certificates,omitempty"`
	Roots        []string `json:"roots,omitempty"`
}

// Provenance is the lowest provenance level admitted, 0 to 3; 0 admits a
// package without provenance.
type Provenance struct {
	Level *int `json:"level"`
}

// Mount is a host path a plugin may ask for.
type Mount struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

// Ceiling is the most any plugin may ask for. A list left out allows nothing
// of its sort.
type Ceiling struct {
	Permissions []string `json:"permissions,omitempty"`
	Devices     []string `json:"devices,omitempty"`
	Mounts      []Mount  `json:"mounts,omitempty"`
}

// Destination is a host a plugin's egress may be approved for: an exact DNS
// name, or "*." and a name for every name below it.
type Destination struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// Egress bounds the destinations a grant may approve. Private address ranges
// are reachable only when PrivateRanges lists them; Deny wins over Allow.
type Egress struct {
	Allow         []Destination `json:"allow,omitempty"`
	PrivateRanges []string      `json:"privateRanges,omitempty"`
	Deny          []string      `json:"deny,omitempty"`
}

// Inspection says whether egress is inspected, and the hosts the operator
// lets past inspection.
type Inspection struct {
	Mode   Requirement `json:"mode"`
	Bypass []string    `json:"bypass,omitempty"`
}

// Conformance names whose conformance results count and for which suite
// versions. A publisher's own result never counts.
type Conformance struct {
	Results []string `json:"results"`
	Suites  []string `json:"suites,omitempty"`
}

// Provider is a provider class a package may provide, and the custody class
// a secret-store provider must have.
type Provider struct {
	Class   string `json:"class"`
	Custody string `json:"custody,omitempty"`
}

// Spec is a plugin admission document's spec. A field left out takes the
// value of the built-in default, so {} is the built-in default.
type Spec struct {
	Publishers   *Publishers         `json:"publishers,omitempty"`
	Transparency Requirement         `json:"transparency,omitempty"`
	Provenance   *Provenance         `json:"provenance,omitempty"`
	SBOM         Requirement         `json:"sbom,omitempty"`
	Isolation    map[Class]Isolation `json:"isolation,omitempty"`
	Ceiling      *Ceiling            `json:"ceiling,omitempty"`
	Scope        []string            `json:"scope,omitempty"`
	Tenancy      string              `json:"tenancy,omitempty"`
	Egress       *Egress             `json:"egress,omitempty"`
	Inspection   *Inspection         `json:"inspection,omitempty"`
	Conformance  *Conformance        `json:"conformance,omitempty"`
	Providers    []Provider          `json:"providers,omitempty"`
	Attestation  Requirement         `json:"attestation,omitempty"`
	LaunchSet    []string            `json:"launchSet,omitempty"`
}

// Facts is what a package's verification found and what its manifest asks
// for. It carries no claim that a package is ours: the evaluator decides
// that from Key.
type Facts struct {
	// Plugin is the plugin's ID.
	Plugin string
	// Key is the DER public key (SubjectPublicKeyInfo) the package's
	// signature verified under; empty when no signature verified.
	Key []byte
	// Certificate and Root are the DER certificate of the publisher and the
	// root its chain ends in; empty when the package carries none.
	Certificate []byte
	Root        []byte
	// Verified is whether the publisher stands as a verified one.
	Verified bool
	// LogProof is whether the transparency-log entry was proved.
	LogProof bool
	// ProvenanceLevel is the level proved, 0 for none.
	ProvenanceLevel int
	// SBOM is whether the package carries a verified SBOM.
	SBOM bool
	// Isolation, Scope and Tenancy are what the package runs with.
	Isolation Isolation
	Scope     string
	Tenancy   string
}

// Evaluator decides plugin admission documents against the anchors of the
// build.
type Evaluator struct {
	// anchors replaces the build's anchor file in this package's tests; no
	// caller outside the package can set it.
	anchors []byte
}

// Kind implements policy.Evaluator.
func (Evaluator) Kind() policy.Kind { return policy.KindPluginAdmission }

// Validate implements policy.Evaluator.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := parseSpec(raw)
	return err
}

// Evaluate implements policy.Evaluator: input is Facts. A package that does
// not meet the document is a refusal with its reason; an invalid spec, an
// input that is not Facts and an anchor file that cannot be read are errors.
func (e Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	r, err := parseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	facts, ok := input.(Facts)
	if !ok {
		return policy.Decision{}, fmt.Errorf("plugin admission: input is %T, want pluginadmission.Facts", input)
	}
	return e.decide(r, facts)
}

// EvaluateDefault decides facts when no document is written.
func (e Evaluator) EvaluateDefault(facts Facts) (policy.Decision, error) {
	d, err := e.decide(defaultRules(), facts)
	if err != nil {
		return policy.Decision{}, err
	}
	d.Kind = policy.KindPluginAdmission
	d.Reason = "built-in default: " + d.Reason
	return d, nil
}

// decide applies r to facts and names the first requirement not met.
func (e Evaluator) decide(r rules, f Facts) (policy.Decision, error) {
	class, err := e.classOf(f)
	if err != nil {
		return policy.Decision{}, err
	}
	refuse := func(format string, args ...any) (policy.Decision, error) {
		return policy.Decision{Reason: fmt.Sprintf(format, args...)}, nil
	}
	if !r.admitsPublisher(class, f) {
		return refuse("publisher: the package's publisher (class %s) is not allowed", class)
	}
	if r.logProof && !f.LogProof {
		return refuse("transparency: the package has no proved log entry")
	}
	if f.ProvenanceLevel < r.provenance {
		return refuse("provenance: level %d is below the required level %d", f.ProvenanceLevel, r.provenance)
	}
	if r.sbom && !f.SBOM {
		return refuse("SBOM: the package has no verified SBOM")
	}
	floor := r.floors[class]
	if have := isolationRank(f.Isolation); have < 0 || have < isolationRank(floor) {
		return refuse("isolation: %q is below the floor %s of publisher class %s", f.Isolation, floor, class)
	}
	if !slices.Contains(r.scopes, f.Scope) {
		return refuse("scope: %q is not allowed", f.Scope)
	}
	if f.Tenancy != TenancyTenant && (f.Tenancy != TenancyShared || !r.shared) {
		return refuse("tenancy: %q is not allowed", f.Tenancy)
	}
	return policy.Decision{Allow: true, Reason: fmt.Sprintf("publisher class %s, isolation %s", class, f.Isolation)}, nil
}

// classOf is the publisher class of a package: ours by its key alone, never
// by a claim of the package or the caller.
func (e Evaluator) classOf(f Facts) (Class, error) {
	raw := e.anchors
	if raw == nil {
		raw = anchorPEM
	}
	anchors, err := parseAnchors(raw)
	if err != nil {
		return "", err
	}
	for _, anchor := range anchors {
		if bytes.Equal(anchor, f.Key) {
			return ClassOurs, nil
		}
	}
	if f.Verified {
		return ClassVerified, nil
	}
	return ClassOutside, nil
}

// isolationRank orders the isolation classes; an unknown class is -1.
func isolationRank(i Isolation) int {
	return slices.Index([]Isolation{IsolationContainer, IsolationVM, IsolationConfidentialVM}, i)
}

// rules is a validated spec with the built-in default in place of every
// field left out, in the form decide reads.
type rules struct {
	classes      []Class
	certificates [][]byte
	roots        [][]byte
	logProof     bool
	provenance   int
	sbom         bool
	floors       map[Class]Isolation
	scopes       []string
	shared       bool
}

// defaultRules is the built-in default (grant page §7).
func defaultRules() rules {
	return rules{
		classes:    []Class{ClassOurs},
		logProof:   true,
		provenance: 1,
		floors: map[Class]Isolation{
			ClassOurs: IsolationContainer, ClassVerified: IsolationContainer, ClassOutside: IsolationContainer,
		},
		scopes: []string{ScopeSystem, ScopeTenant},
	}
}

// admitsPublisher reports whether the publisher is one the rules name. A
// package that is not ours needs a certificate and a named root.
func (r rules) admitsPublisher(class Class, f Facts) bool {
	listed := slices.Contains(r.classes, class)
	if class == ClassOurs {
		return listed || holds(r.certificates, f.Certificate) && holds(r.roots, f.Root)
	}
	if len(f.Certificate) == 0 || !holds(r.roots, f.Root) {
		return false
	}
	return listed || holds(r.certificates, f.Certificate)
}

func holds(list [][]byte, der []byte) bool {
	return len(der) > 0 && slices.ContainsFunc(list, func(have []byte) bool { return bytes.Equal(have, der) })
}

// parseSpec decodes raw strictly, checks every field and answers the rules
// it states.
func parseSpec(raw json.RawMessage) (rules, error) {
	var spec Spec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return rules{}, fmt.Errorf("plugin admission: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return rules{}, errors.New("plugin admission: data after the spec")
	}
	if err := checkValues(raw); err != nil {
		return rules{}, fmt.Errorf("plugin admission: %w", err)
	}
	r := defaultRules()
	if err := spec.apply(&r); err != nil {
		return rules{}, fmt.Errorf("plugin admission: %w", err)
	}
	return r, nil
}

// apply checks each field of the spec and sets the rules Evaluate decides by.
func (s Spec) apply(r *rules) error {
	for _, check := range []func(*rules) error{
		s.applyPublishers, s.applyEvidence, s.applyPlacement, s.checkCeiling, s.checkEgress, s.checkEvidenceSources, s.checkLaunchSet,
	} {
		if err := check(r); err != nil {
			return err
		}
	}
	return nil
}

func (s Spec) applyPublishers(r *rules) error {
	if s.Publishers == nil {
		return nil
	}
	p := *s.Publishers
	if len(p.Classes) == 0 && len(p.Certificates) == 0 {
		return errors.New("publishers: names no class and no certificate")
	}
	for i, c := range p.Classes {
		if !knownClass(c) || slices.Contains(p.Classes[:i], c) {
			return fmt.Errorf("publishers.classes: %q is unknown or listed twice", c)
		}
	}
	var err error
	if r.certificates, err = parseCertificates(p.Certificates, false); err != nil {
		return fmt.Errorf("publishers.certificates: %w", err)
	}
	if r.roots, err = parseCertificates(p.Roots, true); err != nil {
		return fmt.Errorf("publishers.roots: %w", err)
	}
	needRoots := len(p.Certificates) > 0 || slices.ContainsFunc(p.Classes, func(c Class) bool { return c != ClassOurs })
	if needRoots && len(p.Roots) == 0 {
		return errors.New("publishers.roots: required for a publisher that is not ours")
	}
	r.classes = p.Classes
	return nil
}

func (s Spec) applyEvidence(r *rules) error {
	var err error
	if r.logProof, err = required("transparency", s.Transparency, r.logProof); err != nil {
		return err
	}
	if r.sbom, err = required("sbom", s.SBOM, r.sbom); err != nil {
		return err
	}
	if s.Provenance != nil {
		if s.Provenance.Level == nil || *s.Provenance.Level < 0 || *s.Provenance.Level > maxProvenanceLevel {
			return fmt.Errorf("provenance.level: want 0 to %d", maxProvenanceLevel)
		}
		r.provenance = *s.Provenance.Level
	}
	return nil
}

func (s Spec) applyPlacement(r *rules) error {
	for class, floor := range s.Isolation {
		if !knownClass(class) {
			return fmt.Errorf("isolation: unknown publisher class %q", class)
		}
		if isolationRank(floor) < isolationRank(r.floors[class]) {
			return fmt.Errorf("isolation.%s: %q is unknown or below the floor %s", class, floor, r.floors[class])
		}
		r.floors[class] = floor
	}
	for i, scope := range s.Scope {
		if scope != ScopeSystem && scope != ScopeTenant || slices.Contains(s.Scope[:i], scope) {
			return fmt.Errorf("scope: %q is unknown or listed twice", scope)
		}
	}
	if len(s.Scope) > 0 {
		r.scopes = s.Scope
	}
	switch s.Tenancy {
	case "", TenancyTenant:
	case TenancyShared:
		r.shared = true
	default:
		return fmt.Errorf("tenancy: %q is not %s or %s", s.Tenancy, TenancyTenant, TenancyShared)
	}
	return nil
}

// maxProvenanceLevel is the highest build provenance level.
const maxProvenanceLevel = 3

var (
	permissionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*:[a-z0-9][a-z0-9._-]*$`)
	suitePattern      = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	namePattern       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	numberPattern     = regexp.MustCompile(`^[0-9]+$`)
)

func (s Spec) checkCeiling(*rules) error {
	if s.Ceiling == nil {
		return nil
	}
	if err := checkList("ceiling.permissions", s.Ceiling.Permissions, permissionPattern.MatchString); err != nil {
		return err
	}
	device := func(v string) bool { return strings.HasPrefix(v, "/dev/") && path.Clean(v) == v }
	if err := checkList("ceiling.devices", s.Ceiling.Devices, device); err != nil {
		return err
	}
	for i, m := range s.Ceiling.Mounts {
		if !path.IsAbs(m.Path) || path.Clean(m.Path) != m.Path || m.Mode != "ro" && m.Mode != "rw" {
			return fmt.Errorf("ceiling.mounts[%d]: want a clean absolute path and mode ro or rw", i)
		}
	}
	return nil
}

func (s Spec) checkEgress(*rules) error {
	if s.Egress != nil {
		for i, d := range s.Egress.Allow {
			if !validHost(d.Host) || d.Port < 1 || d.Port > 65535 {
				return fmt.Errorf("egress.allow[%d]: want a DNS name or *.name and a port", i)
			}
		}
		if err := checkList("egress.privateRanges", s.Egress.PrivateRanges, privateRange); err != nil {
			return err
		}
		if err := checkList("egress.deny", s.Egress.Deny, validHost); err != nil {
			return err
		}
	}
	if s.Inspection != nil {
		if s.Inspection.Mode != Required && s.Inspection.Mode != Optional {
			return fmt.Errorf("inspection.mode: %q is not %s or %s", s.Inspection.Mode, Required, Optional)
		}
		return checkList("inspection.bypass", s.Inspection.Bypass, validHost)
	}
	return nil
}

func (s Spec) checkEvidenceSources(*rules) error {
	if s.Conformance != nil {
		if len(s.Conformance.Results) == 0 {
			return errors.New("conformance.results: names no source")
		}
		counted := func(v string) bool { return v == "release-pipeline" || v == "operator" }
		if err := checkList("conformance.results", s.Conformance.Results, counted); err != nil {
			return err
		}
		if err := checkList("conformance.suites", s.Conformance.Suites, suitePattern.MatchString); err != nil {
			return err
		}
	}
	classes := make([]string, 0, len(s.Providers))
	for _, p := range s.Providers {
		classes = append(classes, p.Class)
		custody := ""
		if p.Class == "secret-store" {
			custody = "provider-envelope"
		}
		if p.Custody != custody {
			return fmt.Errorf("providers: class %q with custody %q, want custody %q", p.Class, p.Custody, custody)
		}
	}
	if err := checkList("providers", classes, providerClass); err != nil {
		return err
	}
	_, err := required("attestation", s.Attestation, false)
	return err
}

func (s Spec) checkLaunchSet(*rules) error {
	return checkList("launchSet", s.LaunchSet, namePattern.MatchString)
}

// providerClass refuses the provider points no package is ever admitted for.
func providerClass(v string) bool {
	return namePattern.MatchString(v) &&
		!slices.Contains([]string{"key-store", "seal-strategy", "verifier-format", "storage"}, v)
}

func knownClass(c Class) bool { return c == ClassOurs || c == ClassVerified || c == ClassOutside }

// required reads a requirement; an absent one keeps the default.
func required(field string, v Requirement, byDefault bool) (bool, error) {
	switch v {
	case "":
		return byDefault, nil
	case Required, Optional:
		return v == Required, nil
	}
	return false, fmt.Errorf("%s: %q is not %s or %s", field, v, Required, Optional)
}

// checkList refuses an entry that is not valid and one listed twice.
func checkList(field string, list []string, valid func(string) bool) error {
	seen := make(map[string]struct{}, len(list))
	for i, v := range list {
		if _, twice := seen[v]; twice || !valid(v) {
			return fmt.Errorf("%s[%d]: %q is not valid or listed twice", field, i, v)
		}
		seen[v] = struct{}{}
	}
	return nil
}

// validHost accepts a DNS name, or "*." and one. An IP address is not a
// host: its last label is a number.
func validHost(host string) bool {
	name := strings.TrimPrefix(host, "*.")
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if !namePattern.MatchString(label) {
			return false
		}
	}
	return len(name) <= 253 && !numberPattern.MatchString(labels[len(labels)-1])
}

// privateRange accepts a range that lies whole in a private address block.
func privateRange(v string) bool {
	p, err := netip.ParsePrefix(v)
	if err != nil || p.Masked() != p {
		return false
	}
	return slices.ContainsFunc([]string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}, func(block string) bool {
		b := netip.MustParsePrefix(block)
		return b.Contains(p.Addr()) && p.Bits() >= b.Bits()
	})
}

// parseCertificates reads one PEM certificate per entry and answers their DER.
func parseCertificates(list []string, roots bool) ([][]byte, error) {
	var out [][]byte
	for i, entry := range list {
		block, rest := pem.Decode([]byte(entry))
		if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) > 0 || strings.Count(entry, "-----BEGIN ") != 1 {
			return nil, fmt.Errorf("entry %d is not one PEM certificate", i)
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("entry %d: %w", i, err)
		}
		if roots && !cert.IsCA {
			return nil, fmt.Errorf("entry %d is not a CA certificate", i)
		}
		if holds(out, cert.Raw) {
			return nil, fmt.Errorf("entry %d is listed twice", i)
		}
		out = append(out, cert.Raw)
	}
	return out, nil
}

// checkValues refuses what decoding into Spec would lose: a null, an empty
// string, an empty list or object below the top, and a name written twice in
// one object under any case.
func checkValues(raw json.RawMessage) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('{') {
		return errors.New("the spec is not an object")
	}
	return walkObject(dec, "")
}

func walkObject(dec *json.Decoder, at string) error {
	seen := map[string]struct{}{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := tok.(string)
		if !ok {
			return fmt.Errorf("%s: a name is not a string", at)
		}
		if _, twice := seen[foldName(name)]; twice {
			return fmt.Errorf("%s%s: written twice", at, name)
		}
		seen[foldName(name)] = struct{}{}
		if err := walkValue(dec, at+name); err != nil {
			return err
		}
	}
	_, err := dec.Token()
	return err
}

func walkValue(dec *json.Decoder, at string) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case nil, "":
		return fmt.Errorf("%s: no value (leave the field out instead)", at)
	case json.Delim('{'), json.Delim('['):
		if !dec.More() {
			return fmt.Errorf("%s: empty (leave the field out instead)", at)
		}
	}
	switch tok {
	case json.Delim('{'):
		return walkObject(dec, at+".")
	case json.Delim('['):
		for i := 0; dec.More(); i++ {
			if err := walkValue(dec, fmt.Sprintf("%s[%d]", at, i)); err != nil {
				return err
			}
		}
		_, err = dec.Token()
	}
	return err
}

// foldName folds a name the way encoding/json matches it to a field.
func foldName(name string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, name)
}
