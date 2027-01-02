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
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge/firstresponder"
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

// guardedTaskInbox is the attention inbox over the real task service, with its
// task store and its tenant guard set as the server sets them. It holds one
// parked task per tenant, whose subject is subjects[tenant].
func guardedTaskInbox(t *testing.T, subjects map[string]string) *sdlc.AttentionService {
	t.Helper()
	log := logger.NewAdapter(newDrainTestLogger(t))
	tasks, err := orchestration.NewAgentService(orchestration.NewInMemoryAgentStore(), nil, log)
	if err != nil {
		t.Fatalf("NewAgentService: %v", err)
	}
	wirer, ok := tasks.(interface {
		SetTaskStore(store orchestration.TaskStore)
		SetTenantGuard(guard *orchestration.TenantGuard)
	})
	if !ok {
		t.Fatal("the task service no longer accepts a task store and a tenant guard")
	}
	wirer.SetTaskStore(orchestration.NewTaskStore(orchestration.NewMemoryTaskKV(), orchestration.NewProcessClaimArbiter()))
	wirer.SetTenantGuard(orchestration.NewTenantGuard(log))
	for tenantID, subject := range subjects {
		ctx := orchestration.ContextWithTenant(context.Background(), tenantID)
		if _, err := tasks.CreateTask(ctx, &orchestration.CreateTaskRequest{TenantID: tenantID, Subject: subject,
			Park: &orchestration.BlockReason{Kind: orchestration.TaskBlockKindNeedsInfo, Message: "an operator must decide"},
		}); err != nil {
			t.Fatalf("CreateTask in %s: %v", tenantID, err)
		}
	}
	inbox, err := sdlc.NewAttentionService(sdlc.AttentionServiceConfig{
		Tasks: tasks, Deliveries: stubSDLCPorts{}, Bindings: stubSDLCPorts{},
		Forges: stubSDLCPorts{}, Projects: stubSDLCPorts{},
	})
	if err != nil {
		t.Fatalf("NewAttentionService: %v", err)
	}
	return inbox
}

// TestSDLCFirstResponders_SweepEachTenantThroughTheTenantGuard proves each
// sweep runs in its own tenant: the task service refuses a call whose context
// names no tenant, and each tenant's webhook gets that tenant's parked task
// and not the other's.
func TestSDLCFirstResponders_SweepEachTenantThroughTheTenantGuard(t *testing.T) {
	subjects := map[string]string{"tenant-a": "the deploy needs a ruling", "tenant-b": "the schema needs an owner"}
	hookA, postsA := slackWebhook(t)
	hookB, postsB := slackWebhook(t)
	cfg := config.SDLCFirstResponder{Enabled: true, Interval: time.Hour, Tenants: []config.SDLCFirstResponderTenant{
		{TenantID: "tenant-a", SlackWebhookSecret: "notify/slack"},
		{TenantID: "tenant-b", SlackWebhookSecret: "notify/slack"},
	}}
	type sweep struct {
		tenantID string
		result   sdlc.FirstResponderSweep
		err      error
	}
	swept := make(chan sweep, 2)
	responders, err := newSDLCFirstResponders(cfg, sdlcFirstResponderDeps{
		Attention: guardedTaskInbox(t, subjects),
		Secrets: responderSecrets{
			"tenant-a/notify/slack": hookA.URL + "/hook",
			"tenant-b/notify/slack": hookB.URL + "/hook",
		},
		SlackClient: hookA.Client(),
		OnSweep: func(tenantID string, result sdlc.FirstResponderSweep, err error) {
			swept <- sweep{tenantID: tenantID, result: result, err: err}
		},
	})
	if err != nil {
		t.Fatalf("newSDLCFirstResponders: %v", err)
	}

	s := testReconcileServer(t)
	s.runSDLCFirstResponders(responders)
	t.Cleanup(s.stopSDLCFirstResponders)
	for range responders {
		select {
		case got := <-swept:
			if got.err != nil || got.result.Notified != 1 {
				t.Errorf("sweep of %s = %+v, err %v; want its one task notified", got.tenantID, got.result, got.err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a tenant was never swept")
		}
	}
	s.stopSDLCFirstResponders()

	for tenantID, posts := range map[string]chan string{"tenant-a": postsA, "tenant-b": postsB} {
		if len(posts) != 1 {
			t.Errorf("%s's Slack got %d post(s), want one", tenantID, len(posts))
			continue
		}
		if body := <-posts; !strings.Contains(body, subjects[tenantID]) {
			t.Errorf("%s's Slack got %q, want its own task %q", tenantID, body, subjects[tenantID])
		}
	}
}

// signalACI is the Signal account ID the tests give name, the same one on each
// call. It hashes with SHA-256: FIPS 140-only mode refuses uuid.NewSHA1.
func signalACI(name string) string {
	return uuid.NewHash(sha256.New(), uuid.NameSpaceOID, []byte(name), 8).String()
}

// recordingSignal is a Signal sender that records each message it is asked
// to send.
type recordingSignal struct {
	mu   sync.Mutex
	sent []signalbridge.OutboundMessage
}

func (r *recordingSignal) Send(_ context.Context, msg signalbridge.OutboundMessage) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, msg)
	return nil
}

func (r *recordingSignal) messages() []signalbridge.OutboundMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]signalbridge.OutboundMessage(nil), r.sent...)
}

// withSDLCSignalNotifier composes open as the Signal notifier for the test.
// The composition is process-wide, so the test does not run in parallel.
func withSDLCSignalNotifier(t *testing.T, open SDLCSignalNotifierOpener) {
	t.Helper()
	previous := SetSDLCSignalNotifierOpener(open)
	t.Cleanup(func() { SetSDLCSignalNotifierOpener(previous) })
}

// openSignalOver opens s's notifier through the seam, over the real channel
// and the real recipient authorizer with sender in place of go-signal. The
// second result is a recipient authorizer over what the server handed the
// opener, to ask directly.
func openSignalOver(t *testing.T, s *Server, sender signalbridge.NotifySender) (SDLCSignalNotifier, notify.RecipientAuthorizer) {
	t.Helper()
	var recipients notify.RecipientAuthorizer
	withSDLCSignalNotifier(t, func(_ context.Context, _ config.SDLCFirstResponderSignal, authorizer qrdbsdk.Authorizer,
		roles SDLCRecipientRoleResolver, _ interfaces.Logger) (SDLCSignalNotifier, error) {
		permission, err := signalbridge.NewPermissionRecipientAuthorizer(signalbridge.PermissionRecipientAuthorizerConfig{
			Authorizer: authorizer, Roles: roles,
		})
		if err != nil {
			return nil, err
		}
		recipients = permission
		return firstresponder.New(sender, authorizer, roles)
	})
	notifier, err := s.openSDLCSignalNotifier(context.Background(), config.SDLCFirstResponderSignal{})
	require.NoError(t, err)
	return notifier, recipients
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
	ops := withRecipient(config.SDLCFirstResponderSignalRecipient{ACI: signalACI("ops"), Subject: "ops"})
	if _, err := newSDLCFirstResponders(ops(), sdlcFirstResponderDeps{Attention: inbox, Secrets: secrets, Signal: notifier}); err != nil {
		t.Fatalf("a good Signal configuration was refused: %v", err)
	}
	noSubject := withRecipient(config.SDLCFirstResponderSignalRecipient{ACI: signalACI("ops"), Subject: " "})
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
