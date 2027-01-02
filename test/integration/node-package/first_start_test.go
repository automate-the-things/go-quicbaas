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
// The image tests (image_test.go) also need a docker engine with buildx, and
// the module tests (module_docker_test.go) the tofu program.
// The integration stack's test runner also runs these tests, with the
// binaries test/integration/Dockerfile builds into its image.
package nodepackage

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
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

// node is one quicbaasd started from one configuration file: a process of
// this host, or the container of the released image (see startImageNode).
type node struct {
	// container is the name of the node's container. When it is set, every path
	// below is a path in the container and the CLI runs there too.
	container string

	dir     string // the node's root: config.yaml, the data dir, HOME
	dataDir string
	ca      string // the CA the CLI trusts; empty: the chain of the node's own CA
	rest    int
	grpc    int
	mcp     int
	socket  string
	logPath string
	binary  string
	cfgPath string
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

	n.binary = binary
	n.cfgPath = cfgPath
	n.launch(t)
	t.Cleanup(func() {
		n.stop()
		if t.Failed() {
			n.dumpLog(t)
		}
	})
	return n
}

// launch starts `quicbaasd start --config` on the node's configuration file,
// appending to its log.
func (n *node) launch(t *testing.T) {
	t.Helper()
	logFile, err := os.OpenFile(n.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) // #nosec G304 - path under the test's dir
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	n.done = make(chan struct{})
	n.waitErr = nil
	n.cmd = exec.Command(n.binary, "start", "--config", n.cfgPath) // #nosec G204 - test-controlled
	n.cmd.Dir = n.dir
	n.cmd.Stdout = logFile
	n.cmd.Stderr = logFile
	// The node's environment carries no seal variable: only PATH and HOME.
	n.cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + n.dir}
	n.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := n.cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start quicbaasd: %v", err)
	}
	done := n.done
	cmd := n.cmd
	go func() {
		n.waitErr = cmd.Wait()
		_ = logFile.Close()
		close(done)
	}()
}

// restart stops the node and starts it again over the same data directory.
func (n *node) restart(t *testing.T) {
	t.Helper()
	n.stop()
	n.launch(t)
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

func (n *node) caPath() string {
	if n.ca != "" {
		return n.ca
	}
	return filepath.Join(n.dataDir, "certs", "ca-chain.crt")
}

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
// the CA at caPath.
func (n *node) cli(t *testing.T, c client, transport string, args ...string) (string, error) {
	t.Helper()
	full := append([]string{"--transport", transport, "--address", n.address(transport), "--tls-ca", n.caPath()}, args...)
	if c.cert != "" {
		full = append(full, "--tls-cert", c.cert, "--tls-key", c.key)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliTimeout)
	defer cancel()
	var cmd *exec.Cmd
	if n.container != "" {
		// The CLI the image carries, in the node's own container.
		full = append([]string{"exec", "--env", "HOME=" + c.home, n.container, "quicbaas"}, full...)
		cmd = exec.CommandContext(ctx, "docker", full...) // #nosec G204 - test-controlled
	} else {
		cmd = exec.CommandContext(ctx, requireBinary(t, "QUICBAAS_BINARY"), full...) // #nosec G204 - test-controlled
		cmd.Env = append(os.Environ(), "HOME="+c.home)
	}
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

// stat reports whether path exists where the node runs.
func (n *node) stat(path string) error {
	if n.container == "" {
		_, err := os.Stat(path)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "exec", n.container, "stat", path).CombinedOutput() // #nosec G204 - test-controlled
	if err != nil {
		return fmt.Errorf("stat %s in the container: %w: %s", path, err, out)
	}
	return nil
}

// waitForFile waits until path exists, failing fast when the node exits.
func (n *node) waitForFile(t *testing.T, path, what string) {
	t.Helper()
	n.eventually(t, what, func() (string, error) {
		return "", n.stat(path)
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

// storedValue is the key and the value roundTrip writes over transport.
func storedValue(transport string) (key, value string) {
	return "first-start-" + transport, `{"transport":"` + transport + `"}`
}

// roundTrip writes a value over transport and reads it back byte for byte.
func (n *node) roundTrip(t *testing.T, transport string) {
	t.Helper()
	key, value := storedValue(transport)
	if out, err := n.cli(t, n.admin(), transport, "data", "put", "nodepackage", key, value); err != nil {
		t.Fatalf("data put over %s: %v\noutput:\n%s", transport, err, out)
	}
	n.readBack(t, transport)
}

// readBack reads over transport the value roundTrip wrote over it.
func (n *node) readBack(t *testing.T, transport string) {
	t.Helper()
	key, value := storedValue(transport)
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

// barrierStatus is what `quicbaas barrier status --output json` prints.
type barrierStatus struct {
	Sealed         bool   `json:"sealed"`
	Strategy       string `json:"strategy"`
	HardwareBacked bool   `json:"hardware_backed"`
	InitializedAt  string `json:"initialized_at"`
}

// initialized reports whether the barrier was ever initialised: an
// uninitialised one reports no time or the zero time.
func (st barrierStatus) initialized() bool {
	return st.InitializedAt != "" && !strings.HasPrefix(st.InitializedAt, "0001-01-01")
}

// barrierStatus reads the node's system barrier status over transport.
func (n *node) barrierStatus(t *testing.T, c client, transport string) barrierStatus {
	t.Helper()
	var st barrierStatus
	n.eventually(t, "barrier status over "+transport, func() (string, error) {
		if err := n.stat(n.caPath()); err != nil {
			return "", err
		}
		out, err := n.cli(t, c, transport, "barrier", "status", "--output", "json")
		if err != nil {
			return out, err
		}
		start := strings.Index(out, "{")
		if start < 0 {
			return out, errors.New("no JSON object in the output")
		}
		st = barrierStatus{}
		return out, json.Unmarshal([]byte(out[start:]), &st)
	})
	return st
}

// initBarrier is the first unseal over the API of a node with no TPM: the
// operator initialises the barrier over gRPC, which unseals it, and the first
// boot then issues the administrator's certificate. The PIN files are paths
// where the CLI runs.
func (n *node) initBarrier(t *testing.T, operator client, soPINFile, userPINFile string) {
	t.Helper()
	out, err := n.cli(t, operator, "grpc", "barrier", "init",
		"--barrier-strategy", "passphrase", "--passphrase", testPassphrase,
		"--so-pin-file", soPINFile, "--user-pin-file", userPINFile)
	if err != nil {
		t.Fatalf("barrier init over gRPC: %v\noutput:\n%s", err, out)
	}
	n.waitForFile(t, n.adminCert(), "first boot after the unseal issues the admin certificate")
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
	st := n.barrierStatus(t, n.admin(), "grpc")
	if st.Sealed || st.Strategy != "tpm2" || !st.HardwareBacked {
		t.Fatalf("after the first start the barrier is %+v; want unsealed by the virtual TPM (tpm2, hardware-backed)", st)
	}

	n.serveEveryTransport(t)
}

// TestNodePackage_NoHardwareStartsSealed: a node with no TPM starts sealed —
// it serves only the barrier surface and issues no administrator — and
// serves on every transport once it is unsealed over the API. It keeps no
// seal credential: after a restart it is sealed again until the next unseal
// over the API.
func TestNodePackage_NoHardwareStartsSealed(t *testing.T) {
	requireGate(t)
	n := startNode(t, requireBinary(t, "QUICBAASD_BINARY"), false)
	anonymous := client{home: n.dir}

	if st := n.barrierStatus(t, anonymous, "grpc"); !st.Sealed || st.initialized() {
		t.Fatalf("a node with no TPM did not start sealed and uninitialised: %+v", st)
	}
	if _, err := os.Stat(n.adminCert()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a sealed node ran first boot: admin certificate stat err=%v", err)
	}

	// The first unseal over the API: the operator initialises the barrier
	// (which unseals it), the only way a node with no TPM leaves the sealed
	// window on its first start. The CLI takes each PIN from a file, never
	// from its arguments.
	soPINFile := filepath.Join(n.dir, "so-pin")
	if err := os.WriteFile(soPINFile, []byte(testSOPin), 0o600); err != nil {
		t.Fatalf("write the SO PIN file: %v", err)
	}
	userPINFile := filepath.Join(n.dir, "user-pin")
	if err := os.WriteFile(userPINFile, []byte(testUserPin), 0o600); err != nil {
		t.Fatalf("write the User PIN file: %v", err)
	}
	n.initBarrier(t, anonymous, soPINFile, userPINFile)
	n.serveEveryTransport(t)

	// A restart: the node holds no seal credential, so it comes back sealed.
	n.restart(t)
	if st := n.barrierStatus(t, anonymous, "rest"); !st.Sealed || st.Strategy != "passphrase" {
		t.Fatalf("after a restart the barrier is %+v; want sealed under passphrase", st)
	}
	if out, err := n.cli(t, anonymous, "rest", "barrier", "unseal", "--passphrase", "not-the-passphrase"); err == nil {
		t.Fatalf("unseal with a wrong passphrase succeeded:\n%s", out)
	}
	if out, err := n.cli(t, anonymous, "rest", "barrier", "unseal", "--passphrase", testPassphrase); err != nil {
		t.Fatalf("barrier unseal over REST: %v\noutput:\n%s", err, out)
	}
	n.serveEveryTransport(t)
}

// TestNodePackage_RefusedWithoutClientCert: a first-started node refuses a
// caller with no client certificate, and one whose certificate its CA did not
// issue, on every transport — while the administrator's certificate is served.
// The refusal is the node's own answer, by its typed code: a node that is down
// or unreachable does not pass.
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

			// claims is the certificate the login names. It is public, so a
			// caller can name the administrator's without presenting it: only
			// the node can refuse that.
			for _, caller := range []struct {
				name   string
				c      client
				claims string
			}{
				{name: "no client certificate", c: client{home: t.TempDir()}, claims: n.adminCert()},
				{name: "a certificate from another CA", c: client{home: t.TempDir(), cert: foreignCert, key: foreignKey}, claims: foreignCert},
			} {
				out, err := n.cli(t, caller.c, transport, "data", "get", "nodepackage", key, "--output", "json")
				if err := refusedByNode(transport, out, err); err != nil {
					t.Errorf("%s: data get over %s: %v\noutput:\n%s", caller.name, transport, err, out)
				}
				if strings.Contains(strings.ReplaceAll(out, `\"`, `"`), value) || strings.Contains(out, base64Std(value)) {
					t.Errorf("%s: data get over %s returned the value:\n%s", caller.name, transport, out)
				}
				if transport == "mcp" {
					continue // MCP has no login of its own (see login)
				}
				out, err = n.cli(t, caller.c, transport, "auth", "login", "--method", "mtls",
					"--client-cert", caller.claims, "--username", "admin")
				if err := refusedByNode(transport, out, err); err != nil {
					t.Errorf("%s: mTLS login as admin over %s: %v\noutput:\n%s", caller.name, transport, err, out)
				}
			}

			// The CLI leaves out a certificate whose issuer the node does not
			// name, and the foreign caller above is then an anonymous one. This
			// client presents the certificate in any case, and the node refuses
			// it in the handshake, over the Unix socket too.
			if err := refusedByTLS(n.presentCert(t, transport, foreignCert, foreignKey)); err != nil {
				t.Errorf("the certificate from another CA, presented over %s: %v", transport, err)
			}
			if err := n.presentCert(t, transport, n.adminCert(), n.adminKey()); err != nil {
				t.Errorf("the administrator's certificate, presented over %s: %v", transport, err)
			}

			// The same calls over the same address are served with the
			// administrator's certificate.
			if transport != "mcp" {
				if out, err := n.cli(t, n.admin(), transport, "auth", "login", "--method", "mtls",
					"--client-cert", n.adminCert(), "--username", "admin"); err != nil {
					t.Errorf("admin mTLS login over %s after the refusals: %v\noutput:\n%s", transport, err, out)
				}
			}
			out, err := n.cli(t, n.admin(), transport, "data", "get", "nodepackage", key, "--output", "json")
			if err != nil || (!strings.Contains(strings.ReplaceAll(out, `\"`, `"`), value) && !strings.Contains(out, base64Std(value))) {
				t.Errorf("admin data get over %s after the refusals: %v\noutput:\n%s", transport, err, out)
			}
		})
	}

	// A call the node did not answer fails in its own way, and that is no
	// refusal: refusedByNode rejects it.
	noAnswer := func(name string, at *node, over ...string) {
		t.Run(name, func(t *testing.T) {
			for _, transport := range over {
				t.Run(transport, func(t *testing.T) {
					t.Parallel()
					out, err := at.cli(t, client{home: t.TempDir()}, transport, "--timeout", "3s", "data", "get", "nodepackage", "refusal-"+transport)
					if err := failedAs(name, transport, out, err); err != nil {
						t.Errorf("not the failure of the case: %v\noutput:\n%s", err, out)
					}
					if refusedByNode(transport, out, err) == nil {
						t.Errorf("taken as the node's refusal:\n%s", out)
					}
				})
			}
		})
	}
	otherCA := *n
	otherCA.dataDir = t.TempDir()
	if err := os.MkdirAll(filepath.Dir(otherCA.caPath()), 0o700); err != nil {
		t.Fatalf("make the other CA's directory: %v", err)
	}
	if err := os.Symlink(foreignCert, otherCA.caPath()); err != nil {
		t.Fatalf("link the other CA: %v", err)
	}
	noAnswer(unknownCA, &otherCA, transports...)
	if err := n.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatalf("pause the node: %v", err)
	}
	noAnswer(timeout, n, transports...)
	if err := n.cmd.Process.Signal(syscall.SIGCONT); err != nil {
		t.Fatalf("resume the node: %v", err)
	}
	n.stop()
	noAnswer(refusedConnection, n, transports...)
}

// refusedByNode returns nil when a CLI call over transport failed with the
// typed code of the node's own refusal of a caller without a credential:
// UNAUTHORIZED, which the client makes of an HTTP 401 (REST, QUIC, MCP) and of
// the gRPC status Unauthenticated (gRPC, Unix). A call that never got an answer
// from the node carries another code, or none.
func refusedByNode(transport, out string, err error) error {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return errors.New("the call was served")
	case !errors.As(err, &exit):
		return fmt.Errorf("the CLI did not run: %w", err)
	case !strings.Contains("\n"+out, "\nError: UNAUTHORIZED: "):
		return fmt.Errorf("no UNAUTHORIZED from the node: %w", err)
	case (transport == "grpc" || transport == "unix") && !strings.Contains(out, "rpc error: code = Unauthenticated "):
		return fmt.Errorf("no gRPC status Unauthenticated from the node: %w", err)
	}
	return nil
}

// The calls a node never answers, each with a failure of its own.
const (
	unknownCA         = "unknown CA"
	timeout           = "timeout"
	refusedConnection = "refused connection"
)

// failedAs returns nil when a CLI call over transport failed with the failure
// of the case: the CLI did not trust the node's certificate, got no answer in
// time, or found nobody listening. A call that was served, or that failed
// before it reached for the node, is none of them.
func failedAs(failure, transport, out string, err error) error {
	want := map[string][]string{
		unknownCA: {"x509: certificate signed by unknown authority"},
		// The TLS handshake has a limit of its own, which may end first; MCP
		// prints it without the code.
		timeout:           {"TIMEOUT: ", "net/http: TLS handshake timeout"},
		refusedConnection: {"connect: connection refused"},
	}[failure]
	if failure == refusedConnection {
		switch transport {
		case "unix": // a node that stopped removed its socket
			want = append(want, "connect: no such file or directory")
		case "quic": // over UDP nobody refuses: the client waits in vain
			want = []string{"TIMEOUT: "}
		}
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return errors.New("the call was served")
	case !errors.As(err, &exit):
		return fmt.Errorf("the CLI did not run: %w", err)
	}
	for _, text := range want {
		if strings.Contains(out, text) {
			return nil
		}
	}
	return fmt.Errorf("%s over %s: none of %q: %w", failure, transport, want, err)
}

// TestFailedAs: a call that was served, one that never ran and one that
// failed before the dial are no refusal of the node, and no other case either.
func TestFailedAs(t *testing.T) {
	exit := &exec.ExitError{}
	for _, failure := range []string{unknownCA, timeout, refusedConnection} {
		for _, transport := range transports {
			for _, tc := range []struct {
				name, out string
				err       error
			}{
				{"served", `{"value":"x"}`, nil},
				{"never ran", "", exec.ErrNotFound},
				{"failed before the dial", "Error: unknown flag: --timeout", exit},
				{"refused by the node", "Error: UNAUTHORIZED: rpc error: code = Unauthenticated desc = no credential", exit},
			} {
				if failedAs(failure, transport, tc.out, tc.err) == nil {
					t.Errorf("%s over %s: a call that %s was taken as the failure", failure, transport, tc.name)
				}
			}
		}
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
