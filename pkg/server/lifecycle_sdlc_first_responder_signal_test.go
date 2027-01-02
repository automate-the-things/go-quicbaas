//go:build !integration || rest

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
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	quicbaaspermission "github.com/jeremyhahn/go-quicbaas/pkg/permission"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge/firstresponder"
)

// openRealSignalNotifier opens the notifier quicbaasd composes.
func openRealSignalNotifier(ctx context.Context, cfg config.SDLCFirstResponderSignal, authorizer qrdbsdk.Authorizer,
	roles SDLCRecipientRoleResolver, log interfaces.Logger) (SDLCSignalNotifier, error) {
	notifier, err := firstresponder.Open(ctx, cfg, authorizer, roles, log)
	if err != nil {
		return nil, err
	}
	return notifier, nil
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
			{ACI: signalACI("operator"), Subject: "operator"},
			{ACI: signalACI("operator-email"), Subject: "operator@example.test"},
			{ACI: signalACI("viewer"), Subject: "viewer"},
			{ACI: signalACI("held"), Subject: "held"},
			{ACI: signalACI("ghost"), Subject: "ghost"},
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
		if result.Listed != 1 || result.Notified != 0 || result.Failed != 1 {
			t.Fatalf("sweep %+v, want the one item still owed to the refused recipients", result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the first responder never swept")
	}
	s.stopSDLCFirstResponders()

	got := map[string]string{}
	for _, msg := range signal.messages() {
		got[msg.ConversationID] = msg.Body
	}
	if len(got) != 2 || got[signalACI("operator")] == "" || got[signalACI("operator-email")] == "" {
		t.Fatalf("Signal sent to %v, want only the operator's two ACIs", keysOf(got))
	}
	if !strings.Contains(got[signalACI("operator")], "the deploy needs a ruling") {
		t.Fatalf("the operator's Signal message is %q, want the item's subject", got[signalACI("operator")])
	}
	select {
	case <-posts:
	default:
		t.Fatal("Slack, configured beside Signal, was not posted")
	}
}

// flakySignal is a Signal sender whose sends to an ACI fail as many times as
// failures says, and are recorded after that. attempts counts every send.
type flakySignal struct {
	recordingSignal
	failures map[string]int
	attempts map[string]int
}

func (f *flakySignal) Send(ctx context.Context, msg signalbridge.OutboundMessage) error {
	if f.attempts == nil {
		f.attempts = map[string]int{}
	}
	f.attempts[msg.ConversationID]++
	if f.failures[msg.ConversationID] > 0 {
		f.failures[msg.ConversationID]--
		return errors.New("go-signal did not answer")
	}
	return f.recordingSignal.Send(ctx, msg)
}

// received is how many messages each ACI got.
func (f *flakySignal) received() map[string]int {
	got := map[string]int{}
	for _, msg := range f.messages() {
		got[msg.ConversationID]++
	}
	return got
}

// signalAndSlackResponder is the first responder of "acme" with one open item,
// notified over Signal to the subjects, each at its signalACI, and over Slack.
func signalAndSlackResponder(t *testing.T, f attributeDenyFixture, signal signalbridge.NotifySender, subjects ...string) (*sdlc.FirstResponder, chan string) {
	t.Helper()
	notifier, _ := openSignalOver(t, f.s, signal)
	hook, posts := slackWebhook(t)
	var recipients []config.SDLCFirstResponderSignalRecipient
	for _, subject := range subjects {
		recipients = append(recipients, config.SDLCFirstResponderSignalRecipient{ACI: signalACI(subject), Subject: subject})
	}
	responders, err := newSDLCFirstResponders(
		config.SDLCFirstResponder{Enabled: true, Interval: time.Hour, Tenants: []config.SDLCFirstResponderTenant{
			{TenantID: "acme", SlackWebhookSecret: "notify/slack", SignalRecipients: recipients},
		}},
		sdlcFirstResponderDeps{
			Signal:      notifier,
			Secrets:     responderSecrets{"acme/notify/slack": hook.URL + "/hook"},
			SlackClient: hook.Client(),
			Attention: &responderInbox{items: map[string][]*sdlc.AttentionItem{
				"acme": {parkedItem("task-1", "the deploy needs a ruling")},
			}},
		})
	require.NoError(t, err)
	return responders["acme"], posts
}

// TestSDLCFirstResponders_AFailedSignalRecipientIsRetriedAlone proves a
// recipient whose send failed gets the notification on the next sweep, and the
// recipient and the Slack channel that have it are not sent to again.
func TestSDLCFirstResponders_AFailedSignalRecipientIsRetriedAlone(t *testing.T) {
	f := signalRecipientsFixture(t)
	createReader(t, f, "second", nil)
	signal := &flakySignal{failures: map[string]int{signalACI("second"): 1}}
	responder, posts := signalAndSlackResponder(t, f, signal, "operator", "second")
	ctx := context.Background()

	first, err := responder.Sweep(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, 1, signal.attempts[signalACI("second")], "the second recipient was sent to")
	require.Equal(t, map[string]int{signalACI("operator"): 1}, signal.received())
	require.Len(t, posts, 1, "Slack posts after the first sweep")

	_, err = responder.Sweep(ctx, "acme")
	require.NoError(t, err)
	both := map[string]int{signalACI("operator"): 1, signalACI("second"): 1}
	require.Equal(t, both, signal.received(), "the failed recipient is retried, and it alone")
	require.Len(t, posts, 1, "Slack has the item already")
	require.Equal(t, 1, first.Failed, "the first sweep owes a delivery")

	result, err := responder.Sweep(ctx, "acme")
	require.NoError(t, err)
	require.Zero(t, result.Failed)
	require.Equal(t, both, signal.received(), "nothing is owed after the retry")
	require.Len(t, posts, 1)
}

// TestSDLCFirstResponders_ARefusedSignalRecipientIsAskedAgain proves a
// recipient the permission check refuses stays owed while the others get the
// notification once, and gets the item that is still open once its role
// allows it.
func TestSDLCFirstResponders_ARefusedSignalRecipientIsAskedAgain(t *testing.T) {
	f := signalRecipientsFixture(t)
	signal := &flakySignal{}
	responder, posts := signalAndSlackResponder(t, f, signal, "viewer", "operator")
	ctx := context.Background()

	for range 2 {
		result, err := responder.Sweep(ctx, "acme")
		require.NoError(t, err)
		require.Equal(t, map[string]int{signalACI("operator"): 1}, signal.received())
		require.Zero(t, signal.attempts[signalACI("viewer")], "sent to a recipient without sdlc:read")
		require.Len(t, posts, 1)
		require.Equal(t, 1, result.Failed, "the refused recipient is owed the item")
	}

	viewer, err := f.store.GetUserByUsername(ctx, "acme", "viewer")
	require.NoError(t, err)
	require.NoError(t, f.store.AssignRole(ctx, "acme", viewer.ID, sdlcReaderRole))
	for range 2 {
		result, err := responder.Sweep(ctx, "acme")
		require.NoError(t, err)
		require.Zero(t, result.Failed)
		require.Equal(t, map[string]int{signalACI("operator"): 1, signalACI("viewer"): 1}, signal.received())
		require.Len(t, posts, 1)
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
// check answers an error, and NotifyChannel does not send.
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
	grants := identityStoreRecipientRoles(f.s.sdlcIdentityStore)
	ctx := context.Background()
	source := map[string]string{"quicbaas.recipient_source": "user_record"}
	for subject, want := range map[string]struct {
		roles      int
		attributes map[string]string
	}{
		"operator":              {1, source},
		"operator@example.test": {1, source},
		"viewer":                {0, source},
		"bob":                   {0, map[string]string{"department": "eng", "quicbaas.recipient_source": "user_record"}},
		"held":                  {0, nil},
		"ghost":                 {0, nil},
	} {
		roles, attributes, err := grants.RecipientGrants(ctx, "acme", subject)
		if err != nil || len(roles) != want.roles {
			t.Fatalf("%s: roles %v, err %v; want %d role(s)", subject, roles, err, want.roles)
		}
		require.Equal(t, want.attributes, attributes, "attributes of %s", subject)
	}

	// The answer is the caller's own: neither the entry added to it nor a
	// change the caller makes reaches the stored user.
	_, attributes, err := grants.RecipientGrants(ctx, "acme", "bob")
	require.NoError(t, err)
	attributes["department"] = "finance"
	bob, err := f.store.GetUserByUsername(ctx, "acme", "bob")
	require.NoError(t, err)
	require.Equal(t, map[string]string{"department": "eng"}, bob.Attributes)

	unavailable := identityStoreRecipientRoles((&Server{}).sdlcIdentityStore)
	if _, _, err := unavailable.RecipientGrants(ctx, "acme", "operator"); err == nil {
		t.Fatal("a node with no identity store answered, want an error")
	}
}

// createReader stores a user of "acme" that holds the sdlc-reader role and
// the given attributes, and returns its ID.
func createReader(t *testing.T, f attributeDenyFixture, name string, attributes map[string]string) uint64 {
	t.Helper()
	user, err := f.store.CreateUser(context.Background(), "acme", iam.CreateUserOptions{
		Username: name, Name: name, Email: name + "@example.test",
		Roles: []string{sdlcReaderRole}, Attributes: attributes, Lifecycle: iam.LifecycleActive,
	})
	require.NoError(t, err)
	return user.ID
}

// addSDLCDeny denies every action on sdlc in "acme" to the subjects selected,
// when the conditions hold. A reload replaces the node's whole policy set, so
// the fixture's own policies are loaded again beside it.
func addSDLCDeny(t *testing.T, f attributeDenyFixture, subjects iam.SubjectSelector, when ...iam.Condition) {
	t.Helper()
	denyFinance := abacTestPolicy("deny-finance", "acme", "", "kv", iam.EffectDeny)
	denyFinance.Spec.Subjects = iam.SubjectSelector{Match: map[string]interface{}{"user_attrs.department": "finance"}}
	denyFinance.Spec.Rules[0].Resources = []string{"kv", "kv/**"}
	denySDLC := abacTestPolicy("deny-sdlc", "acme", "", "sdlc", iam.EffectDeny)
	denySDLC.Spec.Subjects = subjects
	denySDLC.Spec.Rules[0].When = when
	var policies []*qrdbsdk.ABACPolicy
	for _, p := range []*iam.Policy{
		abacTestPolicy("grant-alice", "acme", "alice", "kv/**", iam.EffectAllow),
		abacTestPolicy("grant-bob", "acme", "bob", "kv/**", iam.EffectAllow),
		abacTestPolicy("grant-bob-kv", "acme", "bob", "kv", iam.EffectAllow),
		denyFinance,
		denySDLC,
	} {
		policy, err := policyToABAC(p)
		require.NoError(t, err)
		policies = append(policies, policy)
	}
	require.NoError(t, f.s.qrdbNode.ABACPolicyReloader().Reload(policies))
}

// sweepSignalOnce announces one item of "acme" over Signal to the subjects,
// each at its signalACI, and returns the ACIs that received it.
func sweepSignalOnce(t *testing.T, f attributeDenyFixture, subjects ...string) []string {
	t.Helper()
	signal := &recordingSignal{}
	notifier, _ := openSignalOver(t, f.s, signal)
	var recipients []config.SDLCFirstResponderSignalRecipient
	for _, subject := range subjects {
		recipients = append(recipients, config.SDLCFirstResponderSignalRecipient{ACI: signalACI(subject), Subject: subject})
	}
	responders, err := newSDLCFirstResponders(
		config.SDLCFirstResponder{Enabled: true, Interval: time.Hour, Tenants: []config.SDLCFirstResponderTenant{
			{TenantID: "acme", SignalRecipients: recipients},
		}},
		sdlcFirstResponderDeps{Signal: notifier, Attention: &responderInbox{items: map[string][]*sdlc.AttentionItem{
			"acme": {parkedItem("task-1", "the deploy needs a ruling")},
		}}})
	require.NoError(t, err)
	_, err = responders["acme"].Sweep(context.Background(), "acme")
	require.NoError(t, err)
	var got []string
	for _, msg := range signal.messages() {
		got = append(got, msg.ConversationID)
	}
	return got
}

// inboxCheck asks the server's own check for sdlc:read, as a request to the
// inbox does, for the user with this ID on its stored roles and attributes.
func inboxCheck(f attributeDenyFixture, name string, userID uint64) error {
	identity := auth.MarkTokenSubject(&qrdbsdk.Identity{Subject: name, TenantID: "acme"}, userID)
	return (&qrdbGRPCRBACAuthorizer{server: f.s}).Authorize(
		qrdbsdk.ContextWithTenant(context.Background(), "acme"), identity, "sdlc", "read")
}

// TestSDLCFirstResponders_AttributePolicyStopsSignal proves the recipient
// check sees the user's stored attributes: a user the inbox refuses because of
// its department gets no Signal message, and a user of another department does.
func TestSDLCFirstResponders_AttributePolicyStopsSignal(t *testing.T) {
	f := signalRecipientsFixture(t)
	finID := createReader(t, f, "fin", map[string]string{"department": "finance"})
	devID := createReader(t, f, "dev", map[string]string{"department": "eng"})
	require.ElementsMatch(t, []string{signalACI("fin"), signalACI("dev")}, sweepSignalOnce(t, f, "fin", "dev"),
		"both hold sdlc:read before the policy")

	addSDLCDeny(t, f, iam.SubjectSelector{Match: map[string]interface{}{"user_attrs.department": "finance"}})
	err := inboxCheck(f, "fin", finID)
	require.Error(t, err)
	require.True(t, isQRDBDenial(err), "the inbox refuses fin with a denial: %v", err)
	require.NoError(t, inboxCheck(f, "dev", devID))
	require.Equal(t, []string{signalACI("dev")}, sweepSignalOnce(t, f, "fin", "dev"))
}

// TestSDLCFirstResponders_MissingAttributePolicyStopsSignal proves a policy
// that denies when an attribute does not exist stops a user whose record holds
// no attributes at all, and leaves that record as it is.
func TestSDLCFirstResponders_MissingAttributePolicyStopsSignal(t *testing.T) {
	f := signalRecipientsFixture(t)
	createReader(t, f, "blank", map[string]string{})
	createReader(t, f, "cleared", map[string]string{"clearance": "ops"})
	require.ElementsMatch(t, []string{signalACI("blank"), signalACI("cleared")}, sweepSignalOnce(t, f, "blank", "cleared"),
		"both hold sdlc:read before the policy")

	addSDLCDeny(t, f, iam.SubjectSelector{Any: true}, iam.Condition{Expression: "subject.user_attrs.clearance notexists"})
	require.Equal(t, []string{signalACI("cleared")}, sweepSignalOnce(t, f, "blank", "cleared"))

	for name, want := range map[string]map[string]string{"blank": nil, "cleared": {"clearance": "ops"}} {
		user, err := f.store.GetUserByUsername(context.Background(), "acme", name)
		require.NoError(t, err)
		require.Len(t, user.Attributes, len(want), "stored attributes of %s", name)
		require.NotContains(t, user.Attributes, recipientSourceAttribute)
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
			SignalRecipients: []config.SDLCFirstResponderSignalRecipient{{ACI: signalACI("ops"), Subject: "ops"}}}},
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
		SignalRecipients: []config.SDLCFirstResponderSignalRecipient{{ACI: signalACI("ops"), Subject: "ops"}},
	}}}
}

// secretsOnlyQuicBaaS is a service facade with a secrets service and nothing
// else; an empty inbox never reads a secret from it.
type secretsOnlyQuicBaaS struct{ service.QuicBaaS }

func (secretsOnlyQuicBaaS) Secrets() service.SecretsService {
	return struct{ service.SecretsService }{}
}

// TestStartSDLCFirstResponders_NoSignalNotifierComposed proves a build without
// Signal support runs Slack, and refuses signal_recipients, naming the build
// tag that adds Signal, rather than run without the channel.
func TestStartSDLCFirstResponders_NoSignalNotifierComposed(t *testing.T) {
	withSDLCSignalNotifier(t, nil)
	slack := testReconcileServer(t)
	slack.quicBaaSService = secretsOnlyQuicBaaS{}
	slack.config.SDLC.FirstResponder = config.SDLCFirstResponder{Enabled: true, Interval: time.Hour,
		Tenants: []config.SDLCFirstResponderTenant{{TenantID: "t1", SlackWebhookSecret: "notify/slack"}}}
	require.NoError(t, slack.startSDLCFirstResponders(&responderInbox{}))
	require.NotNil(t, slack.sdlcFirstResponders, "Slack alone does not run")
	slack.stopSDLCFirstResponders()

	s := testReconcileServer(t)
	s.config.SDLC.FirstResponder = signalTenant()
	err := s.startSDLCFirstResponders(&responderInbox{})
	var initErr *SDLCInitError
	if !errors.As(err, &initErr) || initErr.Component != "first responder" {
		t.Fatalf("err = %v, want an SDLCInitError for the first responder", err)
	}
	if !strings.Contains(err.Error(), "this build has no Signal support") || !strings.Contains(err.Error(), "build tag quicbaas_signal") {
		t.Fatalf("err = %v, want it to say this build has no Signal support and name the build tag quicbaas_signal", err)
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
