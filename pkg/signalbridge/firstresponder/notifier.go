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

// Package firstresponder sends the SDLC first responder's notifications over
// Signal. A Notifier logs in to go-signal as the one account in
// sdlc.first_responder.signal and builds each tenant's channel from its
// signal_recipients. Every delivery asks the permission system first: a
// recipient's QuicBaaS subject must hold sdlc:read in the tenant on its stored
// roles and attributes now, so a revoked role, or an attribute policy that
// denies it, stops the messages without a config change.
//
// quicbaasd composes the Notifier into pkg/server, which does not import this
// package: the Go SDK links pkg/server and must not link the Signal bridge.
package firstresponder

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-libsignal/pkg/protocol"
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
)

// Notifier builds the tenants' Signal channels over one sender. Every channel
// asks the notifier's recipient authorizer before each delivery.
type Notifier struct {
	sender     signalbridge.NotifySender
	recipients notify.RecipientAuthorizer
	// client is the logged-in client Close closes; nil when the caller owns
	// the sender.
	client *signalbridge.SignalClient
}

// Open logs in as the registered account in cfg.StatePath and returns the
// notifier that sends from it. authorizer is the node's composed RBAC and ABAC
// authorizer and roles reads a recipient's stored roles and attributes; both
// are required.
// Close the notifier when done.
func Open(ctx context.Context, cfg config.SDLCFirstResponderSignal, authorizer qrdbsdk.Authorizer,
	roles signalbridge.RecipientRoleResolver, log interfaces.Logger) (*Notifier, error) {
	notifier, err := New(nil, authorizer, roles)
	if err != nil {
		return nil, err
	}
	client, err := newClient(ctx, cfg, log)
	if err != nil {
		return nil, err
	}
	notifier.sender, notifier.client = client, client
	return notifier, nil
}

// New returns a notifier that sends through sender, which the caller owns:
// Close leaves it open. authorizer and roles are as for Open.
func New(sender signalbridge.NotifySender, authorizer qrdbsdk.Authorizer,
	roles signalbridge.RecipientRoleResolver) (*Notifier, error) {
	recipients, err := signalbridge.NewPermissionRecipientAuthorizer(signalbridge.PermissionRecipientAuthorizerConfig{
		Authorizer: authorizer,
		Roles:      roles,
	})
	if err != nil {
		return nil, err
	}
	return &Notifier{sender: sender, recipients: recipients}, nil
}

// signalChannelName names a tenant's Signal channels. The dispatcher writes the
// names into the text other channels carry, so they never hold a subject or an
// ACI.
const signalChannelName = "signal"

// Channels are a tenant's Signal channels, one for each recipient in the order
// given: a delivery that fails for one recipient is retried for that recipient
// alone. A single channel is named "signal", several "signal-1", "signal-2" and
// so on by position. Each asks the permission system before every delivery
// whether its recipient may receive the tenant's notifications. An empty list,
// and a recipient whose ACI is not a Signal account ID, are refused here, not
// at the first alert.
func (n *Notifier) Channels(recipients []config.SDLCFirstResponderSignalRecipient) ([]notify.Channel, error) {
	if len(recipients) == 0 {
		return nil, errors.New("signal_recipients names no recipient")
	}
	channels := make([]notify.Channel, 0, len(recipients))
	for i, recipient := range recipients {
		aci := strings.TrimSpace(recipient.ACI)
		subject := strings.TrimSpace(recipient.Subject)
		if aci == "" || subject == "" {
			return nil, fmt.Errorf("signal_recipients[%d] needs an aci and a subject", i)
		}
		id, err := protocol.ServiceIdFromServiceIdString(aci)
		if err != nil || id.Kind() != protocol.ServiceIdKindACI {
			return nil, fmt.Errorf("signal_recipients[%d].aci must be a Signal account ID (a UUID with hyphens)", i)
		}
		name := signalChannelName
		if len(recipients) > 1 {
			name += "-" + strconv.Itoa(i+1)
		}
		channel, err := signalbridge.NewNotifyChannel(signalbridge.NotifyChannelConfig{
			Sender: n.sender,
			Name:   name,
			Target: signalbridge.NotifyTarget{
				ConversationID: id.UUIDString(),
				Kind:           signalbridge.ConversationDM,
				SubjectID:      subject,
			},
			Authorizer: n.recipients,
		})
		if err != nil {
			return nil, fmt.Errorf("signal_recipients[%d]: %w", i, err)
		}
		channels = append(channels, channel)
	}
	return channels, nil
}

// Close closes the Signal client Open logged in. Close it only after the last
// delivery.
func (n *Notifier) Close() error {
	if n.client == nil {
		return nil
	}
	return n.client.Close()
}

// newClient logs in to go-signal as the registered account in cfg.StatePath.
// Login loads the account's identity and opens no inbound stream: the first
// responder only sends. Close the client when done.
func newClient(ctx context.Context, cfg config.SDLCFirstResponderSignal, log interfaces.Logger) (*signalbridge.SignalClient, error) {
	statePath := strings.TrimSpace(cfg.StatePath)
	store, err := signalbridge.NewFileStateStore(statePath)
	if err != nil {
		return nil, fmt.Errorf("signal account state %s: %w", statePath, err)
	}
	account, err := store.LoadAccount()
	_ = store.Close()
	if signalbridge.IsKind(err, signalbridge.ErrKindNotFound) {
		return nil, fmt.Errorf("no registered Signal account in %s; run `quicbaas signalbridge register --state-path %s` first",
			statePath, strings.TrimSpace(cfg.StatePath))
	}
	if err != nil {
		return nil, fmt.Errorf("signal account state %s: %w", statePath, err)
	}
	tlsConfig, err := tlsConfigFor(cfg.CAFile)
	if err != nil {
		return nil, err
	}
	url := strings.TrimSpace(cfg.GoSignalURL)
	transport, err := signalbridge.NewHTTPTransport(signalbridge.HTTPTransportConfig{
		BaseURL:         url,
		TLSClientConfig: tlsConfig,
		Logger:          log,
	})
	if err != nil {
		return nil, fmt.Errorf("go-signal transport: %w", err)
	}
	client, err := signalbridge.NewSignalClient(signalbridge.SignalClientConfig{
		ServerURL: url,
		Account:   *account,
		Transport: transport,
		Protocol:  signalbridge.NewLibSignalAdapter(),
		Logger:    log,
	})
	if err != nil {
		return nil, fmt.Errorf("signal client: %w", err)
	}
	if err := client.Login(ctx, signalbridge.LoginOptions{Account: *account}); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("signal login as the account in %s: %w", statePath, err)
	}
	return client, nil
}

// tlsConfigFor trusts caFile's certificates for go-signal, or the system roots
// when caFile is empty.
func tlsConfigFor(caFile string) (*tls.Config, error) {
	caFile = strings.TrimSpace(caFile)
	if caFile == "" {
		return &tls.Config{MinVersion: tls.VersionTLS12}, nil
	}
	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("sdlc.first_responder.signal.ca_file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("sdlc.first_responder.signal.ca_file %s holds no PEM certificate", caFile)
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}, nil
}
