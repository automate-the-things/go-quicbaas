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

package firstresponder

import (
	"context"
	"crypto/fips140"
	"os"
	"path/filepath"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
)

// The recipients' ACIs, in the form go-signal prints them.
const (
	opsACI   = "3f2b8c5e-9d41-4a77-b6e0-1c5d8a90ef12"
	ghostACI = "c04d7a1b-52e8-4f39-8a6c-7be1f3d2905a"
)

// allowAll is a node authorizer that grants every permission.
type allowAll struct{}

func (allowAll) Authorize(context.Context, *qrdbsdk.Identity, string, string) error { return nil }

// storedRoles is a role resolver over a map of subject to roles.
type storedRoles map[string][]string

func (r storedRoles) RecipientGrants(_ context.Context, _, subjectID string) (roles []string, attributes map[string]string, err error) {
	return r[subjectID], nil, nil
}

// recordingSender records the conversation of each message it is asked to
// send.
type recordingSender struct{ sent []string }

func (r *recordingSender) Send(_ context.Context, msg signalbridge.OutboundMessage) error {
	r.sent = append(r.sent, msg.ConversationID)
	return nil
}

func testLogger(t *testing.T) interfaces.Logger {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout", Component: "test"})
	require.NoError(t, err)
	return logger.NewAdapter(log)
}

// writeSignalAccount registers a Signal account in dir as `quicbaas
// signalbridge register` leaves it. FIPS 140-only mode refuses to make the
// account's key; the account then holds a stand-in, as one registered outside
// that mode would hold its key, and openedOrFIPSRefused expects its refusal.
func writeSignalAccount(t *testing.T, dir string) {
	t.Helper()
	keys, err := signalbridge.NewLibSignalAdapter().GenerateIdentityKeyPair()
	if fips140.Enforced() {
		requireFIPSOnlyRefusal(t, err)
		keys = signalbridge.IdentityKeyPairMaterial{Serialized: []byte("a key made outside FIPS 140-only mode")}
	} else {
		require.NoError(t, err)
	}
	store, err := signalbridge.NewFileStateStore(dir)
	require.NoError(t, err)
	require.NoError(t, store.SaveAccount(&signalbridge.SignalAccount{
		ACI: "aci-first-responder", DeviceID: 1, RegistrationID: 42,
		IdentityKeyPairSerialized: keys.Serialized, Password: "pw",
	}))
	require.NoError(t, store.Close())
}

// requireFIPSOnlyRefusal fails the test unless err is the Signal bridge's typed
// refusal of FIPS 140-only mode.
func requireFIPSOnlyRefusal(t *testing.T, err error) {
	t.Helper()
	require.Truef(t, signalbridge.IsKind(err, signalbridge.ErrKindUnavailableInFIPSOnlyMode),
		"err = %v, want %s", err, signalbridge.ErrKindUnavailableInFIPSOnlyMode)
}

// openedOrFIPSRefused reports whether opening the registered account gave a
// client. In FIPS 140-only mode it must not: err must be the typed refusal.
func openedOrFIPSRefused(t *testing.T, err error) bool {
	t.Helper()
	if fips140.Enforced() {
		requireFIPSOnlyRefusal(t, err)
		return false
	}
	require.NoError(t, err)
	return true
}

func TestNewSDLCSignalClient(t *testing.T) {
	log := testLogger(t)
	ctx := context.Background()

	dir := t.TempDir()
	cfg := config.SDLCFirstResponderSignal{GoSignalURL: "https://signal.example", StatePath: dir}
	if _, err := newClient(ctx, cfg, log); err == nil || !strings.Contains(err.Error(), "signalbridge register") {
		t.Fatalf("no account: err = %v, want a refusal naming `quicbaas signalbridge register`", err)
	}

	writeSignalAccount(t, dir)
	client, err := newClient(ctx, cfg, log)
	if openedOrFIPSRefused(t, err) {
		if client.Account().ACI != "aci-first-responder" {
			t.Fatalf("logged in as %q, want the registered account", client.Account().ACI)
		}
		require.NoError(t, client.Close())
	}

	bad := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(bad, []byte("not a certificate"), 0o600))
	cfg.CAFile = bad
	if _, err := newClient(ctx, cfg, log); err == nil || !strings.Contains(err.Error(), "ca_file") {
		t.Fatalf("bad CA file: err = %v, want a ca_file refusal", err)
	}
}

// TestOpen proves Open sends from the registered account, and refuses to open
// without an account or without either half of the recipient check.
func TestOpen(t *testing.T) {
	ctx, log, dir := context.Background(), testLogger(t), t.TempDir()
	cfg := config.SDLCFirstResponderSignal{GoSignalURL: "https://signal.example", StatePath: dir}
	_, err := Open(ctx, cfg, allowAll{}, storedRoles{}, log)
	require.ErrorContains(t, err, "quicbaas signalbridge register")

	writeSignalAccount(t, dir)
	_, err = Open(ctx, cfg, nil, storedRoles{}, log)
	require.Error(t, err, "opened without the node's authorizer")
	_, err = Open(ctx, cfg, allowAll{}, nil, log)
	require.Error(t, err, "opened without a role resolver")

	notifier, err := Open(ctx, cfg, allowAll{}, storedRoles{}, log)
	if !openedOrFIPSRefused(t, err) {
		require.Nil(t, notifier, "a notifier beside the refusal")
		return
	}
	channels, err := notifier.Channels([]config.SDLCFirstResponderSignalRecipient{{ACI: opsACI, Subject: "ops"}})
	require.NoError(t, err)
	require.Len(t, channels, 1)
	require.True(t, channels[0].Secure(), "Signal is end-to-end encrypted")
	require.NoError(t, notifier.Close())
}

// TestChannels proves each recipient's channel sends to that recipient when the
// check allows it and fails when it does not, and that no channel is built from
// an empty list or from a recipient with no ACI or no subject.
func TestChannels(t *testing.T) {
	sender := &recordingSender{}
	notifier, err := New(sender, allowAll{}, storedRoles{"ops": {"operator"}})
	require.NoError(t, err)
	channels, err := notifier.Channels([]config.SDLCFirstResponderSignalRecipient{
		{ACI: " " + opsACI + " ", Subject: " ops "},
		{ACI: ghostACI, Subject: "ghost"},
	})
	require.NoError(t, err)
	require.Len(t, channels, 2)
	n := notify.Notification{TenantID: "t1", Key: "k", Severity: notify.SeverityWarning, Subject: "s"}
	require.NoError(t, channels[0].Deliver(context.Background(), n))
	err = channels[1].Deliver(context.Background(), n)
	require.Truef(t, signalbridge.IsKind(err, signalbridge.ErrKindUnauthorized), "err = %v, want a refusal", err)
	require.Equal(t, []string{opsACI}, sender.sent)

	_, err = notifier.Channels(nil)
	require.ErrorContains(t, err, "signal_recipients names no recipient")

	for _, recipient := range []config.SDLCFirstResponderSignalRecipient{{Subject: "ops"}, {ACI: opsACI, Subject: " "}} {
		_, err := notifier.Channels([]config.SDLCFirstResponderSignalRecipient{recipient})
		require.ErrorContains(t, err, "signal_recipients[0] needs an aci and a subject")
	}
	require.NoError(t, notifier.Close(), "closing leaves the caller's sender alone")
}

// TestChannels_Names proves a single recipient's channel is named "signal" and
// several are numbered by position, and that no name holds a subject or an ACI:
// the dispatcher writes the names into the Slack text.
func TestChannels_Names(t *testing.T) {
	notifier, err := New(&recordingSender{}, allowAll{}, storedRoles{})
	require.NoError(t, err)
	all := []config.SDLCFirstResponderSignalRecipient{
		{ACI: opsACI, Subject: "ops"},
		{ACI: ghostACI, Subject: "ghost"},
		{ACI: "7e1d0c9b-3a52-4b68-9f17-d2c6a4508e3b", Subject: "carol@example.test"},
	}
	for count, want := range map[int][]string{
		1: {"signal"},
		3: {"signal-1", "signal-2", "signal-3"},
	} {
		channels, err := notifier.Channels(all[:count])
		require.NoError(t, err)
		var names []string
		for _, channel := range channels {
			names = append(names, channel.Name())
			for _, recipient := range all {
				require.NotContains(t, channel.Name(), recipient.Subject)
				require.NotContains(t, channel.Name(), recipient.ACI)
			}
		}
		require.Equal(t, want, names)
	}
}

// TestChannels_ParsesTheACI proves a recipient whose ACI is not a Signal account
// ID is refused as the channel is built, by its index and without its value,
// and that an upper-case ACI is sent to in its canonical form.
func TestChannels_ParsesTheACI(t *testing.T) {
	sender := &recordingSender{}
	notifier, err := New(sender, allowAll{}, storedRoles{"ops": {"operator"}})
	require.NoError(t, err)
	for name, aci := range map[string]string{
		"not a UUID":      "aci-ops",
		"one digit short": opsACI[:len(opsACI)-1],
		"not hexadecimal": "g" + opsACI[1:],
		"PNI":             "PNI:" + opsACI,
		"without hyphens": strings.ReplaceAll(opsACI, "-", ""),
		"spaces inside":   strings.ReplaceAll(opsACI, "-", " "),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := notifier.Channels([]config.SDLCFirstResponderSignalRecipient{
				{ACI: ghostACI, Subject: "ghost"},
				{ACI: aci, Subject: "ops"},
			})
			require.ErrorContains(t, err, "signal_recipients[1].aci must be a Signal account ID")
			require.NotContains(t, err.Error(), aci, "the refusal repeats the value")
		})
	}

	channels, err := notifier.Channels([]config.SDLCFirstResponderSignalRecipient{
		{ACI: strings.ToUpper(opsACI), Subject: "ops"},
	})
	require.NoError(t, err)
	require.Len(t, channels, 1)
	require.NoError(t, channels[0].Deliver(context.Background(), notify.Notification{
		TenantID: "t1", Key: "k", Severity: notify.SeverityWarning, Subject: "s",
	}))
	require.Equal(t, []string{opsACI}, sender.sent)
}
