// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration

// barrier_seal_test.go covers the runtime unseal, unseal-shares and seal verbs
// against a per-test daemon; its helpers and fixtures are in barrier_test.go.

package cli

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Tests: unseal round-trip (per-test daemon)
// =============================================================================

// TestBarrierUnseal_RoundTrip exercises the runtime unseal/seal cycle
// end-to-end across every transport against a SERVER-INITIALISED software
// daemon. The daemon is `quicbaasd init`-ed with the secret and comes up
// SEALED; the client then drives unseal -> seal -> unseal with the
// already-known secret. The cycle proves the SDK's BarrierClient wiring on
// each transport for the load-bearing runtime mutation verbs. The client
// never performs `barrier init` over the network — only the server inits.
func TestBarrierUnseal_RoundTrip(t *testing.T) {
	const secret = "round-trip-secret"
	opts := barrierDaemonOptions{Strategy: "passphrase", Secret: secret}
	runForBarrierTransports(t, "RoundTrip", opts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
		// 1. Daemon came up SEALED after server-init. Unseal with the
		//    operator's known secret.
		runner.RunAndAssert(BarrierUnsealCommand(secret))
		unsealed := false
		assertBarrierStatus(t, runner, &unsealed, "passphrase")

		// 2. Seal (non-interactive).
		runner.RunAndAssert(BarrierSealAssumeYesCommand())
		sealed := true
		assertBarrierStatus(t, runner, &sealed, "passphrase")

		// 3. Unseal again with the original passphrase.
		runner.RunAndAssert(BarrierUnsealCommand(secret))
		unsealedAgain := false
		assertBarrierStatus(t, runner, &unsealedAgain, "passphrase")
	})
}

// TestBarrierUnsealShares exercises the runtime `barrier unseal-shares`
// share-submission wiring (repeatable --share, --shares-file, --shares-file
// -) across every transport and every input mode.
//
// CONFIRMED-MODEL NOTE — the Shamir HAPPY PATH is intentionally not driven
// here. Per the locked architecture, a Shamir barrier is brought up by the
// M-of-N CEREMONY, not by a network `barrier init-shamir` verb. A
// `quicbaasd init --barrier-strategy shamir` only writes
// pending_ceremony.json and defers first-boot to the ceremony; it does NOT
// provision a usable barrier or bring the listeners up, so a Shamir daemon
// cannot reach readiness for this suite without completing the ceremony.
// Bypassing the ceremony to force a green here is explicitly forbidden.
//
// What this test DOES guarantee is that every transport correctly forwards
// the share inputs and decodes the daemon's BarrierUnsealWithShares
// response envelope: we submit shares to a SERVER-INITIALISED software
// daemon (where Shamir is not configured) and assert each transport
// surfaces the canonical "shamir not configured" error rather than a CLI
// crash or a malformed-envelope decode failure. A regression in any
// transport's unseal-shares wiring (flags vs file vs stdin, request
// marshalling, or response decoding) therefore still fails in exactly one
// matrix cell. The end-to-end Shamir unseal is covered once the ceremony
// path is exercised by the dedicated ceremony suite.
func TestBarrierUnsealShares(t *testing.T) {
	const shamirNotConfigured = "shamir not configured"
	// Representative non-secret share blobs; the daemon rejects them before
	// any cryptographic check because Shamir is not configured, so their
	// exact contents are irrelevant — only the transport plumbing matters.
	shares := []string{"share-alpha", "share-bravo"}
	scenarios := []struct {
		name string
		mode string // "flags" | "file" | "stdin"
	}{
		{"flags", "flags"},
		{"file", "file"},
		{"stdin", "stdin"},
	}
	opts := barrierDaemonOptions{Strategy: "passphrase", Secret: "unseal-shares-secret"}
	for _, sc := range scenarios {
		sc := sc
		t.Run(sc.name, func(t *testing.T) {
			runForBarrierTransports(t, sc.name, opts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
				var stdout, stderr string
				var err error
				switch sc.mode {
				case "flags":
					stdout, stderr, err = runner.Run(BarrierUnsealSharesFlagsCommand(shares))
				case "file":
					path := writeBarrierSharesFile(t, t.TempDir(), shares)
					stdout, stderr, err = runner.Run(BarrierUnsealSharesFileCommand(path))
				case "stdin":
					stdout, stderr, err = runBarrierCommandWithStdin(
						t, runner, BarrierUnsealSharesStdinCommand(),
						strings.Join(shares, "\n")+"\n",
					)
				}
				// The verb must reach the daemon and be REJECTED — proving the
				// per-transport request marshalling + response decoding is
				// wired. A software barrier has no Shamir config, so the
				// daemon rejects the share submission. Most transports
				// surface the canonical "shamir not configured" string; the
				// MCP transport wraps daemon errors in a generic envelope
				// that names the invoked tool (qrdb_barrier_shamir_unseal
				// _shares) rather than the inner message, so we accept
				// either marker. Both prove the share inputs reached the
				// BarrierUnsealWithShares handler — a CLI crash or a missing
				// dispatch would fail one marker AND the error check.
				combined := stdout + stderr
				require.Errorf(t, err,
					"unseal-shares against a software daemon must be rejected: stdout=%s stderr=%s",
					stdout, stderr)
				rejected := strings.Contains(combined, shamirNotConfigured) ||
					strings.Contains(combined, "qrdb_barrier_shamir_unseal_shares")
				assert.Truef(t, rejected,
					"unseal-shares must surface a daemon-side rejection that proves the verb dispatched: stdout=%s stderr=%s",
					stdout, stderr)
			})
		})
	}
}

// TestBarrierUnsealShares_MutualExclusion asserts the validation rules
// for the --share / --shares-file pair.
func TestBarrierUnsealShares_MutualExclusion(t *testing.T) {
	t.Run("both_inputs", func(t *testing.T) {
		runForBarrierTransports(t, "both_inputs", barrierValidationDaemonOpts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
			stdout, stderr, err := runner.Run(BarrierUnsealSharesBothInputsCommand())
			require.Errorf(t, err, "unseal-shares with both inputs must fail")
			assert.Containsf(t, stdout+stderr, "exactly one of",
				"canonical mutual-exclusion error missing: %s", stdout+stderr)
		})
	})
	t.Run("no_inputs", func(t *testing.T) {
		runForBarrierTransports(t, "no_inputs", barrierValidationDaemonOpts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
			stdout, stderr, err := runner.Run(BarrierUnsealSharesNoInputsCommand())
			require.Errorf(t, err, "unseal-shares with no inputs must fail")
			assert.Containsf(t, stdout+stderr, "is required",
				"canonical required-input error missing: %s", stdout+stderr)
		})
	})
}

// TestBarrierUnseal_MissingSecret asserts the unseal verb rejects an
// empty --secret.
func TestBarrierUnseal_MissingSecret(t *testing.T) {
	runForBarrierTransports(t, "MissingSecret", barrierValidationDaemonOpts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
		stdout, stderr, err := runner.Run(BarrierUnsealMissingSecretCommand())
		require.Errorf(t, err, "barrier unseal without --secret must fail")
		assert.Containsf(t, stdout+stderr, "--passphrase is required",
			"canonical error missing: %s", stdout+stderr)
	})
}

// =============================================================================
// Tests: seal confirmation path (per-test daemon)
// =============================================================================

// TestBarrierSeal_RequiresConfirmation contrasts the -y bypass path
// against the interactive prompt. The interactive path reads "yes\n" /
// "no\n" from stdin via runBarrierCommandWithStdin.
func TestBarrierSeal_RequiresConfirmation(t *testing.T) {
	const secret = "seal-confirm-secret"
	opts := barrierDaemonOptions{Strategy: "passphrase", Secret: secret}
	t.Run("assume_yes", func(t *testing.T) {
		runForBarrierTransports(t, "assume_yes", opts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
			runner.RunAndAssert(BarrierUnsealCommand(secret))
			runner.RunAndAssert(BarrierSealAssumeYesCommand())
			sealed := true
			assertBarrierStatus(t, runner, &sealed, "passphrase")
		})
	})
	t.Run("interactive_yes", func(t *testing.T) {
		runForBarrierTransports(t, "interactive_yes", opts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
			runner.RunAndAssert(BarrierUnsealCommand(secret))
			out, errStr, runErr := runBarrierCommandWithStdin(
				t, runner, BarrierSealCommand(), "yes\n",
			)
			require.NoErrorf(t, runErr, "interactive seal (yes): stdout=%s stderr=%s", out, errStr)
			sealed := true
			assertBarrierStatus(t, runner, &sealed, "passphrase")
		})
	})
	t.Run("interactive_no", func(t *testing.T) {
		runForBarrierTransports(t, "interactive_no", opts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
			runner.RunAndAssert(BarrierUnsealCommand(secret))
			out, errStr, runErr := runBarrierCommandWithStdin(
				t, runner, BarrierSealCancelCommand(), "no\n",
			)
			require.NoErrorf(t, runErr, "interactive seal (no): stdout=%s stderr=%s", out, errStr)
			assert.Containsf(t, out, "Seal cancelled",
				"cancel path must print 'Seal cancelled': %s", out)
			// Barrier must still be unsealed because the seal was cancelled.
			unsealed := false
			assertBarrierStatus(t, runner, &unsealed, "passphrase")
		})
	})
}

// TestBarrierSeal_SORequired exercises the --so-pin pass-through. The
// per-test daemon provisions defaultBarrierSOPin at init and verifies the
// SO PIN before it seals: a wrong PIN on --so-pin is refused and leaves the
// barrier unsealed, and the provisioned PIN on --so-pin seals it.
func TestBarrierSeal_SORequired(t *testing.T) {
	const secret = "so-pin-secret"
	opts := barrierDaemonOptions{Strategy: "passphrase", Secret: secret}
	runForBarrierTransports(t, "SOPin", opts, func(t *testing.T, _ *barrierDaemon, runner *TestRunner) {
		runner.RunAndAssert(BarrierUnsealCommand(secret))
		// A PIN the daemon did not provision is refused; the barrier
		// stays unsealed.
		runner.RunAndAssert(BarrierSealWithWrongSOPinCommand("SO-PIN-XYZ"))
		unsealed := false
		assertBarrierStatus(t, runner, &unsealed, "passphrase")
		// The provisioned PIN on --so-pin seals.
		runner.RunAndAssert(BarrierSealWithSOPinCommand(defaultBarrierSOPin))
		sealed := true
		assertBarrierStatus(t, runner, &sealed, "passphrase")
	})
}
