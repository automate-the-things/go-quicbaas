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

// opsACI is a recipient's Signal account ID.
const opsACI = "3f2b8c5e-9d41-4a77-b6e0-1c5d8a90ef12"

// signalOnly makes the first tenant a Signal-only tenant with one recipient,
// sent from a configured account.
func signalOnly(f *SDLCFirstResponder) {
	f.Tenants[0].SlackWebhookSecret = ""
	f.Tenants[0].SignalRecipients = []SDLCFirstResponderSignalRecipient{{ACI: opsACI, Subject: "ops"}}
	f.Signal = SDLCFirstResponderSignal{GoSignalURL: "https://signal.example", StatePath: "/var/lib/quicbaas/signal"}
}

func TestValidateSDLCFirstResponder_AcceptsSignalAloneAndBesideSlack(t *testing.T) {
	signal := sdlcFirstResponderConfig()
	signalOnly(&signal.SDLC.FirstResponder)
	both := sdlcFirstResponderConfig()
	signalOnly(&both.SDLC.FirstResponder)
	both.SDLC.FirstResponder.Tenants[0].SlackWebhookSecret = "slack-webhook"
	for name, cfg := range map[string]*Config{"signal only": signal, "signal and slack": both} {
		v := NewValidator()
		v.validateSDLC(&cfg.SDLC)
		if err := v.Errors(); err != nil {
			t.Fatalf("%s: refused: %v", name, err)
		}
	}
}

// TestValidateSDLCFirstResponder_ChecksTheACI proves a recipient's ACI must be
// a UUID with hyphens, in either case, and that a refusal names the recipient
// and not the value.
func TestValidateSDLCFirstResponder_ChecksTheACI(t *testing.T) {
	validate := func(aci string) error {
		cfg := sdlcFirstResponderConfig()
		signalOnly(&cfg.SDLC.FirstResponder)
		cfg.SDLC.FirstResponder.Tenants[0].SignalRecipients = []SDLCFirstResponderSignalRecipient{
			{ACI: opsACI, Subject: "ops"},
			{ACI: aci, Subject: "second"},
		}
		v := NewValidator()
		v.validateSDLC(&cfg.SDLC)
		return v.Errors()
	}
	const key = "'sdlc.first_responder.tenants[0].signal_recipients[1].aci': "
	for name, aci := range map[string]string{
		"not a UUID":      "aci-ops",
		"one digit short": opsACI[:len(opsACI)-1],
		"not hexadecimal": "g" + opsACI[1:],
		"PNI":             "PNI:" + opsACI,
		"URN":             "urn:uuid:" + opsACI,
		"braces":          "{" + opsACI + "}",
		"without hyphens": strings.ReplaceAll(opsACI, "-", ""),
		"spaces inside":   strings.ReplaceAll(opsACI, "-", " "),
	} {
		t.Run(name, func(t *testing.T) {
			err := validate(aci)
			if err == nil || !strings.Contains(err.Error(), key+"must be a Signal account ID (a UUID with hyphens)") {
				t.Fatalf("err = %v, want %s refused as no Signal account ID", err, key)
			}
			if strings.Contains(err.Error(), aci) {
				t.Fatalf("err = %v repeats the value", err)
			}
		})
	}
	if err := validate(" "); err == nil || !strings.Contains(err.Error(), key+"is required") {
		t.Fatalf("empty ACI: err = %v, want it required", err)
	}
	if err := validate(strings.ToUpper(opsACI)); err != nil {
		t.Fatalf("an upper-case ACI was refused: %v", err)
	}
}

func TestValidateSDLCFirstResponder_SlackOnlyNeedsNoSignalAccount(t *testing.T) {
	cfg := sdlcFirstResponderConfig()
	v := NewValidator()
	v.validateSDLC(&cfg.SDLC)
	if err := v.Errors(); err != nil {
		t.Fatalf("a Slack-only first responder was refused for its unset Signal account: %v", err)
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
		"no channel": {func(f *SDLCFirstResponder) { f.Tenants[0].SlackWebhookSecret = "" },
			"'sdlc.first_responder.tenants[0]': needs a channel"},
		"signal recipient without aci": {func(f *SDLCFirstResponder) {
			signalOnly(f)
			f.Tenants[0].SignalRecipients[0].ACI = ""
		}, "sdlc.first_responder.tenants[0].signal_recipients[0].aci"},
		"signal recipient without subject": {func(f *SDLCFirstResponder) {
			signalOnly(f)
			f.Tenants[0].SignalRecipients[0].Subject = " "
		}, "sdlc.first_responder.tenants[0].signal_recipients[0].subject"},
		"signal recipients without go-signal": {func(f *SDLCFirstResponder) {
			signalOnly(f)
			f.Signal.GoSignalURL = ""
		}, "sdlc.first_responder.signal.go_signal_url"},
		"plain-http go-signal": {func(f *SDLCFirstResponder) {
			signalOnly(f)
			f.Signal.GoSignalURL = "http://signal.example"
		}, "'sdlc.first_responder.signal.go_signal_url': must be an https URL"},
		"signal recipients without an account": {func(f *SDLCFirstResponder) {
			signalOnly(f)
			f.Signal.StatePath = ""
		}, "sdlc.first_responder.signal.state_path"},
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
