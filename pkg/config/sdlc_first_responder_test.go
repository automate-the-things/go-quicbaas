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

	"github.com/spf13/viper"
)

// sdlcFirstResponderConfig is a valid module with the first responder on
// for one tenant.
func sdlcFirstResponderConfig() *Config {
	cfg := sdlcWorkerImageConfig()
	cfg.SDLC.FirstResponder = SDLCFirstResponder{
		Enabled:  true,
		Interval: time.Minute,
		Tenants:  []SDLCFirstResponderTenant{{TenantID: "t1", SlackWebhookSecret: "slack-webhook"}},
	}
	return cfg
}

func TestValidateSDLCFirstResponder_DefaultIsOffAndValid(t *testing.T) {
	cfg := sdlcWorkerImageConfig()
	if cfg.SDLC.FirstResponder.Enabled {
		t.Fatal("the first responder is on by default; it must wait for an operator to name a channel")
	}
	v := NewValidator()
	v.validateSDLC(&cfg.SDLC)
	if err := v.Errors(); err != nil {
		t.Fatalf("the default was refused: %v", err)
	}
}

func TestValidateSDLCFirstResponder_AcceptsAConfiguredTenant(t *testing.T) {
	for _, interval := range []time.Duration{0, SDLCFirstResponderMinInterval, time.Hour} {
		cfg := sdlcFirstResponderConfig()
		cfg.SDLC.FirstResponder.Interval = interval
		v := NewValidator()
		v.validateSDLC(&cfg.SDLC)
		if err := v.Errors(); err != nil {
			t.Fatalf("interval %s: refused: %v", interval, err)
		}
	}
}

func TestValidateSDLCFirstResponder_Refuses(t *testing.T) {
	cases := map[string]struct {
		mutate func(*SDLCFirstResponder)
		key    string
	}{
		"negative interval":  {func(f *SDLCFirstResponder) { f.Interval = -time.Second }, "sdlc.first_responder.interval"},
		"interval below min": {func(f *SDLCFirstResponder) { f.Interval = time.Second }, "sdlc.first_responder.interval"},
		"no tenants":         {func(f *SDLCFirstResponder) { f.Tenants = nil }, "sdlc.first_responder.tenants"},
		"empty tenant id": {func(f *SDLCFirstResponder) { f.Tenants[0].TenantID = " " },
			"sdlc.first_responder.tenants[0].tenant_id"},
		"tenant twice": {func(f *SDLCFirstResponder) { f.Tenants = append(f.Tenants, f.Tenants[0]) },
			"sdlc.first_responder.tenants[1].tenant_id"},
		"no slack secret": {func(f *SDLCFirstResponder) { f.Tenants[0].SlackWebhookSecret = "" },
			"sdlc.first_responder.tenants[0].slack_webhook_secret"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := sdlcFirstResponderConfig()
			tc.mutate(&cfg.SDLC.FirstResponder)
			v := NewValidator()
			v.validateSDLC(&cfg.SDLC)
			if err := v.Errors(); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("err = %v, want a %s refusal", err, tc.key)
			}
		})
	}
}

func TestValidateSDLCFirstResponder_DisabledIsNotChecked(t *testing.T) {
	cfg := sdlcFirstResponderConfig()
	cfg.SDLC.FirstResponder.Enabled = false
	cfg.SDLC.FirstResponder.Tenants = nil
	cfg.SDLC.FirstResponder.Interval = time.Second
	v := NewValidator()
	v.validateSDLC(&cfg.SDLC)
	if err := v.Errors(); err != nil {
		t.Fatalf("a disabled first responder was refused: %v", err)
	}
}

func TestBindSDLCFirstResponderEnv_ReadsTheEnvironment(t *testing.T) {
	t.Setenv("QUICBAAS_SDLC_FIRST_RESPONDER_ENABLED", "true")
	t.Setenv("QUICBAAS_SDLC_FIRST_RESPONDER_INTERVAL", "30s")
	v := viper.New()
	v.SetEnvPrefix("QUICBAAS")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	BindSDLCFirstResponderEnv(v)
	if !v.GetBool("sdlc.first_responder.enabled") || v.GetDuration("sdlc.first_responder.interval") != 30*time.Second {
		t.Fatalf("enabled=%v interval=%v, want true and 30s from the environment",
			v.GetBool("sdlc.first_responder.enabled"), v.GetDuration("sdlc.first_responder.interval"))
	}
}
