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

package sdlc

import (
	"maps"
	"net/url"
	"sort"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// Session telemetry protocols: the values OTEL_EXPORTER_OTLP_PROTOCOL takes.
const (
	TelemetryProtocolGRPC         = "grpc"
	TelemetryProtocolHTTPProtobuf = "http/protobuf"
	TelemetryProtocolHTTPJSON     = "http/json"
)

// SessionTelemetryPolicy says where a project's agent sessions export their
// OpenTelemetry metrics and events: the worker's, the reviewer's and
// triage's.
//
// THE SESSION EXPORTS ITSELF. The agent runtime already speaks OTLP (Claude
// Code behind CLAUDE_CODE_ENABLE_TELEMETRY, every OpenTelemetry SDK behind the
// standard OTEL_* variables), so what the module adds is the switch, the
// collector and the resource attributes that say which tenant, project and
// seat a session belongs to. Nothing is relayed through the daemon.
//
// CONTENT STAYS OUT. The switches that would put prompt text, tool input,
// tool output or whole API bodies in the events (OTEL_LOG_USER_PROMPTS,
// OTEL_LOG_TOOL_DETAILS, OTEL_LOG_TOOL_CONTENT, OTEL_LOG_RAW_API_BODIES) are
// stated as 0, never left unsaid: a session keeps the value it inherits for a
// variable nobody states. The export carries counts, costs, durations and
// decisions, not the code under work.
//
// THE ENDPOINT CARRIES NO SECRET. The spawn environment is written to the
// session record, so a collector that needs credentials is reached through
// the network (an mTLS sidecar, a private address), never through a token in
// the URL; Validate refuses user information, a query and a fragment.
type SessionTelemetryPolicy struct {
	// Endpoint is the OTLP collector's base URL, https. Empty turns
	// session telemetry off.
	Endpoint string `json:"endpoint,omitempty"`

	// Protocol is the OTLP transport: grpc, http/protobuf or http/json.
	// Empty takes http/protobuf.
	Protocol string `json:"protocol,omitempty"`
}

// Enabled reports whether the policy names a collector.
func (p SessionTelemetryPolicy) Enabled() bool {
	return strings.TrimSpace(p.Endpoint) != ""
}

// EffectiveProtocol is the configured protocol or the http/protobuf default.
func (p SessionTelemetryPolicy) EffectiveProtocol() string {
	if proto := strings.TrimSpace(p.Protocol); proto != "" {
		return proto
	}
	return TelemetryProtocolHTTPProtobuf
}

// Validate refuses an endpoint that is not a bare https URL and a protocol
// OTLP does not define, and a protocol named without an endpoint.
func (p SessionTelemetryPolicy) Validate() error {
	endpoint := strings.TrimSpace(p.Endpoint)
	if endpoint == "" {
		if strings.TrimSpace(p.Protocol) != "" {
			return &InvalidInputError{
				Field:   "telemetry.protocol",
				Message: "names a transport for no collector; set telemetry.endpoint or drop the protocol",
			}
		}
		return nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Opaque != "" {
		return &InvalidInputError{
			Field:   "telemetry.endpoint",
			Message: "must be an https URL naming the OTLP collector",
		}
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return &InvalidInputError{
			Field:   "telemetry.endpoint",
			Message: "must carry no credentials, query or fragment: the spawn environment is recorded with the session",
		}
	}
	switch p.EffectiveProtocol() {
	case TelemetryProtocolGRPC, TelemetryProtocolHTTPProtobuf, TelemetryProtocolHTTPJSON:
		return nil
	default:
		return &InvalidInputError{
			Field:   "telemetry.protocol",
			Message: "must be grpc, http/protobuf or http/json",
		}
	}
}

// SessionTelemetryAttributes name the session an export belongs to.
type SessionTelemetryAttributes struct {
	TenantID  string
	ProjectID string
	Role      orchestration.AgentRole
}

// SessionTelemetryEnv is the environment that makes an agent session export
// to the policy's collector and keeps content out of the export, or nil when
// the policy names no collector.
func SessionTelemetryEnv(policy SessionTelemetryPolicy, attrs SessionTelemetryAttributes) map[string]string {
	if !policy.Enabled() {
		return nil
	}
	return map[string]string{
		"CLAUDE_CODE_ENABLE_TELEMETRY": "1",
		"OTEL_METRICS_EXPORTER":        "otlp",
		"OTEL_LOGS_EXPORTER":           "otlp",
		"OTEL_EXPORTER_OTLP_PROTOCOL":  policy.EffectiveProtocol(),
		"OTEL_EXPORTER_OTLP_ENDPOINT":  strings.TrimSpace(policy.Endpoint),
		"OTEL_LOG_USER_PROMPTS":        "0",
		"OTEL_LOG_TOOL_DETAILS":        "0",
		"OTEL_LOG_TOOL_CONTENT":        "0",
		"OTEL_LOG_RAW_API_BODIES":      "0",
		"OTEL_RESOURCE_ATTRIBUTES": resourceAttributes(map[string]string{
			"quicbaas.tenant_id":    attrs.TenantID,
			"quicbaas.project_id":   attrs.ProjectID,
			"quicbaas.session_role": string(attrs.Role),
		}),
	}
}

// applySessionTelemetry adds the policy's environment to a spawn request.
func applySessionTelemetry(req *orchestration.SpawnSessionRequest, policy SessionTelemetryPolicy, tenantID string) {
	env := SessionTelemetryEnv(policy, SessionTelemetryAttributes{
		TenantID:  tenantID,
		ProjectID: req.ProjectID,
		Role:      req.Role,
	})
	if len(env) == 0 {
		return
	}
	if req.Env == nil {
		req.Env = make(map[string]string, len(env))
	}
	maps.Copy(req.Env, env)
}

// resourceAttributes renders OTEL_RESOURCE_ATTRIBUTES: key=value pairs,
// comma separated, sorted, each value percent-encoded as the specification
// requires, and an empty value left out.
func resourceAttributes(attrs map[string]string) string {
	keys := make([]string, 0, len(attrs))
	for k, v := range attrs {
		if strings.TrimSpace(v) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+percentEncode(attrs[k]))
	}
	return strings.Join(pairs, ",")
}

// percentEncode escapes every byte outside the URI unreserved set, so a
// comma, an equals sign or a percent in a value cannot split or forge a pair.
func percentEncode(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0f])
	}
	return b.String()
}
