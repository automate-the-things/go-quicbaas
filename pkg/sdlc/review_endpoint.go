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
	"encoding/json"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// Handing a local model server to an opencode reviewer
// =============================================================================

// SeatEndpointMismatchError refuses a review spawn whose seat's endpoint and
// the installed inference configuration disagree: the seat carries an
// endpoint its Agent no longer reviews on a local provider through, or its
// Agent reviews on a local provider and the seat carries none. Either way the
// reviewer would answer on a model server nobody pinned. Rebinding the seat
// against the current configuration clears it.
type SeatEndpointMismatchError struct {
	// Seat is the seat's profile name; empty for the default seat.
	Seat string
	// Agent and Model are the seat's Agent and the model it runs.
	Agent string
	Model string
	// HasEndpoint reports whether the seat carries an endpoint.
	HasEndpoint bool
}

func (e *SeatEndpointMismatchError) Error() string {
	seat := "the default review seat"
	if e.Seat != "" {
		seat = "review seat " + strconv.Quote(e.Seat)
	}
	if e.HasEndpoint {
		return "sdlc: " + seat + " pins an endpoint, but agent " + strconv.Quote(e.Agent) + " on " + strconv.Quote(e.Model) +
			" no longer reviews on a local provider's reviewer backend (sdlc.inference.providers); rebind the seat"
	}
	return "sdlc: " + seat + " carries no endpoint, but agent " + strconv.Quote(e.Agent) + " on " + strconv.Quote(e.Model) +
		" reviews on a local provider (sdlc.inference.providers) and must be handed one; rebind the seat"
}

// Unwrap returns ErrReview: the seat cannot review as it is bound.
func (e *SeatEndpointMismatchError) Unwrap() error { return ErrReview }

// opencodeConfigEnv is the environment variable opencode reads an inline
// configuration from, merged over its own.
const opencodeConfigEnv = "OPENCODE_CONFIG_CONTENT"

// opencodeBuiltinAgents are the agents opencode ships — primary, subagent and
// the hidden ones it runs for titles, summaries and compaction. Each is pinned
// to the reviewer's model so none answers on a host default.
var opencodeBuiltinAgents = []string{"build", "plan", "general", "explore", "title", "summary", "compaction"}

// opencodeModelRef is the model reference an opencode reviewer is spawned
// with: the model on the local provider its endpoint serves.
func opencodeModelRef(provider InferenceProvider, model string) string {
	return orchestration.ModelProvider(normalizeProviderID(provider.ID)).Ref(model)
}

// opencodeProviderConfig renders the inline opencode configuration that
// points the local provider (sdlc.inference.providers) at the reviewer's
// endpoint and declares the model on it.
//
// THE PROVIDER IS SPOKEN TO IN THE OPENAI CHAT DIALECT UNDER /v1, which is
// what opencode's openai-compatible provider package drives.
//
// THE MODEL IS SELECTED HERE, NOT ONLY NAMED IN THE SPAWN. opencode's ACP
// server ignores the model a session/new request carries and opens the
// session on its configured default, so a reviewer spawned with
// "<provider>/<model>" on a host whose own configuration defaults to
// another model would review on that other model under this one's name. The
// inline configuration is merged over the host's, so pinning "model" — and
// "small_model", which opencode sends the conversation to for its titles —
// makes the declared model the one that answers.
//
// AND NO OTHER MODEL CAN ANSWER AT ALL. An inherited agent — the built-in
// "general" subagent, or any custom one — may carry its own model, say
// one on a hosted provider, and do delegated review work while the verdict is
// attributed to the review model. Pinning the agents we know of cannot reach
// the ones we do not, so four fences hold together:
//
//   - enabled_providers is ONLY the endpoint's provider, and
//     disabled_providers is cleared so a host cannot switch that one off in
//     favour of another: an inherited agent naming any other provider has no
//     model to run on.
//   - every built-in agent — primary, subagent and hidden — is pinned to the
//     declared model, so none falls back to a host default.
//   - the task tool is denied, so the session cannot delegate to a subagent.
//   - opencode_api is denied, so a Code Mode script cannot drive opencode's
//     own API (open a session, change an agent) from inside the review.
func opencodeProviderConfig(local InferenceProvider, endpoint, model string) (string, error) {
	provider := normalizeProviderID(local.ID)
	ref := opencodeModelRef(local, model)
	name := strings.TrimPrefix(ref, provider+"/")
	display := strings.TrimSpace(local.DisplayName)
	if display == "" {
		display = provider
	}
	agents := make(map[string]any, len(opencodeBuiltinAgents))
	for _, agent := range opencodeBuiltinAgents {
		agents[agent] = map[string]any{"model": ref}
	}
	config := map[string]any{
		"$schema":            "https://opencode.ai/config.json",
		"model":              ref,
		"small_model":        ref,
		"enabled_providers":  []string{provider},
		"disabled_providers": []string{},
		"agent":              agents,
		"permission":         map[string]any{"task": "deny", "opencode_api": "deny"},
		"tools":              map[string]any{"task": false},
		"provider": map[string]any{
			provider: map[string]any{
				"npm":  "@ai-sdk/openai-compatible",
				"name": display + " (review endpoint)",
				"options": map[string]any{
					"baseURL": strings.TrimRight(strings.TrimSpace(endpoint), "/") + "/v1",
				},
				"models": map[string]any{
					name: map[string]any{"name": name},
				},
			},
		},
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return "", &InvalidInputError{Field: "reviewer.endpoint", Message: "the opencode provider config does not render: " + err.Error()}
	}
	return string(raw), nil
}
