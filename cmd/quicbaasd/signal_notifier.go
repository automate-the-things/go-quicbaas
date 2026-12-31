//go:build quicbaas_signal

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

package main

import (
	"context"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge/firstresponder"
)

// The daemon is the composition root of the first responder's Signal channel:
// the Signal bridge and its libraries are linked here, never into pkg/server,
// which the QuicBaaS SDK links. The bridge is in a build only when it is asked
// for, so this file carries its build tag. A daemon built without the tag sets
// no opener: its first responder still sends over Slack, and pkg/server refuses
// a configuration that lists signal_recipients.
func init() {
	server.SetSDLCSignalNotifierOpener(openSignalNotifier)
}

// openSignalNotifier opens the first responder's Signal notifier from the
// account registered in cfg.
func openSignalNotifier(ctx context.Context, cfg config.SDLCFirstResponderSignal, authorizer qrdbsdk.Authorizer,
	roles server.SDLCRecipientRoleResolver, log interfaces.Logger) (server.SDLCSignalNotifier, error) {
	notifier, err := firstresponder.Open(ctx, cfg, authorizer, roles, log)
	if err != nil {
		return nil, err
	}
	return notifier, nil
}
