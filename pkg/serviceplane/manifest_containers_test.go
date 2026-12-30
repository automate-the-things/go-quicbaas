package serviceplane

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// unitManifest is a valid manifest whose unit is an init, a main and a
// sidecar container, each with its own image digest.
func unitManifest() *Manifest {
	m := validManifest()
	image := func(name, digest string) Image {
		return Image{
			Reference:  "registry.acme.internal/" + name,
			Digest:     "sha256:" + strings.Repeat(digest, 32),
			Provenance: "slsa://registry.acme.internal/" + name + "/provenance",
		}
	}
	m.Containers = []Container{
		{Name: "migrate", Role: RoleInit, Image: image("migrate", "11")},
		{Name: "web", Role: RoleMain, Image: image("web", "22")},
		{Name: "proxy", Role: RoleSidecar, Image: image("proxy", "33")},
	}
	return m
}

// wantManifestField asserts err is a ManifestError naming field.
func wantManifestField(t *testing.T, err error, field string) {
	t.Helper()
	var me *ManifestError
	if !errors.As(err, &me) || !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("error = %v, want a ManifestError on %s", err, field)
	}
	if me.Field != field {
		t.Fatalf("error names %q (%v), want %q", me.Field, err, field)
	}
}

func TestManifest_ContainersNeedOneMain(t *testing.T) {
	if err := unitManifest().Validate(); err != nil {
		t.Fatalf("an init, main and sidecar unit refused: %v", err)
	}
	cases := map[string]func(*Manifest){
		"no containers":    func(m *Manifest) { m.Containers = nil },
		"empty list":       func(m *Manifest) { m.Containers = []Container{} },
		"init and sidecar": func(m *Manifest) { m.Containers = append(m.Containers[:1:1], m.Containers[2]) },
		"only init": func(m *Manifest) {
			m.Containers = m.Containers[:1]
		},
	}
	for name, edit := range cases {
		m := unitManifest()
		edit(m)
		err := m.Validate()
		wantManifestField(t, err, "containers")
		if _, ok := m.MainContainer(); ok {
			t.Errorf("%s: MainContainer found a main container", name)
		}
	}
	// A second main is a main all the same.
	m := unitManifest()
	m.Containers[2].Role = RoleMain
	if err := m.Validate(); err != nil {
		t.Fatalf("two main containers refused: %v", err)
	}
	if c, ok := m.MainContainer(); !ok || c.Name != "web" {
		t.Fatalf("MainContainer = %+v, %v, want the first main, web", c, ok)
	}
}

func TestManifest_ContainerNamesAreUniqueLabels(t *testing.T) {
	cases := []struct {
		name  string
		field string
		edit  func(*Manifest)
	}{
		{"duplicate", "containers[2].name", func(m *Manifest) { m.Containers[2].Name = "migrate" }},
		{"upper case", "containers[1].name", func(m *Manifest) { m.Containers[1].Name = "Web" }},
		{"underscore", "containers[0].name", func(m *Manifest) { m.Containers[0].Name = "db_migrate" }},
		{"empty", "containers[1].name", func(m *Manifest) { m.Containers[1].Name = "" }},
		{"leading hyphen", "containers[2].name", func(m *Manifest) { m.Containers[2].Name = "-proxy" }},
		{"too long", "containers[0].name", func(m *Manifest) { m.Containers[0].Name = strings.Repeat("a", 64) }},
	}
	for _, c := range cases {
		m := unitManifest()
		c.edit(m)
		err := m.Validate()
		if err == nil {
			t.Fatalf("%s: validated", c.name)
		}
		wantManifestField(t, err, c.field)
	}
	// A name repeated across roles is refused as one repeated within a role.
	m := unitManifest()
	m.Containers[2].Name = "web"
	err := m.Validate()
	wantManifestField(t, err, "containers[2].name")
	if !strings.Contains(err.Error(), "containers[1].name") {
		t.Fatalf("error %q does not name the container it repeats", err)
	}
}

func TestManifest_UnknownRoleRefused(t *testing.T) {
	for _, r := range []ContainerRole{"daemon", "Main", "INIT", " sidecar", "ephemeral"} {
		m := unitManifest()
		m.Containers[2].Role = r
		err := m.Validate()
		if err == nil {
			t.Fatalf("role %q validated", r)
		}
		wantManifestField(t, err, "containers[2].role")
	}
	// An unknown role on the only main container is refused as an unknown
	// role, not read as main.
	m := unitManifest()
	m.Containers[1].Role = "primary"
	wantManifestField(t, m.Validate(), "containers[1].role")
}

func TestManifest_EmptyRoleIsMain(t *testing.T) {
	m := unitManifest()
	m.Containers[1].Role = ""
	if err := m.Validate(); err != nil {
		t.Fatalf("an empty role was not read as main: %v", err)
	}
	if got := m.Containers[1].RoleOrMain(); got != RoleMain {
		t.Fatalf("RoleOrMain = %q, want main", got)
	}
	if c, ok := m.MainContainer(); !ok || c.Name != "web" {
		t.Fatalf("MainContainer = %+v, %v, want web", c, ok)
	}
	// The roles that are named keep their meaning.
	if m.Containers[0].RoleOrMain() != RoleInit || m.Containers[2].RoleOrMain() != RoleSidecar {
		t.Fatalf("roles = %q, %q", m.Containers[0].RoleOrMain(), m.Containers[2].RoleOrMain())
	}

	// A signed manifest that omits the role verifies as a unit of one main.
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	one := validManifest()
	one.Containers[0].Role = ""
	sm, err := Sign(one, "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sm.Payload), `"role":""`) {
		t.Fatalf("payload writes an empty role: %s", sm.Payload)
	}
	got, err := Keyring{"k1": pub}.Verify(sm)
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := got.MainContainer(); !ok || c.Name != "web" {
		t.Fatalf("verified MainContainer = %+v, %v, want web", c, ok)
	}
}

func TestSign_CoversEveryContainer(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ring := Keyring{"k1": pub}
	m := unitManifest()
	sm, err := Sign(m, "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ring.Verify(sm)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Containers, m.Containers) {
		t.Fatalf("verified containers = %+v, want %+v", got.Containers, m.Containers)
	}
	var payload struct {
		Containers []Container `json:"containers"`
	}
	if err := json.Unmarshal(sm.Payload, &payload); err != nil || len(payload.Containers) != 3 {
		t.Fatalf("signed payload containers = %+v, %v", payload.Containers, err)
	}

	// Changing any one container's image, name or role in the signed
	// payload, or dropping a container, breaks the signature.
	tampers := map[string][2]string{
		"init digest":    {strings.Repeat("11", 32), strings.Repeat("44", 32)},
		"main digest":    {strings.Repeat("22", 32), strings.Repeat("44", 32)},
		"sidecar digest": {strings.Repeat("33", 32), strings.Repeat("44", 32)},
		"sidecar name":   {`"name":"proxy"`, `"name":"proxx"`},
		"init role":      {`"role":"init"`, `"role":"main"`},
		"sidecar role":   {`"role":"sidecar"`, `"role":"init"`},
	}
	for name, tm := range tampers {
		if !strings.Contains(string(sm.Payload), tm[0]) {
			t.Fatalf("%s: payload lacks %s: %s", name, tm[0], sm.Payload)
		}
		tampered := *sm
		tampered.Payload = []byte(strings.Replace(string(sm.Payload), tm[0], tm[1], 1))
		if _, err := ring.Verify(&tampered); !errors.Is(err, ErrSignature) {
			t.Errorf("%s: Verify = %v, want ErrSignature", name, err)
		}
	}
	dropped := unitManifest()
	dropped.Containers = dropped.Containers[1:]
	other, err := Sign(dropped, "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	swapped := *sm
	swapped.Payload = other.Payload
	if _, err := ring.Verify(&swapped); !errors.Is(err, ErrSignature) {
		t.Errorf("a payload without the init container verified under the unit's signature: %v", err)
	}
}
