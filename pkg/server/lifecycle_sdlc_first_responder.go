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
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/notify"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge"
)

// =============================================================================
// The first responder
// =============================================================================
//
// The attention inbox lists what only an operator can clear; the first
// responder makes sure an operator hears about it without opening the inbox.
// Each tenant named in sdlc.first_responder.tenants gets its own notifier
// (notify.Dispatcher) over its own channels, and its own sdlc.FirstResponder
// sweeping its inbox. One dispatcher per tenant, because a channel is bound to
// one tenant's operators: a shared Slack webhook would carry every tenant's
// items to one tenant's room.
//
// Signal (lifecycle_sdlc_first_responder_signal.go) is the preferred channel
// and Slack the other; a tenant has either or both. Slack's webhook URL is the
// credential, so it is a tenant secret read on each delivery, never a value in
// the config file.

// sdlcFirstResponders is the running first responder loop and the means to
// stop it.
type sdlcFirstResponders struct {
	stop context.CancelFunc
	wg   sync.WaitGroup
	// release frees what the responders send through (the Signal client),
	// after they have stopped; nil when there is nothing to free.
	release func()
}

// sdlcFirstResponderDeps is what the responders are built from.
type sdlcFirstResponderDeps struct {
	// Attention is the module's attention inbox. Required.
	Attention sdlc.AttentionLister
	// Secrets resolves each tenant's Slack webhook secret. Required when a
	// tenant names one.
	Secrets orchestration.AccountSecretResolver
	// SlackClient posts to Slack; nil means a new client.
	SlackClient *http.Client
	// Signal sends the Signal messages, and Recipients decides who may
	// receive them. Both required when a tenant lists signal_recipients.
	Signal     signalbridge.NotifySender
	Recipients notify.RecipientAuthorizer
	// OnSweep is called after each sweep; nil for none.
	OnSweep func(tenantID string, result sdlc.FirstResponderSweep, err error)
}

// secretSlackChannel is a Slack channel whose webhook URL is a tenant secret,
// resolved on each delivery so a rotated webhook takes effect without a
// restart.
type secretSlackChannel struct {
	secrets  orchestration.AccountSecretResolver
	tenantID string
	ref      string
	client   *http.Client
}

var _ notify.Channel = (*secretSlackChannel)(nil)

// Name implements notify.Channel.
func (c *secretSlackChannel) Name() string { return "slack" }

// Secure implements notify.Channel: Slack is not end-to-end encrypted.
func (c *secretSlackChannel) Secure() bool { return false }

// Deliver implements notify.Channel. The error names the secret reference,
// never the URL it holds.
func (c *secretSlackChannel) Deliver(ctx context.Context, n notify.Notification) error {
	value, err := c.secrets.ResolveAccountSecret(ctx, c.tenantID, c.ref)
	if err != nil {
		return fmt.Errorf("slack webhook secret %q of tenant %s: %w", c.ref, c.tenantID, err)
	}
	if value == nil {
		return fmt.Errorf("slack webhook secret %q of tenant %s: no value", c.ref, c.tenantID)
	}
	channel, err := notify.NewSlackChannel(notify.SlackConfig{
		TenantID:   c.tenantID,
		WebhookURL: strings.TrimSpace(string(value.Data)),
		HTTPClient: c.client,
	})
	if err != nil {
		return fmt.Errorf("slack webhook secret %q of tenant %s: %w", c.ref, c.tenantID, err)
	}
	return channel.Deliver(ctx, n)
}

// newSDLCFirstResponders builds one first responder per configured tenant,
// keyed by tenant ID, each notifying over its own Signal and Slack channels.
func newSDLCFirstResponders(cfg config.SDLCFirstResponder, deps sdlcFirstResponderDeps) (map[string]*sdlc.FirstResponder, error) {
	if deps.Attention == nil {
		return nil, errors.New("the first responder needs the attention inbox")
	}
	responders := make(map[string]*sdlc.FirstResponder, len(cfg.Tenants))
	for i, tenant := range cfg.Tenants {
		tenantID := strings.TrimSpace(tenant.TenantID)
		if tenantID == "" {
			return nil, fmt.Errorf("sdlc.first_responder.tenants[%d].tenant_id is required", i)
		}
		if _, dup := responders[tenantID]; dup {
			return nil, fmt.Errorf("sdlc.first_responder.tenants[%d] names tenant %s a second time", i, tenantID)
		}
		var channels []notify.Channel
		if len(tenant.SignalRecipients) > 0 {
			if deps.Signal == nil || deps.Recipients == nil {
				return nil, fmt.Errorf("sdlc.first_responder.tenants[%d] lists signal_recipients, and no Signal account is configured", i)
			}
			channel, err := newSDLCSignalChannel(tenant.SignalRecipients, deps.Signal, deps.Recipients)
			if err != nil {
				return nil, fmt.Errorf("sdlc.first_responder.tenants[%d]: %w", i, err)
			}
			channels = append(channels, channel)
		}
		if tenant.SlackWebhookSecret != "" {
			if deps.Secrets == nil {
				return nil, errors.New("the first responder reads each tenant's Slack webhook from its secrets, and this node has no secrets service")
			}
			if err := orchestration.ValidateAccountSecretRef(tenant.SlackWebhookSecret); err != nil {
				return nil, fmt.Errorf("sdlc.first_responder.tenants[%d].slack_webhook_secret: %w", i, err)
			}
			channels = append(channels, &secretSlackChannel{secrets: deps.Secrets, tenantID: tenantID,
				ref: tenant.SlackWebhookSecret, client: deps.SlackClient})
		}
		if len(channels) == 0 {
			return nil, fmt.Errorf("sdlc.first_responder.tenants[%d] has no channel: name a slack_webhook_secret or signal_recipients", i)
		}
		dispatcher, err := notify.NewDispatcher(notify.DispatcherConfig{Channels: channels})
		if err != nil {
			return nil, fmt.Errorf("tenant %s: %w", tenantID, err)
		}
		responder, err := sdlc.NewFirstResponder(sdlc.FirstResponderConfig{
			Attention: deps.Attention,
			Notifier:  dispatcher,
			Interval:  cfg.Interval,
			OnSweep:   deps.OnSweep,
		})
		if err != nil {
			return nil, fmt.Errorf("tenant %s: %w", tenantID, err)
		}
		responders[tenantID] = responder
	}
	return responders, nil
}

// startSDLCFirstResponders starts the first responder of every configured
// tenant. Disabled is the default, and says so; a configuration the
// responders cannot be built from refuses the module, as a broken worker
// image configuration does.
func (s *Server) startSDLCFirstResponders(attention sdlc.AttentionLister) error {
	cfg := s.config.SDLC.FirstResponder
	if !cfg.Enabled {
		s.logger.Info("sdlc: first responder disabled (sdlc.first_responder.enabled=false)")
		return nil
	}
	deps := sdlcFirstResponderDeps{
		Attention: attention,
		Secrets:   s.workerImageSecrets(),
		OnSweep:   s.logSDLCFirstResponderSweep,
	}
	var release func()
	if usesSDLCSignal(cfg) {
		recipients, err := newSDLCRecipientAuthorizer(s.capturedNodeAuthorizer, s.sdlcIdentityStore)
		if err != nil {
			return &SDLCInitError{Component: "first responder", Cause: err}
		}
		client, err := newSDLCSignalClient(context.Background(), cfg.Signal, logger.NewAdapter(s.logger))
		if err != nil {
			return &SDLCInitError{Component: "first responder", Cause: err}
		}
		deps.Signal, deps.Recipients = client, recipients
		release = func() { _ = client.Close() }
	}
	responders, err := newSDLCFirstResponders(cfg, deps)
	if err != nil {
		if release != nil {
			release()
		}
		return &SDLCInitError{Component: "first responder", Cause: err}
	}
	s.runSDLCFirstResponders(responders)
	s.sdlcFirstResponders.release = release
	return nil
}

// runSDLCFirstResponders runs each tenant's responder on its own goroutine
// until stopSDLCFirstResponders. Each sweeps at once, then on its interval.
func (s *Server) runSDLCFirstResponders(responders map[string]*sdlc.FirstResponder) {
	ctx, stop := context.WithCancel(context.Background())
	loop := &sdlcFirstResponders{stop: stop}
	for tenantID, responder := range responders {
		loop.wg.Add(1)
		go func() {
			defer loop.wg.Done()
			_ = responder.Run(ctx, tenantID)
		}()
	}
	s.sdlcFirstResponders = loop
	s.logger.Infof("sdlc: first responder started for %d tenant(s)", len(responders))
}

// logSDLCFirstResponderSweep reports one sweep: a sweep that could not read
// the inbox, and items still owed a delivery, are logged; a sweep cut short
// by shutdown is not.
func (s *Server) logSDLCFirstResponderSweep(tenantID string, result sdlc.FirstResponderSweep, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		return
	case err != nil:
		s.logger.WithError(err).Warnf("sdlc: first responder sweep of tenant %s did not complete", tenantID)
	case result.Failed > 0:
		s.logger.Infof("sdlc: first responder owes tenant %s %d notification(s); retrying next sweep", tenantID, result.Failed)
	case result.Notified > 0:
		s.logger.Debugf("sdlc: first responder notified tenant %s of %d item(s)", tenantID, result.Notified)
	}
}

// stopSDLCFirstResponders ends every responder and waits for them.
func (s *Server) stopSDLCFirstResponders() {
	if s.sdlcFirstResponders == nil {
		return
	}
	s.sdlcFirstResponders.stop()
	s.sdlcFirstResponders.wg.Wait()
	if s.sdlcFirstResponders.release != nil {
		s.sdlcFirstResponders.release()
	}
	s.sdlcFirstResponders = nil
}
