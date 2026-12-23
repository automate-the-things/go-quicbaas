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
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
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
		Signature: ed25519.Sign(key, append([]byte(manifestDomain), payload...)),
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
		sig := ed25519.Sign(key, append([]byte(manifestDomain), payload...))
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
