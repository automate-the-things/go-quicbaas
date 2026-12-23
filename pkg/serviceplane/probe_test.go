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
	"errors"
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
