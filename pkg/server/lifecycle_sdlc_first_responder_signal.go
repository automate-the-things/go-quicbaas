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
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
)

// =============================================================================
// The first responder's Signal channel
// =============================================================================
//
// Signal is the preferred channel: end-to-end encrypted, so it alone carries
// an item's details (the dispatcher keeps a sensitive body off Slack). Each
// tenant's signal_recipients become one signalbridge.NotifyChannel, sent from
// the one account in sdlc.first_responder.signal. Every delivery asks the
// permission system first: a recipient's QuicBaaS subject must hold sdlc:read
// in the tenant on the roles stored on its user record now, and its account
// must be one that may log in, so a revoked role or a suspended account stops
// the messages without a config change.

// sdlcSignalStateFile is the file `quicbaas signalbridge register` writes in
// its state directory.
const sdlcSignalStateFile = "state.json"

// usesSDLCSignal reports whether any tenant lists Signal recipients.
func usesSDLCSignal(cfg config.SDLCFirstResponder) bool {
	for _, tenant := range cfg.Tenants {
		if len(tenant.SignalRecipients) > 0 {
			return true
		}
	}
	return false
}

// newSDLCSignalClient logs in to go-signal as the registered account in
// cfg.StatePath. Login loads the account's identity and opens no inbound
// stream: the first responder only sends. Close the client when done.
func newSDLCSignalClient(ctx context.Context, cfg config.SDLCFirstResponderSignal, log interfaces.Logger) (*signalbridge.SignalClient, error) {
	statePath := filepath.Join(strings.TrimSpace(cfg.StatePath), sdlcSignalStateFile)
	store, err := signalbridge.NewFileStateStore(statePath, false)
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
	tlsConfig, err := sdlcSignalTLSConfig(cfg.CAFile)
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

// sdlcSignalTLSConfig trusts caFile's certificates for go-signal, or the
// system roots when caFile is empty.
func sdlcSignalTLSConfig(caFile string) (*tls.Config, error) {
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

// newSDLCSignalChannel is a tenant's Signal channel: one direct message to
// each recipient the authorizer lets receive the tenant's notifications.
func newSDLCSignalChannel(recipients []config.SDLCFirstResponderSignalRecipient, sender signalbridge.NotifySender,
	authorizer notify.RecipientAuthorizer) (notify.Channel, error) {
	targets := make([]signalbridge.NotifyTarget, 0, len(recipients))
	for i, recipient := range recipients {
		aci := strings.TrimSpace(recipient.ACI)
		subject := strings.TrimSpace(recipient.Subject)
		if aci == "" || subject == "" {
			return nil, fmt.Errorf("signal_recipients[%d] needs an aci and a subject", i)
		}
		targets = append(targets, signalbridge.NotifyTarget{
			ConversationID: aci,
			Kind:           signalbridge.ConversationDM,
			SubjectID:      subject,
		})
	}
	return signalbridge.NewNotifyChannel(signalbridge.NotifyChannelConfig{
		Sender:     sender,
		Targets:    targets,
		Authorizer: authorizer,
	})
}

// newSDLCRecipientAuthorizer is the permission system's answer to who may
// receive a tenant's notifications: the node's composed RBAC and ABAC
// authorizer, deciding on the roles stored on the recipient's user record.
func newSDLCRecipientAuthorizer(node func() qrdbsdk.Authorizer,
	identities func(context.Context) (*iam.IdentityStore, error)) (*signalbridge.PermissionRecipientAuthorizer, error) {
	return signalbridge.NewPermissionRecipientAuthorizer(signalbridge.PermissionRecipientAuthorizerConfig{
		Authorizer: lazyNodeAuthorizer(node),
		Roles:      identityStoreRecipientRoles(identities),
	})
}

// lazyNodeAuthorizer asks the node authorizer captured when the node was
// built. Before that there is none, and the check cannot decide: an error,
// so the recipient is skipped rather than allowed.
type lazyNodeAuthorizer func() qrdbsdk.Authorizer

var errNodeAuthorizerNotBuilt = errors.New("the node's authorizer is not built")

func (f lazyNodeAuthorizer) Authorize(ctx context.Context, identity *qrdbsdk.Identity, resource, action string) error {
	authz := f()
	if authz == nil {
		return errNodeAuthorizerNotBuilt
	}
	return authz.Authorize(ctx, identity, resource, action)
}

// identityStoreRecipientRoles reads a recipient's roles from its user record:
// a subject with "@" is the email the user logs in with, any other a
// username. An unknown subject, and an account that may not log in, hold no
// roles.
type identityStoreRecipientRoles func(context.Context) (*iam.IdentityStore, error)

var errIdentityStoreUnavailable = errors.New("identity store unavailable")

func (f identityStoreRecipientRoles) RecipientRoles(ctx context.Context, tenantID, subjectID string) ([]string, error) {
	store, err := f(ctx)
	if err != nil {
		return nil, err
	}
	if store == nil {
		return nil, errIdentityStoreUnavailable
	}
	var user *iam.User
	if strings.Contains(subjectID, "@") {
		user, err = store.GetUserByEmail(ctx, tenantID, subjectID)
	} else {
		user, err = store.GetUserByUsername(ctx, tenantID, subjectID)
	}
	if iam.IsUserNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if user == nil || !user.CanAuthenticate() {
		return nil, nil
	}
	return slices.Clone(user.Roles), nil
}

// sdlcIdentityStore is the node's identity store, for the recipient check.
func (s *Server) sdlcIdentityStore(ctx context.Context) (*iam.IdentityStore, error) {
	accessor, ok := s.quicBaaSService.(identityStoreAccessor)
	if !ok {
		return nil, errIdentityStoreUnavailable
	}
	return accessor.GetIdentityStore(ctx)
}
