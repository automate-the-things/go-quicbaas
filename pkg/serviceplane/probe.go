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
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
)

// The timings a probe takes when it does not set them.
const (
	// DefaultProbePeriodSeconds is the interval between two runs of a
	// probe.
	DefaultProbePeriodSeconds = 10
	// DefaultProbeTimeoutSeconds bounds one run of a probe.
	DefaultProbeTimeoutSeconds = 1
	// DefaultProbeFailureThreshold is the number of failed runs in a row
	// after which a probe has failed.
	DefaultProbeFailureThreshold = 3
	// DefaultProbeSuccessThreshold is the number of successful runs in a
	// row after which a failed probe succeeds again.
	DefaultProbeSuccessThreshold = 1
	// DefaultProbeInitialDelaySeconds is the wait between a container's
	// start and the first run of its probe.
	DefaultProbeInitialDelaySeconds = 0
)

// Probe is a check of one container (docs/native-descriptor/engineering.md
// §4.1): exactly one handler, and the timings the node runs it with. Each
// timing is a pointer so that an explicit 0 is refused and never read as
// absent; an absent timing takes its default.
type Probe struct {
	// Exec runs a command in the container; exit 0 is success.
	Exec *ExecProbe `json:"exec,omitempty"`
	// HTTPGet asks a path of one of the service's ports; a status from 200
	// to 399 is success.
	HTTPGet *HTTPGetProbe `json:"httpGet,omitempty"`
	// TCPSocket opens a connection to one of the service's ports; an
	// accepted connection is success.
	TCPSocket *TCPSocketProbe `json:"tcpSocket,omitempty"`
	// PeriodSeconds is the interval between two runs; 1 or more, absent is
	// DefaultProbePeriodSeconds.
	PeriodSeconds *int `json:"periodSeconds,omitempty"`
	// TimeoutSeconds bounds one run; 1 or more, absent is
	// DefaultProbeTimeoutSeconds.
	TimeoutSeconds *int `json:"timeoutSeconds,omitempty"`
	// FailureThreshold is the number of failed runs in a row that fail the
	// probe; 1 or more, absent is DefaultProbeFailureThreshold.
	FailureThreshold *int `json:"failureThreshold,omitempty"`
	// SuccessThreshold is the number of successful runs in a row that make
	// a failed probe succeed; 1 or more, absent is
	// DefaultProbeSuccessThreshold.
	SuccessThreshold *int `json:"successThreshold,omitempty"`
	// InitialDelaySeconds is the wait after the container starts before the
	// first run; 0 or more, absent is DefaultProbeInitialDelaySeconds.
	InitialDelaySeconds *int `json:"initialDelaySeconds,omitempty"`
}

// ExecProbe runs a command in the container.
type ExecProbe struct {
	// Command is the program and its arguments, run without a shell; the
	// first element, the program, is not empty.
	Command []string `json:"command"`
}

// HTTPGetProbe asks a path over HTTP.
type HTTPGetProbe struct {
	// Path is the request's path; it begins with /.
	Path string `json:"path"`
	// Port is the name of an entry of Manifest.Ports whose protocol is tcp.
	Port string `json:"port"`
}

// TCPSocketProbe opens a TCP connection.
type TCPSocketProbe struct {
	// Port is the name of an entry of Manifest.Ports whose protocol is tcp.
	Port string `json:"port"`
}

// orDefault is *v, or def when v is nil.
func orDefault(v *int, def int) int {
	if v == nil {
		return def
	}
	return *v
}

// PeriodOrDefault is the probe's period in seconds.
func (p *Probe) PeriodOrDefault() int { return orDefault(p.PeriodSeconds, DefaultProbePeriodSeconds) }

// TimeoutOrDefault is the probe's timeout in seconds.
func (p *Probe) TimeoutOrDefault() int {
	return orDefault(p.TimeoutSeconds, DefaultProbeTimeoutSeconds)
}

// FailureThresholdOrDefault is the probe's failure threshold.
func (p *Probe) FailureThresholdOrDefault() int {
	return orDefault(p.FailureThreshold, DefaultProbeFailureThreshold)
}

// SuccessThresholdOrDefault is the probe's success threshold.
func (p *Probe) SuccessThresholdOrDefault() int {
	return orDefault(p.SuccessThreshold, DefaultProbeSuccessThreshold)
}

// InitialDelayOrDefault is the probe's initial delay in seconds.
func (p *Probe) InitialDelayOrDefault() int {
	return orDefault(p.InitialDelaySeconds, DefaultProbeInitialDelaySeconds)
}

// Validate checks the probe found at field, for example
// containers[1].livenessProbe, against the manifest's ports: exactly one
// handler, a command whose program is not empty, a path that begins with /,
// a port that names a tcp entry of ports, and timings in range. It returns
// a *ProbeError whose Field is a path below field.
func (p *Probe) Validate(field string, ports []Port) error {
	handlers := 0
	for _, set := range []bool{p.Exec != nil, p.HTTPGet != nil, p.TCPSocket != nil} {
		if set {
			handlers++
		}
	}
	if handlers != 1 {
		return &ProbeError{Field: field, Reason: "must set exactly one of exec, httpGet and tcpSocket"}
	}
	switch {
	case p.Exec != nil:
		switch {
		case len(p.Exec.Command) == 0:
			return &ProbeError{Field: field + ".exec.command", Reason: "is empty"}
		case strings.TrimSpace(p.Exec.Command[0]) == "":
			return &ProbeError{Field: field + ".exec.command[0]", Reason: "is empty"}
		}
	case p.HTTPGet != nil:
		if !strings.HasPrefix(p.HTTPGet.Path, "/") {
			return &ProbeError{Field: field + ".httpGet.path", Reason: "must begin with /"}
		}
		if err := validateProbePort(field+".httpGet.port", p.HTTPGet.Port, ports); err != nil {
			return err
		}
	case p.TCPSocket != nil:
		if err := validateProbePort(field+".tcpSocket.port", p.TCPSocket.Port, ports); err != nil {
			return err
		}
	}
	for _, t := range []struct {
		name string
		v    *int
		min  int
	}{
		{"periodSeconds", p.PeriodSeconds, 1},
		{"timeoutSeconds", p.TimeoutSeconds, 1},
		{"failureThreshold", p.FailureThreshold, 1},
		{"successThreshold", p.SuccessThreshold, 1},
		{"initialDelaySeconds", p.InitialDelaySeconds, 0},
	} {
		if t.v != nil && *t.v < t.min {
			return &ProbeError{Field: field + "." + t.name, Reason: "must be " + strconv.Itoa(t.min) + " or more"}
		}
	}
	return nil
}

// validateProbePort refuses a probe port that does not name a tcp entry of
// ports.
func validateProbePort(field, name string, ports []Port) error {
	for _, port := range ports {
		if port.Name != name {
			continue
		}
		if port.Protocol != "tcp" {
			return &ProbeError{Field: field, Reason: "names port " + strconv.Quote(name) + ", whose protocol is " + port.Protocol + ", not tcp"}
		}
		return nil
	}
	return &ProbeError{Field: field, Reason: "names no entry of ports: " + strconv.Quote(name)}
}

// healthNulls reads a manifest's probes, restart policy and isolation class
// as the JSON they were written as. A struct decode gives
// "readinessProbe": null, "periodSeconds": null, "restartPolicy": null or
// "isolationClass": null the same zero value as an absent field, so a signed
// manifest that wrote a probe would run without it, and one that wrote its
// isolation class as null would run as node; refuse tells the two apart, as
// perNodeProbe does for perNode. It decodes with encoding/json, so it
// matches the keys the struct decode matched.
type healthNulls struct {
	Containers []struct {
		LivenessProbe  json.RawMessage `json:"livenessProbe"`
		ReadinessProbe json.RawMessage `json:"readinessProbe"`
		StartupProbe   json.RawMessage `json:"startupProbe"`
	} `json:"containers"`
	RestartPolicy  json.RawMessage `json:"restartPolicy"`
	IsolationClass json.RawMessage `json:"isolationClass"`
}

// refuse refuses a probe written as null, a null anywhere inside a probe,
// with the path below it, and a restart policy or an isolation class written
// as null, which would run as node.
func (h *healthNulls) refuse() error {
	for i, c := range h.Containers {
		for _, p := range []struct {
			name string
			raw  json.RawMessage
		}{
			{"livenessProbe", c.LivenessProbe},
			{"readinessProbe", c.ReadinessProbe},
			{"startupProbe", c.StartupProbe},
		} {
			if p.raw == nil {
				continue
			}
			if at := nullPath(p.raw, "containers["+strconv.Itoa(i)+"]."+p.name); at != "" {
				return &ProbeError{Field: at, Reason: "is null: omit it"}
			}
		}
	}
	if isJSONNull(h.RestartPolicy) {
		return &ManifestError{Field: "restartPolicy", Reason: "is null: omit it"}
	}
	if isJSONNull(h.IsolationClass) {
		return &ManifestError{Field: "isolationClass", Reason: "is null: omit it"}
	}
	return nil
}

// refuseNullHealth refuses a manifest payload, or a job payload, which
// embeds the manifest's fields, that writes a probe, a field inside one, the
// restart policy or the isolation class as null; a null isolation class would
// run as node. payload has already decoded.
func refuseNullHealth(payload []byte) error {
	var h healthNulls
	if err := json.Unmarshal(payload, &h); err != nil {
		return &ManifestError{Field: "manifest", Reason: "does not decode: " + err.Error()}
	}
	return h.refuse()
}

// isJSONNull reports whether raw is the JSON literal null.
func isJSONNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

// nullPath returns the path of the first null in raw, at itself, then
// within its objects key by key in sorted order and its arrays index by
// index, or "" when raw holds no null.
func nullPath(raw json.RawMessage, at string) string {
	raw = bytes.TrimSpace(raw)
	if isJSONNull(raw) {
		return at
	}
	if len(raw) == 0 {
		return ""
	}
	switch raw[0] {
	case '{':
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			return ""
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if p := nullPath(obj[k], at+"."+k); p != "" {
				return p
			}
		}
	case '[':
		var arr []json.RawMessage
		if json.Unmarshal(raw, &arr) != nil {
			return ""
		}
		for i, v := range arr {
			if p := nullPath(v, at+"["+strconv.Itoa(i)+"]"); p != "" {
				return p
			}
		}
	}
	return ""
}
