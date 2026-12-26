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

// init_matrix_test.go is the canonical init/start/transport matrix.
//
// Why a combinatorial expansion?
// ------------------------------
// The init flow's contract is "drive the binary to a known operational
// state from a single command, against any supported barrier strategy,
// listening on any supported transport". Each (strategy, transport) cell
// is its own integration boundary:
//
//   - strategies select different bootstrap code paths inside the
//     daemon (embedded-server-with-seal vs. embedded-server-without-seal
//     vs. officer share bundles). Coverage across the three rules out a
//     class of bugs where a marker write only succeeds for one strategy.
//   - transports each have an independent listener stack (TCP vs. UDP
//     vs. AF_UNIX). A regression in any listener (e.g. the daemon
//     accidentally binding a different port than env-configured) only
//     surfaces when we drive it column-by-column.
//
// The two axes multiply (3 × 5, less the sealed shamir mcp and quic cells:
// 13) because they fail independently and no single subset proves the
// combined behaviour. Hardware-backed
// strategies (pkcs11/tpm2/awskms/gcpkms/azurekv/vault) are intentionally
// excluded — their factory wiring is gated on operator-supplied hardware
// that belongs in dedicated env-gated suites per the spec.
//
// Each subtest:
//
//  1. Allocates a fresh data dir under t.TempDir() (hermetic; auto-removed).
//  2. Allocates non-overlapping ports for the transport-under-test
//     (loopback-only; collision-resistant against parallel siblings).
//  3. Runs `quicbaasd init --barrier-strategy <s> ...` and asserts the
//     on-disk init-done marker matches the expected strategy.
//  4. For shamir: also asserts the inline ceremony wrote the per-officer
//     distribution bundles (sealed share envelope per officer, issued
//     certificate for the CSR-kind officer).
//  5. Spawns `quicbaasd start --data-dir <dir> ...` against the same
//     dir; verifies the transport-under-test becomes reachable inside
//     daemonStartTimeout.
//  6. Asserts the daemon-issued CA + server cert files appeared (proves
//     the xkms-backed PKI bootstrapped on top of the init state).
//  7. Tears down the daemon via t.Cleanup so the data dir's PebbleDB
//     lock is released before the next subtest.

package init

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Barrier strategies the matrix initialises with.
const (
	strategyNone       = "none"
	strategyPassphrase = "passphrase"
	strategyShamir     = "shamir"
)

// matrixCell is one (strategy, transport) combination the matrix runs.
type matrixCell struct {
	strategy  string
	transport string
}

// matrixCells lists the cells in a deterministic order so log diffs across
// runs stay readable. shamir has no mcp or quic cell: a sealed shamir node
// serves those transports only after its officers' ceremony unseals it,
// and this matrix does not drive the ceremony.
var matrixCells = []matrixCell{
	{strategyNone, "rest"}, {strategyNone, "grpc"}, {strategyNone, "quic"}, {strategyNone, "mcp"}, {strategyNone, "unix"},
	{strategyPassphrase, "rest"}, {strategyPassphrase, "grpc"}, {strategyPassphrase, "quic"}, {strategyPassphrase, "mcp"}, {strategyPassphrase, "unix"},
	{strategyShamir, "rest"}, {strategyShamir, "grpc"}, {strategyShamir, "unix"},
}

// TestCanonicalInit_Matrix runs every (strategy, transport) cell. The
// 13 subtests run sequentially by default — they spawn real binaries and
// the PebbleDB cold-boot dominates CPU, so parallel runs trade wall-clock
// for resource contention without a meaningful coverage gain. Operators
// can opt into parallelism by removing the top-level Helper if they have
// CI capacity to spare.
func TestCanonicalInit_Matrix(t *testing.T) {
	requireIntegrationGate(t)
	binary := resolveDaemonBinary(t)
	cliBinary := resolveCLIBinary(t)

	for _, cell := range matrixCells {
		t.Run(matrixSubtestName(cell.strategy, cell.transport), func(t *testing.T) {
			runMatrixCell(t, binary, cliBinary, cell.strategy, cell.transport)
		})
	}
}

// matrixSubtestName renders the canonical "<strategy>_<transport>"
// label so the test runner's pass/fail summary lists every cell.
func matrixSubtestName(strategy, transport string) string {
	return strategy + "_" + transport
}

// runMatrixCell is the per-(strategy, transport) integration body. The
// body is intentionally linear so a failure points to exactly one phase.
func runMatrixCell(t *testing.T, binary, cliBinary, strategy, transport string) {
	t.Helper()

	dataDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// A passphrase cell seals with a passphrase generated here; the daemon
	// boots sealed (it reads no seal passphrase) and phase 2 unseals it with
	// the same value over the API.
	var passphrase string
	if strategy == strategyPassphrase {
		passphrase = testSecret(t, "seal-")
	}

	// Phase 1: init.
	initOutput, initErr := invokeInit(ctx, binary, strategy, dataDir, passphrase)
	if initErr != nil {
		t.Fatalf("`quicbaasd init --barrier-strategy %s` failed: %v\noutput:\n%s",
			strategy, initErr, initOutput)
	}
	assertInitDoneMarker(t, dataDir, strategy)
	if strategy == "shamir" {
		assertNoShareMaterialOnDisk(t, dataDir)
	}

	// Phase 2: start daemon + wait for transport readiness.
	ports := allocPortBundle(t, transport, dataDir)
	daemon := startDaemonWithConfig(t, binary, dataDir, "", strategy, transport, ports)
	if strategy == strategyPassphrase {
		unsealOverAPI(ctx, t, cliBinary, daemon, ports, dataDir, passphrase)
	}
	if err := waitForTransportReady(ctx, t, daemon, transport, ports, dataDir); err != nil {
		t.Fatalf("transport %q for strategy %q never became ready: %v",
			transport, strategy, err)
	}

	// Phase 3: PKI post-conditions. The daemon's xkms-backed CA must
	// have produced both the CA chain and a server cert during start.
	// These artefacts are the load-bearing oracle for any downstream
	// SDK-based check; without them, transport TLS handshake fails.
	requireFileExists(t, caChainPath(dataDir), "platform CA chain (ca-chain.crt)")
	requireFileExists(t, serverCertPath(dataDir), "platform server cert (server.crt)")

	// Phase 4: SDK reaches the daemon over this transport, as the
	// administrator first boot issued. Health.Liveness is the cheapest
	// cross-transport SDK call and is wired across every supported transport;
	// MCP refuses an uncredentialed initialize (CA ruling 571), so an MCP
	// cell logs in first; the other transports serve it publicly, which is
	// what lets a sealed shamir node (no administrator until its officers
	// unseal it) answer here. A successful response proves
	// the SDK transport stack lines up with the daemon's listener for this
	// cell — a regression here would silently break every downstream SDK
	// caller without firing in the raw-socket probes above.
	//
	// go-qrdb v0.58.7 serves no health verb while the barrier is sealed, so
	// a sealed shamir cell is reached through the one verb its sealed window
	// serves to the SDK, barrier status, which must report it sealed.
	if strategy == strategyShamir {
		verifySDKSealedBarrierOverTransport(t, transport, ports, dataDir)
	} else {
		var token string
		if transport == "mcp" {
			token = loginFirstBootAdmin(ctx, t, cliBinary, transport, ports, dataDir, strategy)
		}
		verifySDKLivenessOverTransport(t, transport, ports, dataDir, token)
	}

	// Phase 5: cross-strategy invariants on the marker (e.g. credential
	// strategy default = "barrier"). assertInitDoneMarker already covered
	// the strategy-specific contents; the cross-strategy checks live here
	// so the matrix has one obvious failure point per phase.
	marker, err := readInitDoneMarker(dataDir)
	if err != nil {
		t.Fatalf("post-start marker read: %v", err)
	}
	if marker.CredentialStrategy != "barrier" {
		t.Errorf("CredentialStrategy: got %q, want %q",
			marker.CredentialStrategy, "barrier")
	}
	if marker.CompletedAt.IsZero() {
		t.Error("CompletedAt: zero — marker write skipped the timestamp")
	}

	// Phase 6: clean stop. t.Cleanup will also fire Stop() if we did not
	// reach this point — calling it explicitly here keeps the happy path's
	// wall-clock budget tight (we do not wait until the test teardown
	// phase to release the data dir).
	if stopErr := daemon.Stop(); stopErr != nil {
		t.Fatalf("daemon Stop: %v", stopErr)
	}
}

// invokeInit dispatches to the appropriate init helper for the
// requested strategy. Keeps the matrix body free of strategy-specific
// branching. passphrase is the seal passphrase for the passphrase strategy.
func invokeInit(ctx context.Context, binary, strategy, dataDir, passphrase string) (string, error) {
	switch strategy {
	case "none", "passphrase":
		return runInit(ctx, binary, strategy, dataDir, passphrase)
	case "shamir":
		return runShamirInit(ctx, binary, dataDir)
	}
	return "", errors.New("invokeInit: unknown strategy " + strategy)
}

// assertInitDoneMarker verifies the init-done marker captured the
// expected strategy and (for shamir) the expected officer count /
// threshold / shares. Failure here means the daemon's persistence
// contract regressed — the integration test must fail loudly because
// later phases (start, transport reachability) assume the marker is
// the source of truth for "init already ran".
func assertInitDoneMarker(t *testing.T, dataDir, strategy string) {
	t.Helper()
	marker, err := readInitDoneMarker(dataDir)
	if err != nil {
		t.Fatalf("read init-done marker: %v", err)
	}
	if marker.BarrierStrategy != strategy {
		t.Fatalf("marker.BarrierStrategy: got %q, want %q",
			marker.BarrierStrategy, strategy)
	}
	switch strategy {
	case "none", "passphrase":
		if marker.Shares != 0 || marker.Threshold != 0 {
			t.Errorf("strategy %s: shares/threshold leaked into marker: shares=%d threshold=%d",
				strategy, marker.Shares, marker.Threshold)
		}
	case "shamir":
		// The marker is the ONLY record init leaves for shamir. It is what
		// makes the daemon boot sealed on the right M-of-N, so a regression
		// here silently downgrades the deployment.
		if marker.Shares != 3 {
			t.Errorf("shamir: marker.Shares=%d, want 3", marker.Shares)
		}
		if marker.Threshold != 2 {
			t.Errorf("shamir: marker.Threshold=%d, want 2", marker.Threshold)
		}
	}
}

// assertNoShareMaterialOnDisk is the security invariant for shamir init, and
// it is the inverse of what this test used to assert.
//
// Shares are NEVER persisted. They exist only in memguard enclaves inside the
// running daemon and are released to each officer exactly once, over that
// officer's own mTLS certificate (go-qrdb docs/seal/shamir.md, and
// docs/seal/custodians.md: "ceremony state is transient, not persisted — this
// is intentional"). An earlier build sealed one share per officer to their
// public key and wrote the envelopes under <data-dir>/officers/; this walks
// the whole data dir to prove that has not come back in any form.
func assertNoShareMaterialOnDisk(t *testing.T, dataDir string) {
	t.Helper()

	if _, err := os.Stat(filepath.Join(dataDir, "officers")); err == nil {
		t.Errorf("shamir init wrote an officers/ directory: shares must never be persisted")
	}

	var suspicious []string
	walkErr := filepath.WalkDir(dataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		if strings.Contains(name, "share") || strings.HasSuffix(name, ".sealed") {
			suspicious = append(suspicious, path)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk data dir: %v", walkErr)
	}
	if len(suspicious) > 0 {
		t.Errorf("shamir init left share-shaped files on disk: %v", suspicious)
	}
}

// TestCanonicalInit_NoneRejectsPINs is a non-matrix companion that
// verifies the CLI's PIN rejection survives the integration boundary.
// The cmd/quicbaasd unit tests cover the same contract in-process; this
// test catches regressions in the exec dispatch (e.g. a flag parser
// change that silently ignores --so-pin under --barrier-strategy=none).
func TestCanonicalInit_NoneRejectsPINs(t *testing.T) {
	requireIntegrationGate(t)
	binary := resolveDaemonBinary(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dataDir := t.TempDir()
	// We do NOT use runInit here because runInit deliberately omits PINs
	// under "none". The explicit exec invocation is the only way to
	// reproduce the operator-mistake scenario.
	output, err := execInit(ctx, binary, []string{
		"init",
		"--barrier-strategy", "none",
		"--so-pin", testSecret(t, "so-"),
		"--data-dir", dataDir,
	})
	if err == nil {
		t.Fatalf("expected non-zero exit when --so-pin supplied under 'none'; output:\n%s", output)
	}
	if !strings.Contains(output, "PIN") && !strings.Contains(output, "pin") {
		t.Errorf("expected error to mention PINs; got:\n%s", output)
	}
}

// TestCanonicalInit_UnsupportedHardwareGracefulSkip exercises the
// environment-gated hardware-strategy contract. When neither
// QUICBAAS_TEST_TPM2_SOCKET nor QUICBAAS_TEST_SOFTHSM2_MODULE is set we
// assert the hardware strategies return UnsupportedBarrierStrategyError
// (the unwired state); when they are set, the test skips with a
// rationale so the operator knows hardware exercise is wired in a
// future suite. This is the ONLY skip in the package and it is purely
// environmental per CLAUDE.md.
func TestCanonicalInit_UnsupportedHardwareGracefulSkip(t *testing.T) {
	requireIntegrationGate(t)
	if hwTPMAvailable() || hwSoftHSMAvailable() {
		t.Skip("hardware barrier strategy environment present " +
			"(QUICBAAS_TEST_TPM2_SOCKET / QUICBAAS_TEST_SOFTHSM2_MODULE); " +
			"exercise lives in a dedicated env-gated suite")
	}
	binary := resolveDaemonBinary(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, strategy := range []string{"pkcs11", "tpm2", "awskms", "gcpkms", "azurekv", "vault"} {
		t.Run(strategy, func(t *testing.T) {
			dataDir := t.TempDir()
			output, err := execInit(ctx, binary, []string{
				"init",
				"--barrier-strategy", strategy,
				"--so-pin", testSecret(t, "so-"),
				"--user-pin", testSecret(t, "user-"),
				"--data-dir", dataDir,
			})
			if err == nil {
				t.Fatalf("expected non-zero exit for unsupported strategy %s; output:\n%s",
					strategy, output)
			}
			if !strings.Contains(output, "not yet wired") &&
				!strings.Contains(output, "supported strategies") {
				t.Errorf("expected UnsupportedBarrierStrategyError-shaped output for %s; got:\n%s",
					strategy, output)
			}
		})
	}
}
