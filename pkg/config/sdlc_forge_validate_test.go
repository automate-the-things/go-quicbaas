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

package config

import (
	"strings"
	"testing"
	"time"
)

// TestSDLCForge_NegativeIsRefusedAndZeroIsNot proves the validator refuses
// each negative bound by its key, and reads zero as "take the default".
//
// IN-PACKAGE, against validateSDLC alone, like the label-reconcile tests: the
// whole-config Validate also checks the storage directories, which is the host
// and not this section.
func TestSDLCForge_NegativeIsRefusedAndZeroIsNot(t *testing.T) {
	cases := map[string]func(*SDLCForge){
		"sdlc.forge.read_timeout":        func(f *SDLCForge) { f.ReadTimeout = -time.Second },
		"sdlc.forge.write_timeout":       func(f *SDLCForge) { f.WriteTimeout = -time.Second },
		"sdlc.forge.heavy_write_timeout": func(f *SDLCForge) { f.HeavyWriteTimeout = -time.Second },
		"sdlc.forge.read_attempts":       func(f *SDLCForge) { f.ReadAttempts = -1 },
		"sdlc.forge.retry_backoff":       func(f *SDLCForge) { f.RetryBackoff = -time.Second },
	}
	for key, mutate := range cases {
		t.Run(key, func(t *testing.T) {
			cfg := enabledSDLCSection()
			mutate(&cfg.Forge)
			v := NewValidator()
			v.validateSDLC(cfg)
			err := v.Errors()
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("validateSDLC = %v, want %s refused", err, key)
			}
		})
	}

	cfg := enabledSDLCSection()
	cfg.Forge = SDLCForge{}
	v := NewValidator()
	v.validateSDLC(cfg)
	if err := v.Errors(); err != nil {
		t.Errorf("an unset forge section was refused: %v", err)
	}
}

func TestSDLCForge_TokenCommandRefusalsNameTheirKey(t *testing.T) {
	const argv = "/usr/local/bin/forge-token-helper"
	const api = "https://api.github.com"
	const ghes = "https://ghes.example.com/api/v3"
	cases := map[string]map[string]SDLCForgeTokenCommand{
		"sdlc.forge.token_commands.gitlab":                   {"gitlab": {Argv: []string{argv}}},
		"sdlc.forge.token_commands.github.argv":              {"github": {}},
		"sdlc.forge.token_commands.gitea.argv":               {"gitea": {Argv: []string{"bin/forge-token-helper"}}},
		"sdlc.forge.token_commands.github.refresh_before":    {"github": {Argv: []string{argv}, RefreshBefore: -time.Second, AllowedBaseURLs: []string{api}}},
		"sdlc.forge.token_commands.github.timeout":           {"github": {Argv: []string{argv}, Timeout: -time.Second, AllowedBaseURLs: []string{api}}},
		"sdlc.forge.token_commands.github.allowed_base_urls": {"github": {Argv: []string{argv}}},
		"sdlc.forge.token_commands.gitea.allowed_base_urls":  {"gitea": {Argv: []string{argv}, AllowedBaseURLs: []string{"https://user:pw@gitea.test"}}},
		"sdlc.forge.token_commands.github.grants":            {"github": {Argv: []string{argv}, AllowedBaseURLs: []string{api}}},
		"sdlc.forge.token_commands.github.grants[0].tenant": {"github": {Argv: []string{argv}, AllowedBaseURLs: []string{api},
			Grants: []SDLCForgeTokenGrant{{BaseURL: api, Repositories: []string{"acme/web"}}}}},
		"sdlc.forge.token_commands.github.grants[0].repositories": {"github": {Argv: []string{argv}, AllowedBaseURLs: []string{api},
			Grants: []SDLCForgeTokenGrant{{Tenant: "acme", BaseURL: api}}}},
		"sdlc.forge.token_commands.gitea.grants[1].repositories": {"gitea": {Argv: []string{argv}, AllowedBaseURLs: []string{api},
			Grants: []SDLCForgeTokenGrant{{Tenant: "acme", BaseURL: api, Repositories: []string{"acme/web"}}, {Tenant: "beta", BaseURL: api, Repositories: []string{"*/*"}}}}},
		// A grant names the API origin it holds on, one of allowed_base_urls.
		"sdlc.forge.token_commands.github.grants[0].base_url": {"github": {Argv: []string{argv}, AllowedBaseURLs: []string{api, ghes},
			Grants: []SDLCForgeTokenGrant{{Tenant: "acme", Repositories: []string{"acme/web"}}}}},
		"sdlc.forge.token_commands.gitea.grants[1].base_url": {"gitea": {Argv: []string{argv}, AllowedBaseURLs: []string{api},
			Grants: []SDLCForgeTokenGrant{{Tenant: "acme", BaseURL: api, Repositories: []string{"acme/web"}}, {Tenant: "acme", BaseURL: ghes, Repositories: []string{"acme/web"}}}}},
		"sdlc.forge.token_commands.github.grants[1].base_url": {"github": {Argv: []string{argv}, AllowedBaseURLs: []string{api},
			Grants: []SDLCForgeTokenGrant{{Tenant: "acme", BaseURL: api, Repositories: []string{"acme/web"}}, {Tenant: "acme", BaseURL: "not a url", Repositories: []string{"acme/web"}}}}},
	}
	for key, commands := range cases {
		t.Run(key, func(t *testing.T) {
			cfg := enabledSDLCSection()
			cfg.Forge.TokenCommands = commands
			v := NewValidator()
			v.validateSDLC(cfg)
			err := v.Errors()
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("validateSDLC = %v, want %s refused", err, key)
			}
		})
	}

	cfg := enabledSDLCSection()
	cfg.Forge.TokenCommands = map[string]SDLCForgeTokenCommand{
		"github": {Argv: []string{argv, "--app", "pilot"}, RefreshBefore: 5 * time.Minute, Timeout: 30 * time.Second, AllowedBaseURLs: []string{api, ghes},
			Grants: []SDLCForgeTokenGrant{
				{Tenant: "acme", BaseURL: api, Repositories: []string{"acme/web", "acme-tools/*"}},
				// Compared normalized: case and a trailing slash do not matter.
				{Tenant: "acme", BaseURL: "https://GHES.example.com/api/v3/", Repositories: []string{"acme/web"}},
			}},
		"gitea": {Argv: []string{argv}, AllowedBaseURLs: []string{"https://gitea.test/api/v1"},
			Grants: []SDLCForgeTokenGrant{{Tenant: "acme", BaseURL: "https://gitea.test/api/v1", Repositories: []string{"acme/web"}}}},
	}
	v := NewValidator()
	v.validateSDLC(cfg)
	if err := v.Errors(); err != nil {
		t.Errorf("valid token commands were refused: %v", err)
	}
}

// enabledSDLCSection is the default SDLC section with the module on and the
// one value enabling it requires.
func enabledSDLCSection() *SDLCConfig {
	cfg := Default().SDLC
	cfg.Enabled = true
	cfg.Webhook.PublicURL = "https://factory.test"
	return &cfg
}
