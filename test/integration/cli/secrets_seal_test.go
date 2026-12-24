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

package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	stderrors "errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	quicli "github.com/jeremyhahn/go-quicbaas/pkg/cli"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// secretsSealRemedy is the setting the seal refusal names on every transport.
const secretsSealRemedy = "seal.enabled"

func secretsPutCommand(path, value string, env []string) CommandDef {
	return CommandDef{
		Name:    "secrets put",
		Args:    []string{"secrets", "put", path, "--data", "value=" + value},
		Timeout: 30 * time.Second,
		Env:     env,
	}
}

func secretsGetCommand(path string, env []string) CommandDef {
	return CommandDef{
		Name:    "secrets get",
		Args:    []string{"secrets", "get", path},
		Timeout: 30 * time.Second,
		Env:     env,
	}
}

// selfregAdminHome logs the system admin in to test-selfreg over PIV and
// returns a HOME whose token file carries that session, as
// systemAdminSessionEnv does for the sealed nodes.
func selfregAdminHome(t *testing.T, baseURL string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	bearer, expiresAt, err := helpers.AuthPIVSession(ctx, baseURL, "", "", "")
	require.NoError(t, err, "system admin PIV login against %s", baseURL)

	home := t.TempDir()
	tokenPath := filepath.Join(home, ".quicbaas", "token")
	require.NoError(t, quicli.SaveToken(tokenPath, &quicli.TokenData{AccessToken: bearer, ExpiresAt: expiresAt, TokenType: "Bearer"}))
	return home
}

// unsealedNodeTransport is one transport of test-selfreg, the node that runs
// secrets without a seal, and its address.
type unsealedNodeTransport struct {
	transport Transport
	address   string
}

// unsealedNodeRESTURL is the REST URL of test-selfreg.
func unsealedNodeRESTURL() string {
	return getEnvOrDefault("QUICBAAS_SELFREG_URL", "https://test-selfreg:8080")
}

// unsealedNodeTransports lists test-selfreg's address on every transport.
func unsealedNodeTransports() []unsealedNodeTransport {
	return []unsealedNodeTransport{
		{TransportGRPC, getEnvOrDefault("QUICBAAS_SELFREG_GRPC", "test-selfreg:50051")},
		{TransportREST, unsealedNodeRESTURL()},
		{TransportQUIC, getEnvOrDefault("QUICBAAS_SELFREG_QUIC", "test-selfreg:8080")},
		{TransportUnix, getEnvOrDefault("QUICBAAS_SELFREG_UNIX", "/var/run/quicbaas/selfreg.sock")},
		{TransportMCP, getEnvOrDefault("QUICBAAS_SELFREG_MCP", "https://test-selfreg:8888/mcp")},
	}
}

// TestSecretsRefusedWithoutSeal drives the CLI against test-selfreg, which
// runs secrets without a seal, on every transport: a put and a get each fail
// with the message naming the setting to change. The status each transport
// answers (412, FailedPrecondition, the MCP precondition code) is pinned by
// the transport unit tests; here the CLI shows the remedy to the operator.
func TestSecretsRefusedWithoutSeal(t *testing.T) {
	home := selfregAdminHome(t, unsealedNodeRESTURL())
	env := []string{"HOME=" + home}

	for _, tc := range unsealedNodeTransports() {
		t.Run(string(tc.transport), func(t *testing.T) {
			r := NewTestRunner(t, tc.transport, tc.address)
			path := UniqueKey("seal-refused")

			stdout, stderr, err := r.Run(secretsPutCommand(path, "refused-"+UniqueKey("v"), env))
			require.Error(t, err, "[%s] secrets put on an unsealed node must fail; stdout=%q stderr=%q", tc.transport, stdout, stderr)
			require.Contains(t, stdout+stderr, secretsSealRemedy, "[%s] secrets put refusal must name the remedy", tc.transport)

			stdout, stderr, err = r.Run(secretsGetCommand(path, env))
			require.Error(t, err, "[%s] secrets get on an unsealed node must fail; stdout=%q stderr=%q", tc.transport, stdout, stderr)
			require.Contains(t, stdout+stderr, secretsSealRemedy, "[%s] secrets get refusal must name the remedy", tc.transport)
		})
	}
}

// TestSecretsSealedNotPlaintextOnDisk writes a secret through the CLI to the
// sealed test-node1, reads it back, and proves no file in the node's data
// directory holds the secret's bytes in the clear or base64-encoded.
func TestSecretsSealedNotPlaintextOnDisk(t *testing.T) {
	dataDir := getEnvOrDefault("QUICBAAS_NODE1_DATA_DIR", "/node-data/node1")

	RunForTransports(t, "SecretsSealedAtRest", []Transport{TransportREST, TransportQUIC, TransportMCP, TransportUnix}, func(t *testing.T, runner *TestRunner) {
		path := UniqueKey("seal-at-rest")
		canary := "plaintext-canary-" + UniqueKey("v")

		stdout, stderr, err := runner.Run(secretsPutCommand(path, canary, nil))
		require.NoError(t, err, "secrets put on a sealed node: stdout=%q stderr=%q", stdout, stderr)

		stdout, stderr, err = runner.Run(secretsGetCommand(path, nil))
		require.NoError(t, err, "secrets get on a sealed node: stdout=%q stderr=%q", stdout, stderr)
		require.Contains(t, stdout, canary, "secrets get must return the stored value")

		needles := [][]byte{
			[]byte(canary),
			[]byte(base64.StdEncoding.EncodeToString([]byte(canary))),
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			files, hit := scanForPlaintext(t, dataDir, needles)
			require.NotZero(t, files, "data directory %s holds no files", dataDir)
			require.Empty(t, hit, "secret bytes found in the clear in %s", hit)
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(5 * time.Second)
		}
	})
}

// scanForPlaintext walks dir and returns the number of regular files read and
// the first file that contains any needle. A file removed between the listing
// and the read (a compaction) is passed over; any other error fails the test.
func scanForPlaintext(t *testing.T, dir string, needles [][]byte) (int, string) {
	t.Helper()
	files := 0
	hit := ""
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if stderrors.Is(walkErr, fs.ErrNotExist) && p != dir {
				return nil
			}
			return walkErr
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			if stderrors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		files++
		for _, n := range needles {
			if bytes.Contains(data, n) {
				hit = strings.TrimPrefix(p, dir)
				return fs.SkipAll
			}
		}
		return nil
	})
	require.NoError(t, err, "reading data directory %s", dir)
	return files, hit
}
