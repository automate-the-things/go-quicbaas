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

//go:build integration

package integration

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// schedulerOperatorEnrollTimeout bounds the first build of the operator's
// client, which provisions a tenant and enrols a user in it.
const schedulerOperatorEnrollTimeout = 2 * time.Minute

var (
	// schedulerOperatorMu guards schedulerOperatorHTTP.
	schedulerOperatorMu sync.Mutex

	// schedulerOperatorHTTP is the tenant operator's client, nil until the
	// first successful build.
	schedulerOperatorHTTP *http.Client
)

func init() {
	releaseSuiteTenants = helpers.ReleaseDataPlaneTenants
}

// schedulerOperatorClient returns an HTTP client whose requests carry the
// bearer of a tenant operator, the principal whose built-in Operator role
// holds the scheduler permissions. The first call enrols the operator, on a
// deadline of its own rather than the caller's. A failed build is not kept, so
// the next call tries again.
func schedulerOperatorClient(ctx context.Context) (*http.Client, error) {
	schedulerOperatorMu.Lock()
	defer schedulerOperatorMu.Unlock()
	if schedulerOperatorHTTP != nil {
		return schedulerOperatorHTTP, nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), schedulerOperatorEnrollTimeout)
	defer cancel()
	client, err := helpers.TenantOperatorHTTPClient(ctx, 10*time.Second)
	if err != nil {
		return nil, err
	}
	schedulerOperatorHTTP = client
	return client, nil
}

// requireSchedulerOperator enrols the tenant operator before a test starts its
// own, shorter deadline, and fails the test when the enrolment fails.
func requireSchedulerOperator(t *testing.T) {
	t.Helper()
	_, err := schedulerOperatorClient(context.Background())
	require.NoError(t, err, "enrol the scheduler tests' tenant operator")
}
