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

// Package nodepackage tests the node package (docs/SPEC.md, node-package,
// #3522): the real quicbaasd starts from one configuration file on an empty
// data directory, with no `quicbaasd init` and no seal credential, and serves
// with mTLS on the first start. Every test drives the node with the quicbaas
// CLI over REST, gRPC, QUIC, MCP and Unix.
//
// Run by `make integration-test-node-package`, which builds the binaries and
// sets QUICBAASD_BINARY (the release build), QUICBAASD_TPMSIM_BINARY (the same
// daemon with the in-process TPM simulator) and QUICBAAS_BINARY (the CLI).
package nodepackage

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/netport"
)

const (
	trustDomain = "nodepackage.test"

	// firstStartTimeout bounds a node's first start, the full boot after an
	// unseal included.
	firstStartTimeout = 3 * time.Minute
	retryInterval     = 500 * time.Millisecond
	cliTimeout        = 60 * time.Second
	stopTimeout       = 20 * time.Second

	// The secrets an operator types when unsealing a node over the API. They
	// are test values that live only in this process and the node's barrier.
	testPassphrase = "node-package-passphrase-0123456789"
	testSOPin      = "so-pin-24680"
	testUserPin    = "user-pin-13579"
)

// transports is every transport a node serves after the full boot.
var transports = []string{"rest", "grpc", "quic", "mcp", "unix"}

// node is one quicbaasd process started from one configuration file.
type node struct {
	dir     string // the node's root: config.yaml, the data dir, HOME
	dataDir string
	rest    int
	grpc    int
	mcp     int
	socket  string
	logPath string
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error
}

func requireGate(t *testing.T) {
	t.Helper()
	if os.Getenv("INTEGRATION_TEST") == "" {
		t.Skip("integration test: run it with `make integration-test-node-package`")
	}
}

func requireBinary(t *testing.T, env string) string {
	t.Helper()
	path := os.Getenv(env)
	if path == "" {
		t.Fatalf("$%s is not set: run the test with `make integration-test-node-package`", env)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("$%s=%s: %v", env, path, err)
	}
	return path
}

// startNode writes one configuration file into an empty directory and starts
// `quicbaasd start --config` on it. withVirtualTPM adds the TPM simulator
// block: the node then has a virtual TPM; without it the node has no TPM.
// No init runs and no seal credential reaches the node.
func startNode(t *testing.T, binary string, withVirtualTPM bool) *node {
	t.Helper()

	// The Unix socket path has a short length limit, so the node lives in a
	// short directory under /tmp rather than t.TempDir.
	dir, err := os.MkdirTemp("/tmp", "np-")
	if err != nil {
		t.Fatalf("make node dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	ports := netport.MustReserve(t, 3)
	n := &node{
		dir:     dir,
		dataDir: filepath.Join(dir, "data"),
		rest:    ports[0],
		grpc:    ports[1],
		mcp:     ports[2],
		socket:  filepath.Join(dir, "q.sock"),
		logPath: filepath.Join(dir, "quicbaasd.log"),
		done:    make(chan struct{}),
	}

	seal := "seal:\n  enabled: true\n  strategy: auto\n"
	if withVirtualTPM {
		seal += "  tpm2:\n    use_simulator: true\n    key_dir: " + filepath.Join(n.dataDir, "tpm") + "\n"
	}
	config := fmt.Sprintf(`server:
  host: 127.0.0.1
  rest:
    port: %d
  grpc:
    enabled: true
    port: %d
  unix:
    enabled: true
    socket: %s
  mcp:
    enabled: true
    port: %d
storage:
  backend: pebble
  data_dir: %s
%siam:
  spiffe_trust_domain: %s
discovery:
  enabled: false
logging:
  level: info
`, n.rest, n.grpc, n.socket, n.mcp, n.dataDir, seal, trustDomain)
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(config), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	logFile, err := os.Create(n.logPath) // #nosec G304 - path under the test's dir
	if err != nil {
		t.Fatalf("create log: %v", err)
	}
	n.cmd = exec.Command(binary, "start", "--config", cfgPath) // #nosec G204 - test-controlled
	n.cmd.Dir = dir
	n.cmd.Stdout = logFile
	n.cmd.Stderr = logFile
	// The node's environment carries no seal variable: only PATH and HOME.
	n.cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}
	n.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := n.cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start quicbaasd: %v", err)
	}
	go func() {
		n.waitErr = n.cmd.Wait()
		_ = logFile.Close()
		close(n.done)
	}()
	t.Cleanup(func() {
		n.stop()
		if t.Failed() {
			n.dumpLog(t)
		}
	})
	return n
}

func (n *node) stop() {
	select {
	case <-n.done:
		return
	default:
	}
	_ = n.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-n.done:
	case <-time.After(stopTimeout):
		_ = syscall.Kill(-n.cmd.Process.Pid, syscall.SIGKILL)
		<-n.done
	}
}

func (n *node) dumpLog(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile(n.logPath)
	if err != nil {
		t.Logf("read node log: %v", err)
		return
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > 80 {
		lines = lines[len(lines)-80:]
	}
	t.Logf("node log tail:\n%s", strings.Join(lines, "\n"))
}

func (n *node) caPath() string    { return filepath.Join(n.dataDir, "certs", "ca-chain.crt") }
func (n *node) adminCert() string { return filepath.Join(n.dataDir, "admin", "admin.crt") }
func (n *node) adminKey() string  { return filepath.Join(n.dataDir, "admin", "admin.key") }

func (n *node) address(transport string) string {
	switch transport {
	case "unix":
		return n.socket
	case "grpc":
		return fmt.Sprintf("127.0.0.1:%d", n.grpc)
	case "quic":
		// quicbaasd serves QUIC as REST over HTTP/3 on the REST port.
		return fmt.Sprintf("127.0.0.1:%d", n.rest)
	case "mcp":
		return fmt.Sprintf("https://127.0.0.1:%d", n.mcp)
	default:
		return fmt.Sprintf("https://127.0.0.1:%d", n.rest)
	}
}

// client is how the CLI presents itself: the HOME its session is cached
// under and the client certificate it offers (none when cert is empty).
type client struct {
	home string
	cert string
	key  string
}

func (n *node) admin() client { return client{home: n.dir, cert: n.adminCert(), key: n.adminKey()} }

// cli runs the quicbaas CLI against the node over transport, trusting only
// the node's own CA chain.
func (n *node) cli(t *testing.T, c client, transport string, args ...string) (string, error) {
	t.Helper()
	full := append([]string{"--transport", transport, "--address", n.address(transport), "--tls-ca", n.caPath()}, args...)
	if c.cert != "" {
		full = append(full, "--tls-cert", c.cert, "--tls-key", c.key)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, requireBinary(t, "QUICBAAS_BINARY"), full...) // #nosec G204 - test-controlled
	cmd.Env = append(os.Environ(), "HOME="+c.home)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// eventually retries fn until it succeeds, the node exits, or the first
// start deadline passes, and fails the test with fn's last output.
func (n *node) eventually(t *testing.T, what string, fn func() (string, error)) string {
	t.Helper()
	deadline := time.Now().Add(firstStartTimeout)
	var out string
	var err error
	for {
		select {
		case <-n.done:
			t.Fatalf("%s: quicbaasd exited: %v", what, n.waitErr)
		default:
		}
		out, err = fn()
		if err == nil {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s: %v\noutput:\n%s", what, firstStartTimeout, err, out)
		}
		time.Sleep(retryInterval)
	}
}

// waitForFile waits until path exists, failing fast when the node exits.
func (n *node) waitForFile(t *testing.T, path, what string) {
	t.Helper()
	n.eventually(t, what, func() (string, error) {
		_, err := os.Stat(path)
		return "", err
	})
}

// login logs the administrator in with the certificate first boot issued.
// Over MCP the login is made on REST: an MCP session needs a credential to
// begin with, so MCP cannot be where the credential is obtained.
func (n *node) login(t *testing.T, transport string) {
	t.Helper()
	over := transport
	if transport == "mcp" {
		over = "rest"
	}
	n.eventually(t, "admin mTLS login over "+over, func() (string, error) {
		return n.cli(t, n.admin(), over, "auth", "login", "--method", "mtls",
			"--client-cert", n.adminCert(), "--username", "admin")
	})
}

// roundTrip writes a value over transport and reads it back byte for byte.
func (n *node) roundTrip(t *testing.T, transport string) {
	t.Helper()
	key := "first-start-" + transport
	value := `{"transport":"` + transport + `"}`
	if out, err := n.cli(t, n.admin(), transport, "data", "put", "nodepackage", key, value); err != nil {
		t.Fatalf("data put over %s: %v\noutput:\n%s", transport, err, out)
	}
	out, err := n.cli(t, n.admin(), transport, "data", "get", "nodepackage", key, "--output", "json")
	if err != nil {
		t.Fatalf("data get over %s: %v\noutput:\n%s", transport, err, out)
	}
	// The value is JSON inside a JSON reply: it is printed escaped or as
	// bytes, so compare after stripping the escaping.
	if !strings.Contains(strings.ReplaceAll(out, `\"`, `"`), value) && !strings.Contains(out, base64Std(value)) {
		t.Fatalf("data get over %s did not return what was written.\nwrote %s\nread back:\n%s", transport, value, out)
	}
}

// serveEveryTransport proves the node serves with mTLS on every transport:
// the administrator logs in with its certificate and round-trips data.
func (n *node) serveEveryTransport(t *testing.T) {
	t.Helper()
	for _, transport := range transports {
		t.Run(transport, func(t *testing.T) {
			n.login(t, transport)
			n.roundTrip(t, transport)
		})
	}
}

// barrierState returns the barrier status the CLI prints over transport.
func (n *node) barrierState(t *testing.T, c client, transport string) string {
	t.Helper()
	return strings.ToLower(n.eventually(t, "barrier status over "+transport, func() (string, error) {
		if _, err := os.Stat(n.caPath()); err != nil {
			return "", err
		}
		return n.cli(t, c, transport, "barrier", "status")
	}))
}

// TestNodePackage_BinaryFirstStart: a node with a virtual TPM starts from one
// configuration file on an empty data directory and unseals with no person —
// no init, no passphrase, no unseal call — then serves with mTLS on every
// transport.
func TestNodePackage_BinaryFirstStart(t *testing.T) {
	requireGate(t)
	n := startNode(t, requireBinary(t, "QUICBAASD_TPMSIM_BINARY"), true)

	// First boot ran with no person: the administrator certificate it issues
	// only exists once the barrier is unsealed and the full boot has run.
	n.waitForFile(t, n.adminCert(), "first boot issues the admin certificate")

	n.login(t, "grpc")
	status := n.barrierState(t, n.admin(), "grpc")
	if !strings.Contains(status, "unsealed") {
		t.Fatalf("barrier is not unsealed after the first start:\n%s", status)
	}
	if !strings.Contains(status, "tpm2") {
		t.Fatalf("barrier is not sealed by the virtual TPM:\n%s", status)
	}

	n.serveEveryTransport(t)
}

// TestNodePackage_NoHardwareStartsSealed: a node with no TPM starts sealed —
// it serves only the barrier surface and issues no administrator — and
// serves on every transport after it is initialised and unsealed over the API.
func TestNodePackage_NoHardwareStartsSealed(t *testing.T) {
	requireGate(t)
	n := startNode(t, requireBinary(t, "QUICBAASD_BINARY"), false)
	anonymous := client{home: n.dir}

	status := n.barrierState(t, anonymous, "grpc")
	if !strings.Contains(status, "sealed") || strings.Contains(status, "unsealed") {
		t.Fatalf("a node with no TPM did not start sealed:\n%s", status)
	}
	if _, err := os.Stat(n.adminCert()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a sealed node ran first boot: admin certificate stat err=%v", err)
	}

	// Unseal over the API: the barrier is initialised (and so unsealed) by
	// an operator call, the only way a node with no TPM leaves the sealed
	// window.
	out, err := n.cli(t, anonymous, "grpc", "barrier", "init",
		"--barrier-strategy", "passphrase", "--passphrase", testPassphrase,
		"--so-pin", testSOPin, "--user-pin", testUserPin)
	if err != nil {
		t.Fatalf("barrier init over gRPC: %v\noutput:\n%s", err, out)
	}

	n.waitForFile(t, n.adminCert(), "first boot after the unseal issues the admin certificate")
	n.serveEveryTransport(t)
}

// TestNodePackage_RefusedWithoutClientCert: a first-started node refuses a
// caller with no client certificate, and one whose certificate its CA did not
// issue, on every transport — while the administrator's certificate is served.
func TestNodePackage_RefusedWithoutClientCert(t *testing.T) {
	requireGate(t)
	n := startNode(t, requireBinary(t, "QUICBAASD_TPMSIM_BINARY"), true)
	n.waitForFile(t, n.adminCert(), "first boot issues the admin certificate")

	foreignCert, foreignKey := writeForeignClientCert(t, t.TempDir())

	for _, transport := range transports {
		t.Run(transport, func(t *testing.T) {
			// The administrator is served: the refusals below are the node's
			// answer to the caller, not a broken command.
			n.login(t, transport)
			key := "refusal-" + transport
			value := `{"secret":"` + transport + `"}`
			if out, err := n.cli(t, n.admin(), transport, "data", "put", "nodepackage", key, value); err != nil {
				t.Fatalf("admin data put over %s: %v\noutput:\n%s", transport, err, out)
			}

			for _, caller := range []struct {
				name string
				c    client
			}{
				{name: "no client certificate", c: client{home: t.TempDir()}},
				{name: "a certificate from another CA", c: client{home: t.TempDir(), cert: foreignCert, key: foreignKey}},
			} {
				out, err := n.cli(t, caller.c, transport, "data", "get", "nodepackage", key, "--output", "json")
				if err == nil {
					t.Errorf("%s: data get over %s was served:\n%s", caller.name, transport, out)
				}
				if strings.Contains(strings.ReplaceAll(out, `\"`, `"`), value) || strings.Contains(out, base64Std(value)) {
					t.Errorf("%s: data get over %s returned the value:\n%s", caller.name, transport, out)
				}
				if transport == "mcp" {
					continue // MCP has no login of its own (see login)
				}
				out, err = n.cli(t, caller.c, transport, "auth", "login", "--method", "mtls",
					"--client-cert", caller.c.cert, "--username", "admin")
				if err == nil {
					t.Errorf("%s: mTLS login as admin over %s succeeded:\n%s", caller.name, transport, out)
				}
			}
		})
	}
}

// writeForeignClientCert writes a self-signed client certificate for "admin"
// that no node CA issued, and returns its certificate and key paths.
func writeForeignClientCert(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "admin"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPath := filepath.Join(dir, "foreign.crt")
	keyPath := filepath.Join(dir, "foreign.key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write certificate: %v", err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certPath, keyPath
}

func base64Std(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
