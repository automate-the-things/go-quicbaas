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

package helpers

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

// tenantSetupRetryWindow is how long tenant setup keeps retrying after a
// leader-loss error. The qrdb test cluster can lose its raft leader on a
// loaded runner, and a new leader is normally elected well inside this
// window. It is a var so the unit test can shrink it.
var tenantSetupRetryWindow = 90 * time.Second

// tenantSetupRetryPause is the wait between two tenant setup attempts. It is
// a var so the unit test can shrink it.
var tenantSetupRetryPause = 2 * time.Second

// leaderLossError reports whether err is what a tenant provision or delete
// returns while the qrdb test cluster has no leader (a leader change): a 503,
// a 401 or 500 that says "not leader", a 500 with the generic internal body,
// or a client timeout. Any other error is not a leader loss and must still
// fail the setup at once.
func leaderLossError(err error) bool {
	if err == nil {
		return false
	}
	var bad *AuthBadStatusError
	if errors.As(err, &bad) {
		switch bad.Status {
		case http.StatusServiceUnavailable:
			return true
		case http.StatusUnauthorized:
			return strings.Contains(bad.Body, "not leader")
		case http.StatusInternalServerError:
			return strings.Contains(bad.Body, "not leader") ||
				strings.Contains(bad.Body, "internal: the request could not be completed")
		}
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

// retryTenantSetup runs call and, while it fails with a leaderLossError,
// runs it again every tenantSetupRetryPause until tenantSetupRetryWindow has
// passed since the first call or ctx is done. A leader change on the test
// cluster makes tenant setup fail for a few seconds; this rides it out and
// logs one line per retry so a run shows how often it happened. Any other
// error is returned at once, and when the window or ctx ends the last error
// is returned unchanged.
func retryTenantSetup(ctx context.Context, op, tenantID string, call func() error) error {
	start := tenantSetupNow()
	err := call()
	for attempt := 1; err != nil && leaderLossError(err); attempt++ {
		remaining := tenantSetupRetryWindow - tenantSetupNow().Sub(start)
		if remaining <= 0 || ctx.Err() != nil {
			return err
		}
		pause := tenantSetupRetryPause
		if pause > remaining {
			pause = remaining
		}
		if tenantSetupSleep(ctx, pause) != nil {
			return err
		}
		// The pause can end the window: no call starts after it.
		if tenantSetupNow().Sub(start) >= tenantSetupRetryWindow {
			return err
		}
		log.Printf("tenant setup retry after leader loss: op=%s tenant=%s attempt=%d: %v", op, tenantID, attempt, err)
		err = call()
	}
	return err
}

// ProvisionTenant provisions tenantID the way an operator does and logs in
// as its admin. The system admin (systemBearer) calls
// POST /api/v1/tenants/{tenant_id}/provision in cert mode with a CSR whose
// key stays here; the server creates the tenant and its admin and signs the
// admin certificate. A PIV login with that certificate yields a bearer bound
// to tenantID, which is what every tenant-scoped route requires: a
// system-bound bearer may not act for another tenant.
//
// Setup runs in two phases, each retried by retryTenantSetup and each
// attempt under its own tenantSetupRequestTimeout, so a slow provision does
// not eat into the login's time. The provision phase retries an attempt that
// failed in the "provision" step with a leaderLossError; inside an attempt,
// retryUnavailable already retries a 503. Any other provision-phase error is
// returned at once. Once a provision succeeds the tenant exists and is never
// provisioned again: the login phase retries only the admin PIV login, with
// the certificate and key that provision returned, while it fails with a
// leaderLossError; any other login error is returned at once. A 409 is
// returned as is. The helper never deletes a tenant to retry, because qrdb
// retires a deleted tenant ID for good and the conflicting tenant may not be
// ours.
//
// A ctx without a deadline gets tenantProvisionRetryTimeout, so a persistent
// outage fails setup instead of hanging until the package timeout.
func ProvisionTenant(ctx context.Context, baseURL, tenantID, systemBearer string) (*ProvisionedTenant, error) {
	ctx, cancel := withDefaultDeadline(ctx, tenantProvisionRetryTimeout)
	defer cancel()
	var certPEM, keyPEM []byte
	var stepErr error
	err := retryTenantSetup(ctx, "provision", tenantID, func() error {
		actx, cancel := context.WithTimeout(ctx, tenantSetupRequestTimeout)
		defer cancel()
		var err error
		certPEM, keyPEM, err = provisionTenantOnce(actx, baseURL, tenantID, systemBearer)
		var perr *TenantProvisionError
		if err != nil && (!errors.As(err, &perr) || perr.Step != "provision") {
			stepErr = err
			return nil
		}
		return err
	})
	if stepErr != nil {
		return nil, stepErr
	}
	if err != nil {
		return nil, err
	}

	// The tenant exists now: only the login is retried, each attempt under
	// a fresh tenantSetupRequestTimeout, with the credentials kept.
	var bearer string
	err = retryTenantSetup(ctx, "admin PIV login", tenantID, func() error {
		actx, cancel := context.WithTimeout(ctx, tenantSetupRequestTimeout)
		defer cancel()
		var err error
		bearer, err = loginTenantAdminOnce(actx, baseURL, tenantID, certPEM, keyPEM)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &ProvisionedTenant{
		TenantID:     tenantID,
		AdminCertPEM: certPEM,
		AdminKeyPEM:  keyPEM,
		AdminBearer:  bearer,
	}, nil
}

// tenantSetupNow is the clock retryTenantSetup reads; tests replace it.
var tenantSetupNow = time.Now

// tenantSetupSleep pauses retryTenantSetup for d. It returns ctx.Err() when
// ctx ends first and nil when the pause is over; tests replace it.
var tenantSetupSleep = func(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// tenantSetupRequestTimeout bounds one tenant setup attempt: a provision
// attempt, an admin login attempt, or one delete request. An attempt
// that times out is retried like a leader loss while the caller's ctx is
// live; tests shrink it.
var tenantSetupRequestTimeout = 30 * time.Second

// tenantSetupBudget is the ctx timeout fixture callers give tenant setup:
// one system-admin login, then for each of the provision and admin login
// phases the retry window and one last attempt that starts at the window's
// end. Each phase's share is larger than the window plus one request
// timeout, so a timed-out attempt leaves the caller's ctx live for a retry.
func tenantSetupBudget() time.Duration {
	return 2*tenantSetupRetryWindow + 3*tenantSetupRequestTimeout
}

// tenantProvisionRetryTimeout bounds ProvisionTenant when the caller's ctx
// has no deadline of its own (AuthDataPlane passes context.Background()): it
// is the budget fixture callers give tenant setup. It is a var so a test can
// shorten it.
var tenantProvisionRetryTimeout = tenantSetupBudget()
