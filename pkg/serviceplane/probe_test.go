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

package serviceplane

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/callertest"
)

// probePorts are the ports the probe tests name: a tcp port and a udp one.
var probePorts = []Port{
	{Name: "http", Port: 8080, Protocol: "tcp"},
	{Name: "dns", Port: 53, Protocol: "udp"},
}

// wantProbeField asserts err is a ProbeError naming field.
func wantProbeField(t *testing.T, err error, field string) {
	t.Helper()
	var pe *ProbeError
	if !errors.As(err, &pe) || !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("error = %v, want a ProbeError on %s", err, field)
	}
	if pe.Field != field {
		t.Fatalf("error names %q (%v), want %q", pe.Field, err, field)
	}
}

func TestProbe_Validate(t *testing.T) {
	exec := func() *ExecProbe { return &ExecProbe{Command: []string{"/bin/check", "--live"}} }
	httpGet := func() *HTTPGetProbe { return &HTTPGetProbe{Path: "/healthz", Port: "http"} }
	tcp := func() *TCPSocketProbe { return &TCPSocketProbe{Port: "http"} }
	const at = "containers[1].livenessProbe"
	cases := []struct {
		name  string
		probe Probe
		field string // empty: valid
	}{
		{"exec", Probe{Exec: exec()}, ""},
		{"httpGet", Probe{HTTPGet: httpGet()}, ""},
		{"tcpSocket", Probe{TCPSocket: tcp()}, ""},
		{"every timing at its least", Probe{Exec: exec(), PeriodSeconds: intp(1), TimeoutSeconds: intp(1), FailureThreshold: intp(1), SuccessThreshold: intp(1), InitialDelaySeconds: intp(0)}, ""},
		{"no handler", Probe{PeriodSeconds: intp(5)}, at},
		{"exec and httpGet", Probe{Exec: exec(), HTTPGet: httpGet()}, at},
		{"httpGet and tcpSocket", Probe{HTTPGet: httpGet(), TCPSocket: tcp()}, at},
		{"all three handlers", Probe{Exec: exec(), HTTPGet: httpGet(), TCPSocket: tcp()}, at},
		{"empty command", Probe{Exec: &ExecProbe{}}, at + ".exec.command"},
		{"empty program", Probe{Exec: &ExecProbe{Command: []string{" ", "x"}}}, at + ".exec.command[0]"},
		{"relative path", Probe{HTTPGet: &HTTPGetProbe{Path: "healthz", Port: "http"}}, at + ".httpGet.path"},
		{"empty path", Probe{HTTPGet: &HTTPGetProbe{Port: "http"}}, at + ".httpGet.path"},
		{"httpGet on a udp port", Probe{HTTPGet: &HTTPGetProbe{Path: "/", Port: "dns"}}, at + ".httpGet.port"},
		{"httpGet on an undeclared port", Probe{HTTPGet: &HTTPGetProbe{Path: "/", Port: "admin"}}, at + ".httpGet.port"},
		{"tcpSocket on a udp port", Probe{TCPSocket: &TCPSocketProbe{Port: "dns"}}, at + ".tcpSocket.port"},
		{"tcpSocket on an undeclared port", Probe{TCPSocket: &TCPSocketProbe{Port: "8080"}}, at + ".tcpSocket.port"},
		{"period 0", Probe{Exec: exec(), PeriodSeconds: intp(0)}, at + ".periodSeconds"},
		{"timeout 0", Probe{Exec: exec(), TimeoutSeconds: intp(0)}, at + ".timeoutSeconds"},
		{"failure threshold 0", Probe{Exec: exec(), FailureThreshold: intp(0)}, at + ".failureThreshold"},
		{"success threshold 0", Probe{Exec: exec(), SuccessThreshold: intp(0)}, at + ".successThreshold"},
		{"negative period", Probe{Exec: exec(), PeriodSeconds: intp(-1)}, at + ".periodSeconds"},
		{"negative initial delay", Probe{Exec: exec(), InitialDelaySeconds: intp(-1)}, at + ".initialDelaySeconds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.probe.Validate(at, probePorts)
			if tc.field == "" {
				if err != nil {
					t.Fatalf("Validate = %v, want nil", err)
				}
				return
			}
			wantProbeField(t, err, tc.field)
		})
	}

	t.Run("defaults", func(t *testing.T) {
		p := Probe{Exec: exec()}
		got := []int{p.PeriodOrDefault(), p.TimeoutOrDefault(), p.FailureThresholdOrDefault(), p.SuccessThresholdOrDefault(), p.InitialDelayOrDefault()}
		want := []int{10, 1, 3, 1, 0}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("defaults = %v, want %v", got, want)
			}
		}
		set := Probe{Exec: exec(), PeriodSeconds: intp(7), TimeoutSeconds: intp(2), FailureThreshold: intp(5), SuccessThreshold: intp(4), InitialDelaySeconds: intp(9)}
		got = []int{set.PeriodOrDefault(), set.TimeoutOrDefault(), set.FailureThresholdOrDefault(), set.SuccessThresholdOrDefault(), set.InitialDelayOrDefault()}
		want = []int{7, 2, 5, 4, 9}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("set timings = %v, want %v", got, want)
			}
		}
	})
}

// probedManifest is unitManifest with the tcp port http, the udp port dns,
// an httpGet liveness probe on main (containers[1]) and an exec readiness
// probe and a tcpSocket startup probe on the sidecar (containers[2]).
func probedManifest() *Manifest {
	m := unitManifest()
	m.Ports = []Port{{Name: "http", Port: 8080, Protocol: "tcp"}, {Name: "dns", Port: 53, Protocol: "udp"}}
	m.Containers[1].LivenessProbe = &Probe{HTTPGet: &HTTPGetProbe{Path: "/healthz", Port: "http"}, FailureThreshold: intp(4)}
	m.Containers[2].ReadinessProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/ready"}}, PeriodSeconds: intp(5)}
	m.Containers[2].StartupProbe = &Probe{TCPSocket: &TCPSocketProbe{Port: "http"}, InitialDelaySeconds: intp(2)}
	return m
}

func TestManifest_ProbesPerContainer(t *testing.T) {
	if err := probedManifest().Validate(); err != nil {
		t.Fatalf("different probes on main and sidecar refused: %v", err)
	}

	// Any probe on the init container is refused: it is never served.
	for name, set := range map[string]func(*Container){
		"livenessProbe":  func(c *Container) { c.LivenessProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/true"}}} },
		"readinessProbe": func(c *Container) { c.ReadinessProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/true"}}} },
		"startupProbe":   func(c *Container) { c.StartupProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/true"}}} },
	} {
		m := probedManifest()
		set(&m.Containers[0])
		wantProbeField(t, m.Validate(), "containers[0]."+name)
	}

	// A port that is udp or not declared is refused, naming the container.
	m := probedManifest()
	m.Containers[1].LivenessProbe.HTTPGet.Port = "dns"
	wantProbeField(t, m.Validate(), "containers[1].livenessProbe.httpGet.port")
	m = probedManifest()
	m.Containers[2].StartupProbe.TCPSocket.Port = "admin"
	wantProbeField(t, m.Validate(), "containers[2].startupProbe.tcpSocket.port")
	m = probedManifest()
	m.Ports = nil
	wantProbeField(t, m.Validate(), "containers[1].livenessProbe.httpGet.port")

	// A bad timing is named on its own container.
	m = probedManifest()
	m.Containers[2].ReadinessProbe.PeriodSeconds = intp(0)
	wantProbeField(t, m.Validate(), "containers[2].readinessProbe.periodSeconds")
}

// TestManifest_ProbeOnARepeatedPortName names a port two entries share, a
// tcp one and a udp one, in both orders: the repeated name is refused, and
// never read as whichever entry comes first.
func TestManifest_ProbeOnARepeatedPortName(t *testing.T) {
	tcp := Port{Name: "http", Port: 8080, Protocol: "tcp"}
	udp := Port{Name: "http", Port: 8081, Protocol: "udp"}
	for name, ports := range map[string][]Port{
		"tcp then udp": {tcp, udp},
		"udp then tcp": {udp, tcp},
	} {
		t.Run(name, func(t *testing.T) {
			m := probedManifest()
			m.Ports = append(ports, Port{Name: "dns", Port: 53, Protocol: "udp"})
			wantManifestField(t, m.Validate(), "ports.name")
		})
	}
}

func TestManifest_RestartPolicy(t *testing.T) {
	m := validManifest()
	if err := m.Validate(); err != nil {
		t.Fatalf("a manifest without a restart policy refused: %v", err)
	}
	if got := m.restartPolicyOrDefault(); got != RestartAlways {
		t.Fatalf("default restart policy = %q, want Always", got)
	}
	for _, p := range []RestartPolicy{RestartAlways, RestartOnFailure, RestartNever} {
		m := validManifest()
		m.RestartPolicy = p
		if err := m.Validate(); err != nil {
			t.Errorf("restart policy %q refused: %v", p, err)
		}
		if got := m.restartPolicyOrDefault(); got != p {
			t.Errorf("restart policy %q read as %q", p, got)
		}
	}
	for _, p := range []RestartPolicy{"Sometimes", "always", "onfailure", "NEVER"} {
		m := validManifest()
		m.RestartPolicy = p
		wantManifestField(t, m.Validate(), "restartPolicy")
	}
}

func TestSign_CoversProbesAndRestartPolicy(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ring := Keyring{"k1": pub}
	m := probedManifest()
	m.RestartPolicy = RestartOnFailure
	sm, err := Sign(m, "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ring.Verify(sm)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Containers, m.Containers) || got.RestartPolicy != RestartOnFailure {
		t.Fatalf("verified containers = %+v, policy %q; want %+v, OnFailure", got.Containers, got.RestartPolicy, m.Containers)
	}

	// Changing a threshold, a handler's path, a probe's name or the policy
	// in the signed payload breaks the signature.
	tampers := map[string][2]string{
		"threshold":   {`"failureThreshold":4`, `"failureThreshold":5`},
		"path":        {`"path":"/healthz"`, `"path":"/healthy"`},
		"probe name":  {`"readinessProbe"`, `"livenessProbe"`},
		"policy":      {`"restartPolicy":"OnFailure"`, `"restartPolicy":"Never"`},
		"tcp startup": {`"startupProbe":{"tcpSocket"`, `"livenessProbe":{"tcpSocket"`},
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

	// A manifest without probes or a policy signs a payload without their
	// names, as before they existed.
	plain, err := Sign(unitManifest(), "k1", key)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"livenessProbe", "readinessProbe", "startupProbe", "httpGet", "tcpSocket", "periodSeconds", "restartPolicy", "restart_policy"} {
		if strings.Contains(string(plain.Payload), `"`+name+`"`) {
			t.Errorf("a manifest without probes or a policy signed %q: %s", name, plain.Payload)
		}
	}

	// An unknown key inside a probe is refused, even under a good signature.
	payload, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	const probe = `"livenessProbe":{`
	if !strings.Contains(string(payload), probe) {
		t.Fatalf("payload lacks %s: %s", probe, payload)
	}
	payload = []byte(strings.Replace(string(payload), probe, probe+`"grpc":{"port":"http"},`, 1))
	unknown := &SignedManifest{
		Payload:   payload,
		KeyID:     "k1",
		Signature: ed25519.Sign(key, append([]byte(ManifestDomain), payload...)),
	}
	if _, err := ring.Verify(unknown); !errors.Is(err, ErrInvalidManifest) || errors.Is(err, ErrSignature) {
		t.Fatalf("an unknown key inside a probe: Verify = %v, want an invalid manifest", err)
	}
}

// withTopLevel marshals v and adds raw, a `"key":value` pair, to its
// top-level object, so a test signs a payload the encoder would not write.
func withTopLevel(t *testing.T, v any, raw string) []byte {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return append(append(append([]byte{}, body[:len(body)-1]...), ","+raw...), '}')
}

// TestVerify_RestartPolicyNames signs raw payloads: a service's policy is
// restartPolicy, as engineering.md section 4 names it, and a job's own is
// restart_policy; each form refuses the other's name.
func TestVerify_RestartPolicyNames(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ring := Keyring{"k1": pub}
	verifyManifest := func(payload []byte) (*Manifest, error) {
		sig := ed25519.Sign(key, append([]byte(ManifestDomain), payload...))
		return ring.Verify(&SignedManifest{Payload: payload, KeyID: "k1", Signature: sig})
	}
	verifyJob := func(payload []byte) (*JobManifest, error) {
		sig := ed25519.Sign(key, append([]byte(jobDomain), payload...))
		return ring.VerifyJob(&SignedJob{Payload: payload, KeyID: "k1", Signature: sig})
	}

	m, err := verifyManifest(withTopLevel(t, validManifest(), `"restartPolicy":"OnFailure"`))
	if err != nil {
		t.Fatalf("a service with restartPolicy: Verify = %v", err)
	}
	if m.RestartPolicy != RestartOnFailure {
		t.Fatalf("a service with restartPolicy OnFailure read as %q", m.RestartPolicy)
	}
	if _, err := verifyManifest(withTopLevel(t, validManifest(), `"restart_policy":"OnFailure"`)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("a service with restart_policy: Verify = %v, want ErrInvalidManifest", err)
	}

	j, err := verifyJob(withTopLevel(t, validJob(), `"restart_policy":"Never"`))
	if err != nil {
		t.Fatalf("a job with restart_policy: VerifyJob = %v", err)
	}
	if j.RestartPolicy != RestartNever || j.Manifest.RestartPolicy != "" {
		t.Fatalf("a job with restart_policy Never read as %q, embedded %q", j.RestartPolicy, j.Manifest.RestartPolicy)
	}
	_, err = verifyJob(withTopLevel(t, validJob(), `"restartPolicy":"Never"`))
	var me *ManifestError
	if !errors.As(err, &me) || me.Field != "restartPolicy" || !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("a job with restartPolicy: VerifyJob = %v, want a ManifestError on restartPolicy", err)
	}
}

// setRaw returns doc with the value at path, a key per object and an index
// per array, replaced by raw; a missing last key is added.
func setRaw(t *testing.T, doc json.RawMessage, path []string, raw string) json.RawMessage {
	t.Helper()
	if len(path) == 0 {
		return json.RawMessage(raw)
	}
	var out []byte
	var err error
	if i, aerr := strconv.Atoi(path[0]); aerr == nil {
		var arr []json.RawMessage
		if err := json.Unmarshal(doc, &arr); err != nil || i >= len(arr) {
			t.Fatalf("path %v: no element %d in %s", path, i, doc)
		}
		arr[i] = setRaw(t, arr[i], path[1:], raw)
		out, err = json.Marshal(arr)
	} else {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(doc, &obj); err != nil {
			t.Fatalf("path %v: %s is not an object: %v", path, doc, err)
		}
		obj[path[0]] = setRaw(t, obj[path[0]], path[1:], raw)
		out, err = json.Marshal(obj)
	}
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// execProbed is unitManifest with an exec probe of each kind, each with a
// timing, which a service, a release and a job (that declares no ports)
// all accept.
func execProbed() *Manifest {
	m := unitManifest()
	m.Ports = nil
	m.Containers[1].LivenessProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/live"}}, FailureThreshold: intp(4)}
	m.Containers[2].ReadinessProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/ready", "--now"}}, PeriodSeconds: intp(5)}
	m.Containers[2].StartupProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/start"}}, InitialDelaySeconds: intp(2)}
	return m
}

// TestVerify_RefusesANullProbeOrPolicy signs, in each of the three signed
// forms, payloads that write a probe, a field inside one or the restart
// policy as null, which a struct decode reads as absent, and expects the
// refusal to name the field; the same payload without the null verifies.
func TestVerify_RefusesANullProbeOrPolicy(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	ring := Keyring{"k1": pub}
	marshal := func(v any) json.RawMessage {
		body, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	rel := validRelease()
	rel.Manifest = *execProbed()
	job := &JobManifest{Manifest: *execProbed(), Completions: intp(1)}
	job.Name = "nightly"
	forms := []struct {
		name   string
		base   json.RawMessage
		prefix []string
		verify func([]byte) error
	}{
		{"manifest", marshal(execProbed()), nil, func(p []byte) error {
			_, err := ring.Verify(&SignedManifest{Payload: p, KeyID: "k1", Signature: ed25519.Sign(key, append([]byte(ManifestDomain), p...))})
			return err
		}},
		{"release", marshal(rel), []string{"manifest"}, func(p []byte) error {
			_, err := ring.VerifyRelease(&SignedRelease{Payload: p, KeyID: "k1", Signature: ed25519.Sign(key, append([]byte(releaseDomain), p...))})
			return err
		}},
		{"job", marshal(job), nil, func(p []byte) error {
			_, err := ring.VerifyJob(&SignedJob{Payload: p, KeyID: "k1", Signature: ed25519.Sign(key, append([]byte(jobDomain), p...))})
			return err
		}},
	}
	cases := []struct {
		name  string
		path  []string
		raw   string
		field string
		probe bool // a ProbeError; else a ManifestError
	}{
		{"null liveness probe", []string{"containers", "1", "livenessProbe"}, `null`, "containers[1].livenessProbe", true},
		{"null readiness probe", []string{"containers", "2", "readinessProbe"}, `null`, "containers[2].readinessProbe", true},
		{"null startup probe", []string{"containers", "2", "startupProbe"}, `null`, "containers[2].startupProbe", true},
		{"null probe where none is set", []string{"containers", "1", "readinessProbe"}, `null`, "containers[1].readinessProbe", true},
		{"null timing", []string{"containers", "2", "readinessProbe", "periodSeconds"}, `null`, "containers[2].readinessProbe.periodSeconds", true},
		{"null unset timing", []string{"containers", "1", "livenessProbe", "timeoutSeconds"}, `null`, "containers[1].livenessProbe.timeoutSeconds", true},
		{"null handler beside a set one", []string{"containers", "1", "livenessProbe", "httpGet"}, `null`, "containers[1].livenessProbe.httpGet", true},
		{"null exec", []string{"containers", "2", "startupProbe", "exec"}, `null`, "containers[2].startupProbe.exec", true},
		{"null in exec.command", []string{"containers", "2", "readinessProbe", "exec", "command"}, `[null,"--now"]`, "containers[2].readinessProbe.exec.command[0]", true},
		{"null argument in exec.command", []string{"containers", "2", "readinessProbe", "exec", "command"}, `["/bin/ready",null]`, "containers[2].readinessProbe.exec.command[1]", true},
		{"null restart policy", []string{"restartPolicy"}, `null`, "restartPolicy", false},
		{"null isolation class", []string{"isolationClass"}, `null`, "isolationClass", false},
	}
	for _, f := range forms {
		if err := f.verify(f.base); err != nil {
			t.Fatalf("%s without a null: %v", f.name, err)
		}
		for _, tc := range cases {
			t.Run(f.name+"/"+tc.name, func(t *testing.T) {
				payload := setRaw(t, f.base, append(append([]string{}, f.prefix...), tc.path...), tc.raw)
				err := f.verify(payload)
				if tc.probe {
					wantProbeField(t, err, tc.field)
				} else {
					wantManifestField(t, err, tc.field)
				}
			})
		}
	}

	// Two nulls in one probe name the first key in sorted order, so the
	// error does not depend on the order the payload wrote them in.
	for _, raw := range []string{`{"exec":{"command":["/bin/x"]},"timeoutSeconds":null,"periodSeconds":null}`, `{"periodSeconds":null,"exec":{"command":["/bin/x"]},"timeoutSeconds":null}`} {
		payload := setRaw(t, forms[0].base, []string{"containers", "1", "livenessProbe"}, raw)
		wantProbeField(t, forms[0].verify(payload), "containers[1].livenessProbe.periodSeconds")
	}
}

// admittingLauncher is the package's fake launcher with the
// ManifestAdmitter capability: it refuses a manifest that sets a readiness
// probe, as a node that runs no probe does. It reports exits too, so a
// plane that runs jobs takes it.
type admittingLauncher struct {
	*launcher
	asked []string
}

func (a *admittingLauncher) AdmitManifest(m *Manifest) error {
	a.asked = append(a.asked, m.Name)
	for i, c := range m.Containers {
		if c.ReadinessProbe != nil {
			return &ProbeError{Field: "containers[" + strconv.Itoa(i) + "].readinessProbe", Reason: "is not run by this node"}
		}
	}
	return nil
}

func (a *admittingLauncher) Wait(context.Context, *Service) (ExitStatus, error) {
	return ExitStatus{}, nil
}

// noPlacer is a Placer the tests here never reach.
type noPlacer struct{ Placer }

// noScheduler is a JobScheduler a test never reaches: a call panics.
type noScheduler struct{ JobScheduler }

// admitFixture is a fixture whose launcher is an admittingLauncher; jobs
// makes its plane one that runs jobs.
func admitFixture(t *testing.T, jobs bool) (*fixture, *admittingLauncher) {
	t.Helper()
	adm := &admittingLauncher{launcher: &launcher{}}
	f := newFixture(t, func(c *Config) {
		c.Launcher = adm
		if jobs {
			c.Placer, c.Node, c.Scheduler = noPlacer{}, "n1", noScheduler{}
		}
	})
	f.launcher = adm.launcher
	return f, adm
}

// readinessProbed is validManifest named name with a readiness probe on its
// main container, which an admittingLauncher refuses.
func readinessProbed(name string) *Manifest {
	m := validManifest()
	m.Name = name
	m.Containers[0].ReadinessProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/ready"}}}
	return m
}

// wantAdmitRefusal asserts err is the plane's refusal of a manifest its
// launcher does not admit, carrying the launcher's ProbeError.
func wantAdmitRefusal(t *testing.T, err error) {
	t.Helper()
	wantErr(t, err, ErrInvalidManifest)
	var pe *ProbeError
	if !errors.As(err, &pe) || pe.Field != "containers[0].readinessProbe" {
		t.Fatalf("error = %v, want the launcher's ProbeError on containers[0].readinessProbe", err)
	}
}

// TestDeploy_LauncherRefusalStoresNothing: a manifest the launcher would
// refuse at launch is refused as invalid before the record is stored or a
// grant issued, and the corrected deploy of the same name succeeds.
func TestDeploy_LauncherRefusalStoresNothing(t *testing.T) {
	f, adm := admitFixture(t, false)
	_, err := f.plane.Deploy(callertest.APIContext(), "acme", f.sign(t, readinessProbed("web")))
	wantAdmitRefusal(t, err)
	if _, err := f.plane.Get(callertest.APIContext(), "acme", "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after a refused deploy = %v, want ErrNotFound", err)
	}
	if got := f.ledger.String(); got != "" {
		t.Fatalf("a refused deploy granted: %s", got)
	}
	if len(f.launcher.calls) != 0 {
		t.Fatalf("a refused deploy reached the launcher: %v", f.launcher.calls)
	}
	if len(adm.asked) != 1 {
		t.Fatalf("the launcher was asked %v, want once", adm.asked)
	}
	svc := f.deploy(t, "web")
	if svc.State != StateRunning {
		t.Fatalf("the corrected deploy is %s, want %s", svc.State, StateRunning)
	}
}

// TestReplace_LauncherRefusalKeepsTheService: a refused replace leaves the
// running service's manifest and grants as they were.
func TestReplace_LauncherRefusalKeepsTheService(t *testing.T) {
	f, _ := admitFixture(t, false)
	before := f.deploy(t, "web")
	f.ledger.reset()
	calls := len(f.launcher.calls)
	_, err := f.plane.replace(callertest.APIContext(), "acme", f.sign(t, readinessProbed("web")))
	wantAdmitRefusal(t, err)
	after, err := f.plane.Get(callertest.APIContext(), "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(after.Manifest, before.Manifest) || !reflect.DeepEqual(after.Grants, before.Grants) || after.State != StateRunning {
		t.Fatalf("after a refused replace: manifest %+v grants %v state %s; want %+v %v running",
			after.Manifest, after.Grants, after.State, before.Manifest, before.Grants)
	}
	if got := f.ledger.String(); got != "" {
		t.Fatalf("a refused replace granted or revoked: %s", got)
	}
	if len(f.launcher.calls) != calls {
		t.Fatalf("a refused replace reached the launcher: %v", f.launcher.calls[calls:])
	}
}

// TestSlots_LauncherRefusalWritesNoSlot: AdmitRelease and FillSlot refuse a
// release the launcher would refuse, and no slot is written.
func TestSlots_LauncherRefusalWritesNoSlot(t *testing.T) {
	f, _ := admitFixture(t, false)
	f.deploy(t, "web")
	rel := &Release{Kind: ReleaseService, Version: "2.0.0", Manifest: *readinessProbed("web")}
	wantAdmitRefusal(t, f.plane.AdmitRelease("acme", rel))
	calls := len(f.launcher.calls)
	wantAdmitRefusal(t, f.plane.FillSlot(callertest.APIContext(), 1, "a", rel))
	svc, err := f.plane.Get(callertest.APIContext(), "acme", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(svc.Slots) != 0 || svc.Slot != "" {
		t.Fatalf("a refused fill wrote slots %v, active %q", svc.Slots, svc.Slot)
	}
	if len(f.launcher.calls) != calls {
		t.Fatalf("a refused fill reached the launcher: %v", f.launcher.calls[calls:])
	}
	ok := &Release{Kind: ReleaseService, Version: "2.0.0", Manifest: *validManifest()}
	if err := f.plane.AdmitRelease("acme", ok); err != nil {
		t.Fatalf("AdmitRelease of a release the launcher admits: %v", err)
	}
}

// TestDeployJob_LauncherRefusalStoresNothing: a job whose manifest the
// launcher would refuse is refused as invalid with no job stored and no
// grant issued.
func TestDeployJob_LauncherRefusalStoresNothing(t *testing.T) {
	f, adm := admitFixture(t, true)
	j := validJob()
	j.Containers[0].ReadinessProbe = &Probe{Exec: &ExecProbe{Command: []string{"/bin/ready"}}}
	sj, err := SignJob(j, "k1", f.key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.plane.DeployJob(callertest.APIContext(), "acme", sj)
	wantAdmitRefusal(t, err)
	if _, err := f.plane.GetJob(callertest.APIContext(), "acme", j.Name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetJob after a refused deploy = %v, want ErrNotFound", err)
	}
	if got := f.ledger.String(); got != "" {
		t.Fatalf("a refused job deploy granted: %s", got)
	}
	if len(adm.asked) != 1 || len(f.launcher.calls) != 0 {
		t.Fatalf("asked %v, launcher calls %v; want one admission and no launch", adm.asked, f.launcher.calls)
	}
}
