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

package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// responderInbox is an attention inbox holding the given items per tenant.
type responderInbox struct {
	items map[string][]*sdlc.AttentionItem
}

func (i *responderInbox) List(_ context.Context, tenantID string, _ sdlc.AttentionFilter, _ *orchestration.Page) (*orchestration.PageResult[*sdlc.AttentionItem], error) {
	items := i.items[tenantID]
	if items == nil {
		items = []*sdlc.AttentionItem{}
	}
	return &orchestration.PageResult[*sdlc.AttentionItem]{Items: items, Total: len(items)}, nil
}

// responderSecrets resolves "tenant/ref" to a value; an absent key is an
// error, as the secrets store answers for a secret never written.
type responderSecrets map[string]string

func (s responderSecrets) ResolveAccountSecret(_ context.Context, tenantID, ref string) (*orchestration.AccountSecretValue, error) {
	value, ok := s[tenantID+"/"+ref]
	if !ok {
		return nil, errors.New("secret not found")
	}
	return &orchestration.AccountSecretValue{Data: []byte(value)}, nil
}

// slackWebhook is a TLS Slack webhook that hands each posted body to posts.
func slackWebhook(t *testing.T) (*httptest.Server, chan string) {
	t.Helper()
	posts := make(chan string, 16)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		posts <- string(body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv, posts
}

func parkedItem(id, subject string) *sdlc.AttentionItem {
	return &sdlc.AttentionItem{ID: id, Kind: sdlc.AttentionParkedTask, ProjectName: "factory", Subject: subject}
}

// TestSDLCFirstResponders_NotifyEachTenantOverItsOwnSlack proves the wiring
// end to end: each configured tenant's new inbox item reaches that tenant's
// Slack webhook, read from that tenant's secret, and no other tenant's.
func TestSDLCFirstResponders_NotifyEachTenantOverItsOwnSlack(t *testing.T) {
	hookA, postsA := slackWebhook(t)
	hookB, postsB := slackWebhook(t)
	inbox := &responderInbox{items: map[string][]*sdlc.AttentionItem{
		"tenant-a": {parkedItem("task-1", "the deploy needs a ruling")},
	}}
	secrets := responderSecrets{
		"tenant-a/notify/slack": hookA.URL + "/hook\n",
		"tenant-b/notify/slack": hookB.URL + "/hook",
	}
	cfg := config.SDLCFirstResponder{Enabled: true, Interval: time.Hour, Tenants: []config.SDLCFirstResponderTenant{
		{TenantID: "tenant-a", SlackWebhookSecret: "notify/slack"},
		{TenantID: "tenant-b", SlackWebhookSecret: "notify/slack"},
	}}
	swept := make(chan string, 4)
	responders, err := newSDLCFirstResponders(cfg, sdlcFirstResponderDeps{Attention: inbox, Secrets: secrets,
		SlackClient: hookA.Client(), OnSweep: func(tenantID string, _ sdlc.FirstResponderSweep, _ error) { swept <- tenantID }})
	if err != nil {
		t.Fatalf("newSDLCFirstResponders: %v", err)
	}
	if len(responders) != 2 {
		t.Fatalf("built %d responders, want one per tenant", len(responders))
	}

	s := testReconcileServer(t)
	s.runSDLCFirstResponders(responders)
	t.Cleanup(s.stopSDLCFirstResponders)

	select {
	case body := <-postsA:
		if !strings.Contains(body, "the deploy needs a ruling") {
			t.Fatalf("tenant-a's Slack got %q, want the item's subject", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tenant-a's item never reached its Slack webhook")
	}
	for seen := map[string]bool{}; len(seen) < 2; {
		select {
		case tenantID := <-swept:
			seen[tenantID] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("swept %v, want both tenants", seen)
		}
	}
	s.stopSDLCFirstResponders()
	if s.sdlcFirstResponders != nil {
		t.Fatal("the loop is still recorded after stop")
	}
	select {
	case body := <-postsB:
		t.Fatalf("tenant-b, with an empty inbox, was sent %q", body)
	default:
	}
}

func TestNewSDLCFirstResponders_Refuses(t *testing.T) {
	inbox := &responderInbox{}
	secrets := responderSecrets{}
	good := func() config.SDLCFirstResponder {
		return config.SDLCFirstResponder{Enabled: true, Tenants: []config.SDLCFirstResponderTenant{
			{TenantID: "t1", SlackWebhookSecret: "notify/slack"},
		}}
	}
	if _, err := newSDLCFirstResponders(good(), sdlcFirstResponderDeps{Attention: inbox, Secrets: secrets}); err != nil {
		t.Fatalf("a good configuration was refused: %v", err)
	}
	withRecipient := func(recipient config.SDLCFirstResponderSignalRecipient) func() config.SDLCFirstResponder {
		return func() config.SDLCFirstResponder {
			c := good()
			c.Tenants[0].SignalRecipients = []config.SDLCFirstResponderSignalRecipient{recipient}
			return c
		}
	}
	notifier, _ := openSignalOver(t, testReconcileServer(t), &recordingSignal{})
	ops := withRecipient(config.SDLCFirstResponderSignalRecipient{ACI: "aci-ops", Subject: "ops"})
	if _, err := newSDLCFirstResponders(ops(), sdlcFirstResponderDeps{Attention: inbox, Secrets: secrets, Signal: notifier}); err != nil {
		t.Fatalf("a good Signal configuration was refused: %v", err)
	}
	noSubject := withRecipient(config.SDLCFirstResponderSignalRecipient{ACI: "aci-ops", Subject: " "})
	if _, err := newSDLCFirstResponders(noSubject(), sdlcFirstResponderDeps{Attention: inbox, Secrets: secrets, Signal: notifier}); err == nil {
		t.Fatal("built with a Signal recipient that has no subject, want a refusal")
	}
	cases := map[string]struct {
		cfg     func() config.SDLCFirstResponder
		inbox   sdlc.AttentionLister
		secrets orchestration.AccountSecretResolver
	}{
		"no inbox":   {good, nil, secrets},
		"no secrets": {good, inbox, nil},
		"empty tenant": {func() config.SDLCFirstResponder {
			c := good()
			c.Tenants[0].TenantID = " "
			return c
		}, inbox, secrets},
		"tenant twice": {func() config.SDLCFirstResponder {
			c := good()
			c.Tenants = append(c.Tenants, c.Tenants[0])
			return c
		}, inbox, secrets},
		"storage-prefixed secret": {func() config.SDLCFirstResponder {
			c := good()
			c.Tenants[0].SlackWebhookSecret = "tenant/t1/notify/slack"
			return c
		}, inbox, secrets},
		"no channel": {func() config.SDLCFirstResponder {
			c := good()
			c.Tenants[0].SlackWebhookSecret = ""
			return c
		}, inbox, secrets},
		"signal recipients without a signal account": {ops, inbox, secrets},
		"interval below the minimum": {func() config.SDLCFirstResponder {
			c := good()
			c.Interval = time.Second
			return c
		}, inbox, secrets},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := newSDLCFirstResponders(tc.cfg(), sdlcFirstResponderDeps{Attention: tc.inbox, Secrets: tc.secrets}); err == nil {
				t.Fatal("built, want a refusal")
			}
		})
	}
}

// TestSecretSlackChannel_FailsWithoutLeakingTheWebhook proves a delivery
// whose secret is missing or holds no https URL fails, and the error names
// the secret, never the URL it holds.
func TestSecretSlackChannel_FailsWithoutLeakingTheWebhook(t *testing.T) {
	const leaked = "http://hooks.example.invalid/T000/B000/XXXX"
	n := notify.Notification{TenantID: "t1", Key: "k", Severity: notify.SeverityWarning, Subject: "s"}
	for name, secrets := range map[string]responderSecrets{
		"missing":   {},
		"not https": {"t1/notify/slack": leaked},
	} {
		t.Run(name, func(t *testing.T) {
			channel := &secretSlackChannel{secrets: secrets, tenantID: "t1", ref: "notify/slack"}
			err := channel.Deliver(context.Background(), n)
			if err == nil {
				t.Fatal("delivered, want an error")
			}
			if strings.Contains(err.Error(), "hooks.example.invalid") || !strings.Contains(err.Error(), "notify/slack") {
				t.Fatalf("err = %q, want the secret's name and not its URL", err)
			}
		})
	}
	channel := &secretSlackChannel{}
	if channel.Name() != "slack" || channel.Secure() {
		t.Fatalf("name=%q secure=%v, want an insecure channel named slack", channel.Name(), channel.Secure())
	}
}

func TestStartSDLCFirstResponders(t *testing.T) {
	s := testReconcileServer(t)
	if err := s.startSDLCFirstResponders(&responderInbox{}); err != nil || s.sdlcFirstResponders != nil {
		t.Fatalf("disabled: err=%v loop=%v, want neither", err, s.sdlcFirstResponders)
	}

	// Enabled on a node with no secrets service: the module is refused,
	// not run without anywhere to send.
	s.config.SDLC.FirstResponder = config.SDLCFirstResponder{Enabled: true, Tenants: []config.SDLCFirstResponderTenant{
		{TenantID: "t1", SlackWebhookSecret: "notify/slack"},
	}}
	err := s.startSDLCFirstResponders(&responderInbox{})
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "first responder" {
		t.Fatalf("err = %v, want an SDLCInitError for the first responder", err)
	}
	s.stopSDLCFirstResponders()
}
