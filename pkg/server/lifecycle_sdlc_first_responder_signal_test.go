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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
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
	recipients, err := newSDLCRecipientAuthorizer(f.s.capturedNodeAuthorizer, f.s.sdlcIdentityStore)
	require.NoError(t, err)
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
	signal := &recordingSignal{}
	swept := make(chan sdlc.FirstResponderSweep, 1)
	responders, err := newSDLCFirstResponders(cfg, sdlcFirstResponderDeps{
		Attention:   inbox,
		Secrets:     responderSecrets{"acme/notify/slack": hook.URL + "/hook"},
		SlackClient: hook.Client(),
		Signal:      signal,
		Recipients:  recipients,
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
	recipients, err := newSDLCRecipientAuthorizer(func() qrdbsdk.Authorizer { return nil }, f.s.sdlcIdentityStore)
	require.NoError(t, err)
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

// writeSignalAccount registers a Signal account in dir as `quicbaas
// signalbridge register` leaves it.
func writeSignalAccount(t *testing.T, dir string) {
	t.Helper()
	keys, err := signalbridge.NewLibSignalAdapter().GenerateIdentityKeyPair()
	require.NoError(t, err)
	store, err := signalbridge.NewFileStateStore(filepath.Join(dir, sdlcSignalStateFile), true)
	require.NoError(t, err)
	require.NoError(t, store.SaveAccount(&signalbridge.SignalAccount{
		ACI: "aci-first-responder", DeviceID: 1, RegistrationID: 42,
		IdentityKeyPairSerialized: keys.Serialized, Password: "pw",
	}))
	require.NoError(t, store.Close())
}

func TestNewSDLCSignalClient(t *testing.T) {
	log := logger.NewAdapter(testReconcileServer(t).logger)
	ctx := context.Background()

	dir := t.TempDir()
	cfg := config.SDLCFirstResponderSignal{GoSignalURL: "https://signal.example", StatePath: dir}
	if _, err := newSDLCSignalClient(ctx, cfg, log); err == nil || !strings.Contains(err.Error(), "signalbridge register") {
		t.Fatalf("no account: err = %v, want a refusal naming `quicbaas signalbridge register`", err)
	}

	writeSignalAccount(t, dir)
	client, err := newSDLCSignalClient(ctx, cfg, log)
	require.NoError(t, err)
	if client.Account().ACI != "aci-first-responder" {
		t.Fatalf("logged in as %q, want the registered account", client.Account().ACI)
	}
	require.NoError(t, client.Close())

	bad := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(bad, []byte("not a certificate"), 0o600))
	cfg.CAFile = bad
	if _, err := newSDLCSignalClient(ctx, cfg, log); err == nil || !strings.Contains(err.Error(), "ca_file") {
		t.Fatalf("bad CA file: err = %v, want a ca_file refusal", err)
	}
}

// TestStartSDLCFirstResponders_SignalWithoutAnAccountIsRefused proves an
// enabled first responder whose Signal account is not registered refuses the
// module rather than run without its preferred channel.
func TestStartSDLCFirstResponders_SignalWithoutAnAccountIsRefused(t *testing.T) {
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
}
