package serviceplane

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
)

func TestManifest_Validate(t *testing.T) {
	cases := []struct {
		field string
		edit  func(*Manifest)
	}{
		{"tenant", func(m *Manifest) { m.Tenant = " " }},
		{"name", func(m *Manifest) { m.Name = "Web_1" }},
		{"containers[0].image.reference", func(m *Manifest) { m.Containers[0].Image.Reference = "" }},
		{"containers[0].image.provenance", func(m *Manifest) { m.Containers[0].Image.Provenance = "" }},
		{"containers[0].image.digest", func(m *Manifest) { m.Containers[0].Image.Digest = "sha256:abc" }},
		{"containers[0].image.digest", func(m *Manifest) { m.Containers[0].Image.Digest = "md5:" + strings.Repeat("a", 32) }},
		{"containers[0].image.digest", func(m *Manifest) { m.Containers[0].Image.Digest = "sha256:" + strings.Repeat("AB", 32) }},
		{"policy", func(m *Manifest) { m.Policy.Network = "" }},
		{"resources.milli_cpu", func(m *Manifest) { m.Resources.MilliCPU = 0 }},
		{"resources.memory_bytes", func(m *Manifest) { m.Resources.MemoryBytes = -1 }},
		{"role", func(m *Manifest) { m.Role = " " }},
		{"role", func(m *Manifest) { m.Role = "ops@acme" }},
		{"role", func(m *Manifest) { m.Role = "ops team" }},
		{"role", func(m *Manifest) { m.Role = "so" }},
		{"namespace", func(m *Manifest) { m.Namespace = "Team_A" }},
		{"namespace", func(m *Manifest) { m.Namespace = "sys-core" }},
		{"namespace", func(m *Manifest) { m.Namespace = "ext-pkg" }},
		{"class", func(m *Manifest) { m.Class = "privileged" }},
		{"volumes.name", func(m *Manifest) { m.Volumes = append(m.Volumes, m.Volumes[0]) }},
		{"volumes.mount_path", func(m *Manifest) { m.Volumes[0].MountPath = "data" }},
		{"volumes.size_bytes", func(m *Manifest) { m.Volumes[0].SizeBytes = 0 }},
		{"ports.protocol", func(m *Manifest) { m.Ports[0].Protocol = "sctp" }},
		{"ports.port", func(m *Manifest) { m.Ports[0].Port = 0 }},
		{"ports.port", func(m *Manifest) { m.Ports = append(m.Ports, Port{Name: "alt", Port: 8443, Protocol: "tcp"}) }},
		{"ports.name", func(m *Manifest) { m.Ports = append(m.Ports, Port{Name: "https", Port: 9443, Protocol: "tcp"}) }},
		{"ports.name", func(m *Manifest) { m.Ports = append(m.Ports, Port{Name: "https", Port: 8443, Protocol: "udp"}) }},
		{"ports.name", func(m *Manifest) {
			m.Ports = []Port{{Name: "https", Port: 8443, Protocol: "udp"}, {Name: "https", Port: 8443, Protocol: "tcp"}}
		}},
	}
	if err := validManifest().Validate(); err != nil {
		t.Fatalf("valid manifest refused: %v", err)
	}
	for _, c := range cases {
		m := validManifest()
		c.edit(m)
		err := m.Validate()
		wantErr(t, err, ErrInvalidManifest)
		if !strings.Contains(err.Error(), c.field+":") {
			t.Errorf("%s: error %q does not name the field", c.field, err)
		}
	}
}

// TestManifest_RoleNamesAnyStoredRoleOfTheTenant: the role is any role name
// the tenant may have stored, its own as well as a built-in one; whether the
// tenant stored it is the RBAC grant's check.
func TestManifest_RoleNamesAnyStoredRoleOfTheTenant(t *testing.T) {
	for _, r := range []string{"auditor", "billing-reader", "ops.deploy"} {
		m := validManifest()
		m.Role = r
		if err := m.Validate(); err != nil {
			t.Errorf("role %q refused: %v", r, err)
		}
	}
}

// TestManifest_Namespace: an unnamed namespace is the default one, a tenant
// may name its own, and only the system tenant may use sys- and ext-.
func TestManifest_Namespace(t *testing.T) {
	m := validManifest()
	if got := m.NamespaceOrDefault(); got != DefaultNamespace {
		t.Fatalf("NamespaceOrDefault = %q, want %q", got, DefaultNamespace)
	}
	m.Namespace = "team-a"
	if err := m.Validate(); err != nil {
		t.Fatalf("namespace team-a refused: %v", err)
	}
	if got := m.NamespaceOrDefault(); got != "team-a" {
		t.Fatalf("NamespaceOrDefault = %q, want team-a", got)
	}
	sys := validManifest()
	sys.Tenant = qrdbsdk.SystemTenantID
	sys.Namespace = "sys-core"
	if err := sys.Validate(); err != nil {
		t.Fatalf("the system tenant's sys- namespace refused: %v", err)
	}
}

func TestSign_VerifiesForEachKeyType(t *testing.T) {
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	p256, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	for name, key := range map[string]crypto.Signer{"ed25519": ed, "p256": p256, "p384": p384} {
		sm, err := Sign(validManifest(), name, key)
		if err != nil {
			t.Fatalf("%s: sign: %v", name, err)
		}
		m, err := Keyring{name: key.Public()}.Verify(sm)
		if err != nil {
			t.Fatalf("%s: verify: %v", name, err)
		}
		if m.Name != "web" || len(m.Placement.Constraints) != 1 || m.Placement.Constraints[0].Values[0] != "a" {
			t.Fatalf("%s: verified manifest = %+v", name, m)
		}
	}
}

func TestSign_RefusesWhatItCannotSign(t *testing.T) {
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	if _, err := Sign(validManifest(), "r", rsaKey); err == nil {
		t.Fatal("an RSA key signed a manifest")
	}
	bad := validManifest()
	bad.Role = "so"
	if _, err := Sign(bad, "k", ed); err == nil {
		t.Fatal("an invalid manifest was signed")
	}
	if _, err := Sign(validManifest(), "", ed); err == nil {
		t.Fatal("a manifest was signed without a key id")
	}
}

func TestKeyring_RefusesTamperedUnknownAndWrongKey(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	sm, err := Sign(validManifest(), "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	tampered := *sm
	tampered.Payload = []byte(strings.Replace(string(sm.Payload), `"operator"`, `"admin"`, 1))
	cases := map[string]struct {
		ring Keyring
		sm   *SignedManifest
	}{
		"tampered":  {Keyring{"k1": pub}, &tampered},
		"unknown":   {Keyring{"k2": pub}, sm},
		"wrong key": {Keyring{"k1": other}, sm},
		"nil":       {Keyring{"k1": pub}, nil},
	}
	for name, c := range cases {
		if _, err := c.ring.Verify(c.sm); err == nil {
			t.Errorf("%s: verified", name)
		} else {
			wantErr(t, err, ErrSignature)
		}
	}
}

func TestKeyring_RefusesAnUnknownField(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	payload := []byte(`{"tenant":"acme","name":"web","privileged":true}`)
	sig := ed25519.Sign(key, append([]byte(ManifestDomain), payload...))
	_, err := Keyring{"k1": pub}.Verify(&SignedManifest{Payload: payload, KeyID: "k1", Signature: sig})
	wantErr(t, err, ErrInvalidManifest)
}

// TestKeyring_RefusesAFieldOfALaterVersion: a manifest that is valid apart
// from a field this version does not know is refused, as a version without
// isolationClass refuses a manifest that carries it.
func TestKeyring_RefusesAFieldOfALaterVersion(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring := Keyring{"k1": pub}
	for name, c := range map[string]struct {
		doc    any
		domain string
		verify func(payload, sig []byte) error
	}{
		"service": {validManifest(), ManifestDomain, func(payload, sig []byte) error {
			_, err := ring.Verify(&SignedManifest{Payload: payload, KeyID: "k1", Signature: sig})
			return err
		}},
		"job": {validJob(), jobDomain, func(payload, sig []byte) error {
			_, err := ring.VerifyJob(&SignedJob{Payload: payload, KeyID: "k1", Signature: sig})
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			known, err := json.Marshal(c.doc)
			if err != nil {
				t.Fatal(err)
			}
			sign := func(payload []byte) []byte { return ed25519.Sign(key, append([]byte(c.domain), payload...)) }
			if err := c.verify(known, sign(known)); err != nil {
				t.Fatalf("the manifest without the field is refused: %v", err)
			}
			later := append([]byte(`{"laterField":"x",`), known[1:]...)
			err = c.verify(later, sign(later))
			wantErr(t, err, ErrInvalidManifest)
			if !strings.Contains(err.Error(), `unknown field "laterField"`) {
				t.Fatalf("error = %v, want it to name the unknown field", err)
			}
		})
	}
}

func TestKeyring_RefusesTrailingData(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	body, err := json.Marshal(validManifest())
	if err != nil {
		t.Fatal(err)
	}
	payload := append(body, []byte("{}")...)
	sig := ed25519.Sign(key, append([]byte(ManifestDomain), payload...))
	_, err = Keyring{"k1": pub}.Verify(&SignedManifest{Payload: payload, KeyID: "k1", Signature: sig})
	wantErr(t, err, ErrInvalidManifest)
	var me *ManifestError
	if !errors.As(err, &me) || !strings.Contains(me.Reason, "trailing data") {
		t.Fatalf("trailing data = %v", err)
	}
}

func TestManifest_EmptyPerNodeIsEveryNode(t *testing.T) {
	m := validManifest()
	m.Scale = &Scale{PerNode: &[]placement.Constraint{}}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate = %v, want nil: an empty perNode matches every node", err)
	}
	if !m.perNode() {
		t.Fatal("perNode() = false, want true for an empty perNode")
	}
	if got := m.replicas(); got != 0 {
		t.Fatalf("replicas() = %d, want 0 for a perNode scale", got)
	}

	// The empty list survives signing: it is read back as perNode, never
	// as one replica.
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	sm, err := Sign(m, "k1", key)
	if err != nil {
		t.Fatalf("Sign = %v", err)
	}
	if !bytes.Contains(sm.Payload, []byte(`"perNode":[]`)) {
		t.Fatalf("signed payload %s does not keep \"perNode\":[]", sm.Payload)
	}
	got, err := Keyring{"k1": pub}.Verify(sm)
	if err != nil {
		t.Fatalf("Verify = %v", err)
	}
	if got.Scale == nil || got.Scale.PerNode == nil || len(*got.Scale.PerNode) != 0 || !got.perNode() {
		t.Fatalf("verified scale = %+v, want an empty perNode", got.Scale)
	}

	// A manifest that writes "perNode": [] decodes to the same scale.
	decoded := validManifest()
	if err := json.Unmarshal([]byte(`{"scale":{"perNode":[]}}`), decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.perNode() {
		t.Fatal("decoded perNode() = false, want true")
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("Validate of a decoded empty perNode = %v, want nil", err)
	}

	// A perNode scale has no count of its own: minAvailable stays bounded at 0.
	m.Scale.MinAvailable = 1
	var me *ManifestError
	if err := m.Validate(); !errors.As(err, &me) || me.Field != "scale.minAvailable" {
		t.Fatalf("Validate = %v, want a ManifestError on scale.minAvailable", err)
	}
}

// TestSign_RefusesANilPerNodeList signs a manifest and a release whose
// perNode points at a nil list, which would marshal as "perNode": null and
// fail verification, and expects both signers to refuse it; the same scale
// with an empty list signs and verifies.
func TestSign_RefusesANilPerNodeList(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ring := Keyring{"k1": pub}
	var nilList []placement.Constraint
	var me *ManifestError

	m := validManifest()
	m.Scale = &Scale{PerNode: &nilList}
	if err := m.Validate(); !errors.As(err, &me) || me.Field != "scale.perNode" {
		t.Fatalf("Validate = %v, want a ManifestError on scale.perNode", err)
	}
	if sm, err := Sign(m, "k1", key); !errors.As(err, &me) || me.Field != "scale.perNode" {
		t.Fatalf("Sign = %v, %v, want a ManifestError on scale.perNode", sm, err)
	}
	r := validRelease()
	r.Manifest.Scale = &Scale{PerNode: &nilList}
	if sr, err := SignRelease(r, "k1", key); !errors.As(err, &me) || me.Field != "scale.perNode" {
		t.Fatalf("SignRelease = %v, %v, want a ManifestError on scale.perNode", sr, err)
	}

	empty := []placement.Constraint{}
	m.Scale = &Scale{PerNode: &empty}
	sm, err := Sign(m, "k1", key)
	if err != nil {
		t.Fatalf("Sign of an empty perNode: %v", err)
	}
	if _, err := ring.Verify(sm); err != nil {
		t.Fatalf("Verify of an empty perNode: %v", err)
	}
	r.Manifest.Scale = &Scale{PerNode: &empty}
	sr, err := SignRelease(r, "k1", key)
	if err != nil {
		t.Fatalf("SignRelease of an empty perNode: %v", err)
	}
	if _, err := ring.VerifyRelease(sr); err != nil {
		t.Fatalf("VerifyRelease of an empty perNode: %v", err)
	}
}

// withScale is v's JSON with the scale (and, in a release, the manifest's
// scale) replaced by the raw scale given.
func withScale(t *testing.T, v any, inRelease bool, scale string) []byte {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if !inRelease {
		doc["scale"] = json.RawMessage(scale)
	} else {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(doc["manifest"], &m); err != nil {
			t.Fatal(err)
		}
		m["scale"] = json.RawMessage(scale)
		if doc["manifest"], err = json.Marshal(m); err != nil {
			t.Fatal(err)
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestVerify_RefusesANullPerNode signs a manifest and a release whose scale
// writes "perNode": null, under the key spellings encoding/json matches,
// and expects the refusal an empty perNode gets; an absent perNode still
// verifies.
func TestVerify_RefusesANullPerNode(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ring := Keyring{"k1": pub}
	verifyManifest := func(payload []byte) error {
		sig := ed25519.Sign(key, append([]byte(ManifestDomain), payload...))
		_, err := ring.Verify(&SignedManifest{Payload: payload, KeyID: "k1", Signature: sig})
		return err
	}
	verifyRelease := func(payload []byte) error {
		sig := ed25519.Sign(key, append([]byte(releaseDomain), payload...))
		_, err := ring.VerifyRelease(&SignedRelease{Payload: payload, KeyID: "k1", Signature: sig})
		return err
	}
	for _, scale := range []string{`{"perNode":null}`, `{"PERNODE":null}`, `{"perNode":null,"minAvailable":0}`} {
		var me *ManifestError
		if err := verifyManifest(withScale(t, validManifest(), false, scale)); !errors.As(err, &me) || me.Field != "scale.perNode" {
			t.Errorf("Verify of scale %s = %v, want a ManifestError on scale.perNode", scale, err)
		}
		if err := verifyRelease(withScale(t, validRelease(), true, scale)); !errors.As(err, &me) || me.Field != "scale.perNode" {
			t.Errorf("VerifyRelease of scale %s = %v, want a ManifestError on scale.perNode", scale, err)
		}
	}
	for _, scale := range []string{`{}`, `{"replicas":1}`, `null`} {
		if err := verifyManifest(withScale(t, validManifest(), false, scale)); err != nil {
			t.Errorf("Verify of scale %s: %v", scale, err)
		}
		if err := verifyRelease(withScale(t, validRelease(), true, scale)); err != nil {
			t.Errorf("VerifyRelease of scale %s: %v", scale, err)
		}
	}
}

// TestVerifyJob_RefusesServiceScaleAndRollout signs job manifests that
// carry the service-only scale or rollout and expects a refusal on that
// field at decode; the same job without them verifies.
func TestVerifyJob_RefusesServiceScaleAndRollout(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ring := Keyring{"k1": pub}
	verify := func(j *JobManifest) error {
		body, err := json.Marshal(j)
		if err != nil {
			t.Fatal(err)
		}
		sig := ed25519.Sign(key, append([]byte(jobDomain), body...))
		_, err = ring.VerifyJob(&SignedJob{Payload: body, KeyID: "k1", Signature: sig})
		return err
	}
	if err := verify(validJob()); err != nil {
		t.Fatalf("VerifyJob of a job without scale or rollout: %v", err)
	}
	cases := []struct {
		name  string
		edit  func(*JobManifest)
		field string
	}{
		{"scale", func(j *JobManifest) { j.Scale = &Scale{Replicas: intp(1)} }, "scale"},
		{"empty scale", func(j *JobManifest) { j.Scale = &Scale{} }, "scale"},
		{"rollout", func(j *JobManifest) { j.Rollout = &RolloutSpec{Strategy: strategyABSwitch} }, "rollout"},
		{"empty rollout", func(j *JobManifest) { j.Rollout = &RolloutSpec{} }, "rollout"},
	}
	for _, tc := range cases {
		j := validJob()
		tc.edit(j)
		err := verify(j)
		wantErr(t, err, ErrInvalidManifest)
		var me *ManifestError
		if !errors.As(err, &me) || me.Field != tc.field {
			t.Errorf("%s: VerifyJob = %v, want a ManifestError on %s", tc.name, err, tc.field)
		}
	}
}

// TestSignJob_RefusesServiceScaleAndRollout: SignJob validates before it
// signs, so a job carrying a service-only field is refused there, naming
// the field, and never signed into a job VerifyJob would refuse.
func TestSignJob_RefusesServiceScaleAndRollout(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := SignJob(validJob(), "k1", key); err != nil {
		t.Fatalf("SignJob of a job without scale or rollout: %v", err)
	}
	for field, edit := range map[string]func(*JobManifest){
		"scale":   func(j *JobManifest) { j.Scale = &Scale{Replicas: intp(1)} },
		"rollout": func(j *JobManifest) { j.Rollout = &RolloutSpec{Strategy: strategyABSwitch} },
	} {
		j := validJob()
		edit(j)
		sj, err := SignJob(j, "k1", key)
		var me *ManifestError
		if sj != nil || !errors.As(err, &me) || me.Field != field {
			t.Errorf("SignJob with %s = (signed %t, %v), want a ManifestError on %s", field, sj != nil, err, field)
		}
		if err := j.Validate(); !errors.As(err, &me) || me.Field != field {
			t.Errorf("Validate with %s = %v, want a ManifestError on %s", field, err, field)
		}
	}
}

// TestVerifyJob_RefusesAServiceOnlyKeyEvenWhenNull signs raw job payloads
// whose scale or rollout key is null, under the key spellings
// encoding/json matches: null decodes as the field omitted, and the key is
// refused all the same.
func TestVerifyJob_RefusesAServiceOnlyKeyEvenWhenNull(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ring := Keyring{"k1": pub}
	body, err := json.Marshal(validJob())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ key, value, field string }{
		{"scale", "null", "scale"},
		{"SCALE", "null", "scale"},
		{"rollout", "null", "rollout"},
		{"Rollout", "null", "rollout"},
		{"rollout", "{}", "rollout"},
	} {
		payload := append(bytes.TrimSuffix(bytes.Clone(body), []byte("}")), []byte(`,"`+c.key+`":`+c.value+`}`)...)
		sig := ed25519.Sign(key, append([]byte(jobDomain), payload...))
		_, err := ring.VerifyJob(&SignedJob{Payload: payload, KeyID: "k1", Signature: sig})
		var me *ManifestError
		if !errors.As(err, &me) || me.Field != c.field {
			t.Errorf("VerifyJob with %q: %s = %v, want a ManifestError on %s", c.key, c.value, err, c.field)
		}
	}
}

func TestManifestValidate_PerNodeBoundsMinAvailable(t *testing.T) {
	zone := []placement.Constraint{{Key: "zone", Operator: placement.OperatorIn, Values: []string{"a"}}}
	m := validManifest()
	m.Scale = &Scale{PerNode: &zone}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate of a perNode manifest: %v", err)
	}
	for _, n := range []int{1, 1000} {
		m.Scale.MinAvailable = n
		var me *ManifestError
		if err := m.Validate(); !errors.As(err, &me) || me.Field != "scale.minAvailable" {
			t.Fatalf("Validate with perNode and minAvailable %d = %v, want a ManifestError on scale.minAvailable", n, err)
		}
	}
}
