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

package iam

import (
	"errors"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// IsLeaderLoss reports whether err's chain holds a qrdb not-leader error,
// from the service layer or from the SDK transport. It matches by type only,
// never by error text, and does not consult the replay-unsafe marker: a
// caller deciding whether to retry checks IsReplayUnsafe as well.
func IsLeaderLoss(err error) bool {
	var transportErr *qrdbtransport.NotLeaderError
	if errors.As(err, &transportErr) {
		return true
	}
	var serviceErr *qrdbservice.NotLeaderError
	return errors.As(err, &serviceErr)
}
