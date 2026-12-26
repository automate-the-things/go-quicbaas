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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge/firstresponder"
)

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

// openRealSignalNotifier opens the notifier quicbaasd composes.
func openRealSignalNotifier(ctx context.Context, cfg config.SDLCFirstResponderSignal, authorizer qrdbsdk.Authorizer,
	roles SDLCRecipientRoleResolver, log interfaces.Logger) (SDLCSignalNotifier, error) {
	notifier, err := firstresponder.Open(ctx, cfg, authorizer, roles, log)
	if err != nil {
		return nil, err
	}
	return notifier, nil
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

// sdlcReaderRole is a role granting sdlc:read, defined on the fixture node.
const sdlcReaderRole = "sdlc-reader"

// signalRecipientsFixture is the ABAC fixture's tenant "acme" with the
// sdlc-reader role and three users: operator (active, sdlc-reader), viewer
// (active, no role) and held (sdlc-reader, disabled).
func signalRecipientsFixture(t *testing.T) attributeDenyFixture {
	t.Helper()
	ctx := context.Background()
	// NewServer registers the platform's permissions; the fixture node is
	// built without it.
	quicbaaspermission.Register()
	f := newAttributeDenyFixture(t)
	roles := iam.NewIdentityStore(iam.IdentityStoreOptions{
		UserStorage: iam.NewMemoryStorage(),
		RoleStorage: iam.NewQRDBRoleStorage(newPlatformRoleClientResolver(newNodeBackedShardedClient(f.s.qrdbNode))),
	})
	// The node decides on the role it defines; the user store checks a
	// user's roles against its own.
	reader := iam.CreateRoleOptions{ID: sdlcReaderRole, Name: sdlcReaderRole, Permissions: []string{"sdlc:read"}}
	_, err := roles.CreateRole(ctx, "acme", reader)
	require.NoError(t, err)
	_, err = f.store.CreateRole(ctx, "acme", reader)
	require.NoError(t, err)
	for _, u := range []struct {
		name      string
		roles     []string
		lifecycle iam.Lifecycle
	}{
		{"operator", []string{sdlcReaderRole}, iam.LifecycleActive},
		{"viewer", nil, iam.LifecycleActive},
		{"held", []string{sdlcReaderRole}, iam.LifecycleDisabled},
	} {
		_, err := f.store.CreateUser(ctx, "acme", iam.CreateUserOptions{
			Username: u.name, Name: u.name, Email: u.name + "@example.test",
			Roles: u.roles, Lifecycle: u.lifecycle,
		})
		require.NoError(t, err)
	}
	return f
}

// TestSDLCFirstResponders_SignalReachesOnlyPermittedRecipients proves the
// Signal channel end to end on a real node: the tenant's inbox item is sent
// over Signal to the recipient the permission system grants sdlc:read on its
// stored roles, by username or by login email, and to no one else (a user
// without the role, a disabled account, an unknown subject); Slack, beside
// it, is posted too.
func TestSDLCFirstResponders_SignalReachesOnlyPermittedRecipients(t *testing.T) {
	f := signalRecipientsFixture(t)
	signal := &recordingSignal{}
	notifier, recipients := openSignalOver(t, f.s, signal)
	ok, err := recipients.MayReceive(context.Background(), "acme", "operator")
	require.NoError(t, err)
	require.True(t, ok, "the operator holds sdlc:read in acme")

	hook, posts := slackWebhook(t)
	inbox := &responderInbox{items: map[string][]*sdlc.AttentionItem{
		"acme": {parkedItem("task-1", "the deploy needs a ruling")},
	}}
	cfg := config.SDLCFirstResponder{Enabled: true, Interval: time.Hour, Tenants: []config.SDLCFirstResponderTenant{{
		TenantID:           "acme",
		SlackWebhookSecret: "notify/slack",
		SignalRecipients: []config.SDLCFirstResponderSignalRecipient{
			{ACI: "aci-operator", Subject: "operator"},
			{ACI: "aci-operator-email", Subject: "operator@example.test"},
			{ACI: "aci-viewer", Subject: "viewer"},
			{ACI: "aci-held", Subject: "held"},
			{ACI: "aci-ghost", Subject: "ghost"},
		},
	}}}
	swept := make(chan sdlc.FirstResponderSweep, 1)
	responders, err := newSDLCFirstResponders(cfg, sdlcFirstResponderDeps{
		Attention:   inbox,
		Secrets:     responderSecrets{"acme/notify/slack": hook.URL + "/hook"},
		SlackClient: hook.Client(),
		Signal:      notifier,
		OnSweep:     func(_ string, result sdlc.FirstResponderSweep, _ error) { swept <- result },
	})
	require.NoError(t, err)

	s := testReconcileServer(t)
	s.runSDLCFirstResponders(responders)
	t.Cleanup(s.stopSDLCFirstResponders)
	select {
	case result := <-swept:
		if result.Notified != 1 {
			t.Fatalf("sweep %+v, want the one item notified", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first responder never swept")
	}
	s.stopSDLCFirstResponders()

	got := map[string]string{}
	for _, msg := range signal.messages() {
		got[msg.ConversationID] = msg.Body
	}
	if len(got) != 2 || got["aci-operator"] == "" || got["aci-operator-email"] == "" {
		t.Fatalf("Signal sent to %v, want only the operator's two ACIs", keysOf(got))
	}
	if !strings.Contains(got["aci-operator"], "the deploy needs a ruling") {
		t.Fatalf("the operator's Signal message is %q, want the item's subject", got["aci-operator"])
	}
	select {
	case <-posts:
	default:
		t.Fatal("Slack, configured beside Signal, was not posted")
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestSDLCRecipientAuthorizer_UndecidedBeforeTheNodeAuthorizer proves a
// recipient is not allowed while the node's authorizer is not yet built: the
// check answers an error, and NotifyChannel skips the recipient.
func TestSDLCRecipientAuthorizer_UndecidedBeforeTheNodeAuthorizer(t *testing.T) {
	f := signalRecipientsFixture(t)
	unbuilt := testReconcileServer(t)
	unbuilt.quicBaaSService = f.s.quicBaaSService
	require.Nil(t, unbuilt.capturedNodeAuthorizer())
	_, recipients := openSignalOver(t, unbuilt, &recordingSignal{})
	ok, err := recipients.MayReceive(context.Background(), "acme", "operator")
	if ok || err == nil {
		t.Fatalf("MayReceive = %v, %v; want false and an error before the node authorizer is built", ok, err)
	}
}

func TestIdentityStoreRecipientRoles(t *testing.T) {
	f := signalRecipientsFixture(t)
	roles := identityStoreRecipientRoles(f.s.sdlcIdentityStore)
	ctx := context.Background()
	for subject, want := range map[string]int{"operator": 1, "operator@example.test": 1, "viewer": 0, "held": 0, "ghost": 0} {
		got, err := roles.RecipientRoles(ctx, "acme", subject)
		if err != nil || len(got) != want {
			t.Fatalf("%s: roles %v, err %v; want %d role(s)", subject, got, err, want)
		}
	}
	unavailable := identityStoreRecipientRoles((&Server{}).sdlcIdentityStore)
	if _, err := unavailable.RecipientRoles(ctx, "acme", "operator"); err == nil {
		t.Fatal("a node with no identity store answered, want an error")
	}
}

// TestStartSDLCFirstResponders_SignalWithoutAnAccountIsRefused proves an
// enabled first responder whose Signal account is not registered refuses the
// module rather than run without its preferred channel.
func TestStartSDLCFirstResponders_SignalWithoutAnAccountIsRefused(t *testing.T) {
	withSDLCSignalNotifier(t, openRealSignalNotifier)
	s := testReconcileServer(t)
	s.config.SDLC.FirstResponder = config.SDLCFirstResponder{
		Enabled: true,
		Tenants: []config.SDLCFirstResponderTenant{{TenantID: "t1",
			SignalRecipients: []config.SDLCFirstResponderSignalRecipient{{ACI: "aci-ops", Subject: "ops"}}}},
		Signal: config.SDLCFirstResponderSignal{GoSignalURL: "https://signal.example", StatePath: t.TempDir()},
	}
	err := s.startSDLCFirstResponders(&responderInbox{})
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "first responder" || s.sdlcFirstResponders != nil {
		t.Fatalf("err = %v, loop = %v; want an SDLCInitError for the first responder and no loop", err, s.sdlcFirstResponders)
	}
	if !strings.Contains(err.Error(), "quicbaas signalbridge register") {
		t.Fatalf("err = %v, want it to name `quicbaas signalbridge register`", err)
	}
}

// signalTenant is an enabled first responder whose one tenant is notified
// over Signal alone.
func signalTenant() config.SDLCFirstResponder {
	return config.SDLCFirstResponder{Enabled: true, Interval: time.Hour, Tenants: []config.SDLCFirstResponderTenant{{
		TenantID:         "t1",
		SignalRecipients: []config.SDLCFirstResponderSignalRecipient{{ACI: "aci-ops", Subject: "ops"}},
	}}}
}

// TestStartSDLCFirstResponders_NoSignalNotifierComposed proves a binary that
// composes no Signal notifier refuses signal_recipients, and says which binary
// composes one, rather than run without the channel.
func TestStartSDLCFirstResponders_NoSignalNotifierComposed(t *testing.T) {
	withSDLCSignalNotifier(t, nil)
	s := testReconcileServer(t)
	s.config.SDLC.FirstResponder = signalTenant()
	err := s.startSDLCFirstResponders(&responderInbox{})
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "first responder" {
		t.Fatalf("err = %v, want an SDLCInitError for the first responder", err)
	}
	if !strings.Contains(err.Error(), "composes no Signal notifier") || !strings.Contains(err.Error(), "quicbaasd does") {
		t.Fatalf("err = %v, want it to say this binary composes no Signal notifier and quicbaasd does", err)
	}
	if s.sdlcFirstResponders != nil {
		t.Fatal("a responder runs after the refusal")
	}
}

// slowStopInbox is an inbox whose read lasts until the responder is stopped
// and a little longer; returned is set as it ends.
type slowStopInbox struct {
	responderInbox
	reading  chan struct{}
	returned atomic.Bool
}

func (i *slowStopInbox) List(ctx context.Context, _ string, _ sdlc.AttentionFilter, _ *orchestration.Page) (*orchestration.PageResult[*sdlc.AttentionItem], error) {
	close(i.reading)
	<-ctx.Done()
	time.Sleep(50 * time.Millisecond)
	i.returned.Store(true)
	return nil, ctx.Err()
}

// closingNotifier is a Signal notifier that reports its Close.
type closingNotifier struct {
	SDLCSignalNotifier
	closed func()
}

func (n *closingNotifier) Close() error {
	n.closed()
	return n.SDLCSignalNotifier.Close()
}

// TestStartSDLCFirstResponders_ClosesTheSignalNotifier proves the notifier is
// closed once, after the responders have stopped, and at once when the start
// fails after it was opened.
func TestStartSDLCFirstResponders_ClosesTheSignalNotifier(t *testing.T) {
	s := testReconcileServer(t)
	inbox := &slowStopInbox{reading: make(chan struct{})}
	closes, closedWhileReading := 0, false
	withSDLCSignalNotifier(t, func(_ context.Context, _ config.SDLCFirstResponderSignal, authorizer qrdbsdk.Authorizer,
		roles SDLCRecipientRoleResolver, _ interfaces.Logger) (SDLCSignalNotifier, error) {
		notifier, err := firstresponder.New(&recordingSignal{}, authorizer, roles)
		if err != nil {
			return nil, err
		}
		return &closingNotifier{SDLCSignalNotifier: notifier, closed: func() {
			closes++
			closedWhileReading = !inbox.returned.Load()
		}}, nil
	})

	s.config.SDLC.FirstResponder = signalTenant()
	require.NoError(t, s.startSDLCFirstResponders(inbox))
	require.NotNil(t, s.sdlcFirstResponders)
	select {
	case <-inbox.reading:
	case <-time.After(10 * time.Second):
		t.Fatal("the first responder never read the inbox")
	}
	require.Zero(t, closes, "the notifier is closed while the responders run")
	s.stopSDLCFirstResponders()
	require.Equal(t, 1, closes)
	require.False(t, closedWhileReading, "the notifier is closed before its responder has stopped")

	// A second tenant with no channel fails the start after the notifier is
	// open.
	broken := signalTenant()
	broken.Tenants = append(broken.Tenants, config.SDLCFirstResponderTenant{TenantID: "t2"})
	s.config.SDLC.FirstResponder = broken
	require.Error(t, s.startSDLCFirstResponders(&responderInbox{}))
	require.Nil(t, s.sdlcFirstResponders)
	require.Equal(t, 2, closes)
}
