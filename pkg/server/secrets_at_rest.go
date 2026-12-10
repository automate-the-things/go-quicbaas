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
	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// secretsAtRestEncrypted reports whether the node's barrier encrypts stored secrets, resolved the way buildQRDBConfig resolves the seal: seal.enabled, or a strategy taken from the init marker, with a strategy other than none.
func secretsAtRestEncrypted(cfg *config.Config) (bool, error) {
	enabled := cfg.Seal.Enabled
	strategy := qrdbsdk.StrategyID(cfg.Seal.Strategy)
	if strategy == "" {
		strategy = qrdbsdk.StrategyPassphrase
	}
	resolved, _, _, fromMarker, err := resolveBarrierStrategy(cfg, cfg.Seal.StrategyExplicit)
	if err != nil {
		return false, err
	}
	if resolved != "" {
		strategy = resolved
		if fromMarker && resolved != qrdbsdk.StrategyNone {
			enabled = true
		}
	}
	return enabled && strategy != qrdbsdk.StrategyNone, nil
}
