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

package pluginadmission

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
	"github.com/jeremyhahn/go-quicbaas/pkg/processunit"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// newKey makes a key at run time and returns its DER public key. No key of
// these tests is ever written to a file.
func newKey(t *testing.T) []byte {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// newCert makes a self-signed certificate at run time and returns its DER.
func newCert(t *testing.T, name string, ca bool) []byte {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: ca, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func pemOf(kind string, ders ...[]byte) []byte {
	var out []byte
	for _, der := range ders {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})...)
	}
	return out
}

func anchored(keys ...[]byte) Evaluator {
	return Evaluator{anchors: pemOf("PUBLIC KEY", keys...)}
}

// ourFacts are the facts of a package signed under key that asks for no more
// than the built-in default gives.
func ourFacts(key []byte) Facts {
	return Facts{
		Plugin: "hello", Key: key, LogProof: true, ProvenanceLevel: 1,
		Isolation: IsolationContainer, Scope: ScopeTenant, Tenancy: TenancyTenant,
		Units: []Unit{{Class: processunit.ClassContainer, IsolationClass: serviceplane.IsolationNode}},
	}
}

func specJSON(t *testing.T, spec Spec) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func evaluate(t *testing.T, e Evaluator, raw json.RawMessage, f Facts) policy.Decision {
	t.Helper()
	if err := e.Validate(raw); err != nil {
		t.Fatalf("Validate(%s): %v", raw, err)
	}
	d, err := e.Evaluate(context.Background(), raw, f)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	return d
}

func wantDenied(t *testing.T, d policy.Decision, reason string) {
	t.Helper()
	if d.Allow || !strings.Contains(d.Reason, reason) {
		t.Errorf("decision = %+v, want a refusal naming %q", d, reason)
	}
}

// TestValidate_EachField: each field is accepted with a right value and
// refused with a wrong one, by an error that names the field.
func TestValidate_EachField(t *testing.T) {
	leaf := string(pemOf("CERTIFICATE", newCert(t, "publisher", false)))
	root := string(pemOf("CERTIFICATE", newCert(t, "root", true)))
	quote := func(v string) string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	cases := []struct {
		field string
		good  []string
		bad   []string
	}{
		{"publishers", []string{
			`{"classes":["ours"]}`,
			`{"classes":["ours","verified","outside"],"roots":[` + quote(root) + `]}`,
			`{"certificates":[` + quote(leaf) + `],"roots":[` + quote(root) + `]}`,
		}, []string{
			`{}`, `{"classes":[]}`, `{"classes":["friends"]}`, `{"classes":["ours","ours"]}`,
			`{"roots":[` + quote(root) + `]}`,
			`{"classes":["verified"]}`, `{"classes":["outside"]}`, `{"certificates":[` + quote(leaf) + `]}`,
			`{"classes":["verified"],"roots":["not a certificate"]}`,
			`{"classes":["verified"],"roots":[` + quote(leaf) + `]}`,
			`{"classes":["verified"],"roots":[` + quote(root+root) + `]}`,
			`{"certificates":["x"],"roots":[` + quote(root) + `]}`,
			`{"certificates":[` + quote(string(pemOf("PUBLIC KEY", newKey(t)))) + `],"roots":[` + quote(root) + `]}`,
			`{"certificates":[` + quote(string(pemOf("CERTIFICATE", []byte("not DER")))) + `],"roots":[` + quote(root) + `]}`,
			`{"certificates":[` + quote(leaf) + `,` + quote(leaf) + `],"roots":[` + quote(root) + `]}`,
			`{"classes":["verified"],"roots":[` + quote(root) + `,` + quote(root) + `]}`,
		}},
		{"transparency", []string{`"required"`}, []string{`"optional"`, `""`, `"no"`, `true`}},
		{"provenance", []string{`{"level":0}`, `{"level":3}`}, []string{`{}`, `{"level":-1}`, `{"level":4}`, `{"level":"1"}`}},
		{"sbom", []string{`"required"`, `"optional"`}, []string{`""`, `"maybe"`, `1`}},
		{"isolation", []string{
			`{"ours":"container"}`, `{"ours":"vm","verified":"vm","outside":"confidential-vm"}`,
		}, []string{`{}`, `{"ours":"process"}`, `{"ours":""}`, `{"friends":"vm"}`, `"vm"`}},
		{"ceiling", []string{
			`{"permissions":["jobs:read"],"devices":["/dev/fuse"],"mounts":[{"path":"/srv/data","mode":"ro"}]}`,
			`{"mounts":[{"path":"/srv/data","mode":"rw"}]}`,
		}, []string{
			`{}`, `{"permissions":[]}`, `{"permissions":["jobs"]}`, `{"permissions":["jobs:"]}`, `{"permissions":["*:*"]}`,
			`{"permissions":["jobs:read","jobs:read"]}`,
			`{"devices":["fuse"]}`, `{"devices":["/dev/../etc/shadow"]}`, `{"devices":["/dev"]}`,
			`{"mounts":[{"path":"srv","mode":"ro"}]}`, `{"mounts":[{"path":"/srv/../etc","mode":"ro"}]}`,
			`{"mounts":[{"path":"/srv","mode":"x"}]}`, `{"mounts":[{"path":"/srv"}]}`,
		}},
		{"scope", []string{`["system"]`, `["system","tenant"]`}, []string{`[]`, `["node"]`, `["tenant","tenant"]`, `"tenant"`}},
		{"tenancy", []string{`"tenant"`, `"shared"`}, []string{`""`, `"both"`}},
		{"egress", []string{
			`{"allow":[{"host":"api.example.com","port":443},{"host":"*.example.org","port":8443}],` +
				`"privateRanges":["10.1.0.0/16","fd00:1::/32"],"deny":["bad.example.org","*.bad.example.org"]}`,
		}, []string{
			`{}`, `{"allow":[]}`, `{"allow":[{"host":"*","port":443}]}`, `{"allow":[{"host":"a.*.com","port":443}]}`,
			`{"allow":[{"host":"https://example.com","port":443}]}`, `{"allow":[{"host":"","port":443}]}`,
			`{"allow":[{"host":"169.254.169.254","port":80}]}`, `{"allow":[{"host":"::1","port":80}]}`,
			`{"allow":[{"host":"example.com"}]}`, `{"allow":[{"host":"example.com","port":65536}]}`,
			`{"privateRanges":["8.8.8.0/24"]}`, `{"privateRanges":["10.0.0.0/7"]}`, `{"privateRanges":["10.1.2.3/16"]}`,
			`{"privateRanges":["169.254.0.0/16"]}`, `{"privateRanges":["10.0.0.1"]}`, `{"deny":["*"]}`, `{"deny":[""]}`,
		}},
		{"inspection", []string{
			`{"mode":"required","bypass":["bank.example.com"]}`, `{"mode":"optional"}`,
		}, []string{`{}`, `{"mode":"off"}`, `{"bypass":["bank.example.com"]}`, `{"mode":"required","bypass":["*"]}`}},
		{"conformance", []string{
			`{"results":["release-pipeline","operator"],"suites":["v1.2.0"]}`,
		}, []string{
			`{}`, `{"suites":["v1.2.0"]}`, `{"results":["publisher"]}`, `{"results":["anyone"]}`,
			`{"results":["operator"],"suites":["1.2"]}`, `{"results":["operator"],"suites":["v01.2.0"]}`,
		}},
		{"providers", []string{
			`[{"class":"secret-store","custody":"provider-envelope"}]`, `[{"class":"dns"}]`,
		}, []string{
			`[]`, `[{}]`, `[{"class":"secret-store"}]`, `[{"class":"secret-store","custody":"plain"}]`,
			`[{"class":"dns","custody":"provider-envelope"}]`, `[{"class":"Key-Store"}]`,
			`[{"class":"key-store"}]`, `[{"class":"seal-strategy"}]`, `[{"class":"verifier-format"}]`, `[{"class":"storage"}]`,
			`[{"class":"dns"},{"class":"dns"}]`,
		}},
		{"attestation", []string{`"required"`, `"optional"`}, []string{`""`, `"never"`}},
		{"launchSet", []string{`["quicbaas.okta","com.example.billing"]`}, []string{
			`[]`, `[""]`, `["hello"]`, `["Hello World"]`, `["hello","hello"]`, `["com..billing"]`, `["com.Example.billing"]`,
			`["quicbaas.okta","quicbaas.okta"]`,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.field, func(t *testing.T) {
			for _, v := range tc.good {
				if err := (Evaluator{}).Validate(json.RawMessage(`{"` + tc.field + `":` + v + `}`)); err != nil {
					t.Errorf("%s = %s: %v", tc.field, v, err)
				}
			}
			for _, v := range append([]string{`null`}, tc.bad...) {
				err := (Evaluator{}).Validate(json.RawMessage(`{"` + tc.field + `":` + v + `}`))
				if err == nil || !strings.Contains(err.Error(), tc.field) {
					t.Errorf("%s = %s: err = %v, want a refusal naming the field", tc.field, v, err)
				}
			}
		})
	}
	if err := (Evaluator{}).Validate(json.RawMessage(`{}`)); err != nil {
		t.Errorf("an empty spec is the built-in default: %v", err)
	}
}

// TestValidate_UnknownFieldRefused: a field the kind does not have, at any
// depth, a field written twice and data after the spec are refused.
func TestValidate_UnknownFieldRefused(t *testing.T) {
	for _, raw := range []string{
		`{"publisher":{"classes":["ours"]}}`,
		`{"publishers":{"classes":["ours"],"keys":["k"]}}`,
		`{"egress":{"allow":[{"host":"example.com","port":443,"path":"/"}]}}`,
		`{"sbom":"required","sbom":"optional"}`,
		`{"sbom":"required","SBOM":"optional"}`,
		`{"isolation":{"ours":"vm","ours":"container"}}`,
		`{"sbom":"required"} {}`,
		`{"sbom":"required"`,
		`[]`,
		``,
	} {
		if err := (Evaluator{}).Validate(json.RawMessage(raw)); err == nil {
			t.Errorf("Validate(%s) accepted it", raw)
		}
	}
}

// TestDefault_AdmitsOursOnly: with no document only a package signed for an
// anchor of the build is admitted, with its evidence and at the isolation
// floor; a verified and an outside publisher are refused.
func TestDefault_AdmitsOursOnly(t *testing.T) {
	ours := newKey(t)
	e := anchored(ours)
	d, err := e.EvaluateDefault(ourFacts(ours))
	if err != nil {
		t.Fatal(err)
	}
	if !d.Allow || d.Kind != policy.KindPluginAdmission || !strings.Contains(d.Reason, "built-in default") {
		t.Errorf("our package: decision = %+v", d)
	}
	if d := evaluate(t, e, json.RawMessage(`{}`), ourFacts(ours)); !d.Allow {
		t.Errorf("our package under an empty spec: decision = %+v", d)
	}
	for name, tc := range map[string]struct {
		change func(*Facts)
		reason string
	}{
		"outside":        {func(f *Facts) { f.Key = newKey(t) }, "publisher"},
		"verified":       {func(f *Facts) { f.Key, f.Verified = newKey(t), true }, "publisher"},
		"no signature":   {func(f *Facts) { f.Key = nil }, "publisher"},
		"no log proof":   {func(f *Facts) { f.LogProof = false }, "transparency"},
		"no provenance":  {func(f *Facts) { f.ProvenanceLevel = 0 }, "provenance"},
		"bare process":   {func(f *Facts) { f.Isolation = "process" }, "isolation"},
		"no isolation":   {func(f *Facts) { f.Isolation = "" }, "isolation"},
		"unknown scope":  {func(f *Facts) { f.Scope = "node" }, "scope"},
		"shared tenancy": {func(f *Facts) { f.Tenancy = TenancyShared }, "tenancy"},
		"no tenancy":     {func(f *Facts) { f.Tenancy = "" }, "tenancy"},
	} {
		t.Run(name, func(t *testing.T) {
			f := ourFacts(ours)
			tc.change(&f)
			d, err := e.EvaluateDefault(f)
			if err != nil {
				t.Fatal(err)
			}
			wantDenied(t, d, tc.reason)
		})
	}
}

// TestDefault_NoAnchorAdmitsNothing: the anchor file of this build parses,
// and while it holds no release key no package is ours, whatever signed it.
// An anchor file that cannot be read admits nothing either.
func TestDefault_NoAnchorAdmitsNothing(t *testing.T) {
	shipped, err := parseAnchors(anchorPEM)
	if err != nil {
		t.Fatalf("the shipped anchor file: %v", err)
	}
	if len(anchorPEM) == 0 {
		t.Error("the shipped anchor file is not in the build")
	}
	none := Evaluator{anchors: []byte("# no key\n")}
	for name, e := range map[string]Evaluator{"no anchor": none, "shipped": {}} {
		if name == "shipped" && len(shipped) > 0 {
			continue
		}
		for _, key := range [][]byte{newKey(t), nil, {}} {
			d, err := e.EvaluateDefault(ourFacts(key))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			wantDenied(t, d, "publisher")
		}
	}

	key := newKey(t)
	whole := pemOf("PUBLIC KEY", key)
	for name, raw := range map[string][]byte{
		"a private key block": append(pemOf("PRIVATE KEY", key), whole...),
		"a certificate":       pemOf("CERTIFICATE", newCert(t, "root", true)),
		"a block cut short":   append(bytes.Clone(whole), whole[:len(whole)/2]...),
		"not a public key":    pemOf("PUBLIC KEY", []byte("not DER")),
		"data after the key":  pemOf("PUBLIC KEY", append(bytes.Clone(key), 0)),
		"the same key twice":  append(bytes.Clone(whole), whole...),
	} {
		d, err := Evaluator{anchors: raw}.EvaluateDefault(ourFacts(key))
		if err == nil || d.Allow {
			t.Errorf("%s: decision = %+v, err = %v, want an error and no admission", name, d, err)
		}
	}
}

// TestEvaluate_PublisherNotAllowedRefused: a document admits the publishers
// it names, by class or by certificate, and only below the roots it names.
func TestEvaluate_PublisherNotAllowedRefused(t *testing.T) {
	ours, leaf, root := newKey(t), newCert(t, "publisher", false), newCert(t, "root", true)
	e := anchored(ours)
	roots := []string{string(pemOf("CERTIFICATE", root))}
	theirs := ourFacts(newKey(t))
	theirs.Certificate, theirs.Root = leaf, root
	verified := theirs
	verified.Verified = true
	otherRoot := verified
	otherRoot.Root = newCert(t, "other root", true)
	noRoot := verified
	noRoot.Root = nil
	otherLeaf := theirs
	otherLeaf.Certificate = newCert(t, "someone", false)
	noLeaf := verified
	noLeaf.Certificate = nil

	byVerified := Spec{Publishers: &Publishers{Classes: []Class{ClassVerified}, Roots: roots}}
	byOutside := Spec{Publishers: &Publishers{Classes: []Class{ClassOutside}, Roots: roots}}
	byCert := Spec{Publishers: &Publishers{Certificates: []string{string(pemOf("CERTIFICATE", leaf))}, Roots: roots}}
	for _, tc := range []struct {
		name  string
		spec  Spec
		facts Facts
		allow bool
	}{
		{"verified class, verified publisher", byVerified, verified, true},
		{"verified class, outside publisher", byVerified, theirs, false},
		{"verified class, another root", byVerified, otherRoot, false},
		{"verified class, no root", byVerified, noRoot, false},
		{"verified class, no certificate", byVerified, noLeaf, false},
		{"verified class, our package", byVerified, ourFacts(ours), false},
		{"outside class, outside publisher", byOutside, theirs, true},
		{"outside class, verified publisher", byOutside, verified, false},
		{"certificate, its publisher", byCert, theirs, true},
		{"certificate, another publisher", byCert, otherLeaf, false},
		{"certificate, another root", byCert, func() Facts { f := theirs; f.Root = otherRoot.Root; return f }(), false},
		{"certificate, our package", byCert, ourFacts(ours), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := evaluate(t, e, specJSON(t, tc.spec), tc.facts)
			if tc.allow {
				if !d.Allow {
					t.Errorf("decision = %+v, want allowed", d)
				}
				return
			}
			wantDenied(t, d, "publisher")
		})
	}

	// A package whose signature did not verify carries no key, and no document
	// admits it, whatever else its facts say.
	const noSignature = "publisher: the package has no verified signature"
	for _, tc := range []struct {
		name  string
		spec  Spec
		facts Facts
	}{
		{"outside class", byOutside, theirs},
		{"verified class", byVerified, verified},
		{"certificate and its root", byCert, theirs},
	} {
		for form, key := range map[string][]byte{"nil key": nil, "empty key": {}} {
			t.Run(tc.name+", "+form, func(t *testing.T) {
				f := tc.facts
				f.Key = key
				d := evaluate(t, e, specJSON(t, tc.spec), f)
				if d.Allow || !strings.HasPrefix(d.Reason, noSignature) {
					t.Errorf("decision = %+v, want a refusal beginning with %q", d, noSignature)
				}
			})
		}
	}
}

// TestEvaluate_EachRequirement: a document raises or lifts each requirement
// Evaluate decides.
func TestEvaluate_EachRequirement(t *testing.T) {
	ours := newKey(t)
	e := anchored(ours)
	for _, tc := range []struct {
		name, spec string
		change     func(*Facts)
		denied     string
	}{
		{"log proof missing", `{"transparency":"required"}`, func(f *Facts) { f.LogProof = false }, "transparency"},
		{"provenance raised", `{"provenance":{"level":2}}`, func(*Facts) {}, "provenance"},
		{"provenance reached", `{"provenance":{"level":2}}`, func(f *Facts) { f.ProvenanceLevel = 3 }, ""},
		{"provenance lifted", `{"provenance":{"level":0}}`, func(f *Facts) { f.ProvenanceLevel = 0 }, ""},
		{"SBOM missing", `{"sbom":"required"}`, func(*Facts) {}, "SBOM"},
		{"SBOM there", `{"sbom":"required"}`, func(f *Facts) { f.SBOM = true }, ""},
		{"floor raised", `{"isolation":{"ours":"vm"}}`, func(*Facts) {}, "isolation"},
		{"floor reached", `{"isolation":{"ours":"vm"}}`, func(f *Facts) { *f = runsAs(*f, IsolationConfidentialVM) }, ""},
		{"floor of another class", `{"isolation":{"outside":"vm"}}`, func(*Facts) {}, ""},
		{"scope narrowed", `{"scope":["system"]}`, func(*Facts) {}, "scope"},
		{"scope kept", `{"scope":["system"]}`, func(f *Facts) { f.Scope = ScopeSystem }, ""},
		{"shared allowed", `{"tenancy":"shared"}`, func(f *Facts) { f.Tenancy = TenancyShared }, ""},
		{"shared allows tenant", `{"tenancy":"shared"}`, func(*Facts) {}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := ourFacts(ours)
			tc.change(&f)
			d := evaluate(t, e, json.RawMessage(tc.spec), f)
			if tc.denied != "" {
				wantDenied(t, d, tc.denied)
			} else if !d.Allow {
				t.Errorf("decision = %+v, want allowed", d)
			}
		})
	}
	if _, err := e.Evaluate(context.Background(), json.RawMessage(`{}`), "facts"); err == nil {
		t.Error("an input that is not Facts was decided")
	}
	if _, err := e.Evaluate(context.Background(), json.RawMessage(`{"sbom":"no"}`), ourFacts(ours)); err == nil {
		t.Error("an invalid spec was decided")
	}
}

// TestAnchor_TwoReleaseKeysDuringAChange: while the release key changes the
// build holds the old and the new one, and a package signed under either is
// ours; once the old one is taken out its packages are no longer ours.
func TestAnchor_TwoReleaseKeysDuringAChange(t *testing.T) {
	previous, next := newKey(t), newKey(t)
	admits := func(e Evaluator, key []byte) bool {
		t.Helper()
		d, err := e.EvaluateDefault(ourFacts(key))
		if err != nil {
			t.Fatal(err)
		}
		return d.Allow
	}
	both := Evaluator{anchors: append([]byte("# the release keys\n"), pemOf("PUBLIC KEY", previous, next)...)}
	if !admits(both, previous) || !admits(both, next) {
		t.Error("a package signed under one of two release keys is not admitted")
	}
	if admits(both, newKey(t)) {
		t.Error("a package signed under a third key is admitted")
	}
	after := anchored(next)
	if admits(after, previous) || !admits(after, next) {
		t.Error("after the change only the new key's packages are ours")
	}
}
