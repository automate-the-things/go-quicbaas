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
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
)

// TestDeletionGracePeriodBoundsAgree pins that the boot gate on
// iam.gdpr.deletion_grace_period_days accepts exactly what the GDPR manager
// accepts, so a configuration that passes validation cannot fail at startup.
func TestDeletionGracePeriodBoundsAgree(t *testing.T) {
	assert.Equal(t, iam.MaxGracePeriodDays, config.MaxDeletionGracePeriodDays)
}
