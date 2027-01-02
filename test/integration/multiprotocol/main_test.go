//go:build integration

// Package multiprotocol drives the CLI against one quicbaasd the package
// starts itself, with REST, gRPC, QUIC, MCP and the Unix socket all served
// (row #1690). TestMain writes the fixture certificates, starts the daemon on
// loopback ports and exports the environment test/integration/cli and
// test/integration/helpers read, so cli.GetTransportConfigs returns all five
// transports and the runner trusts this daemon's fixture CA.
package multiprotocol

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/test/integration/certfixture"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

const (
	daemonBinaryEnv      = "QUICBAASD_BINARY"
	daemonStartTimeout   = 3 * time.Minute
	daemonStopTimeout    = 30 * time.Second
	daemonPollInterval   = 500 * time.Millisecond
	daemonLogTailLines   = 60
	fixtureTopologyPath  = "../certfixture/topology.json"
	fixtureNodeCertName  = "node1"
	fixtureAdminCertName = "admin"

	// barrierPassphrase is what the harness, acting as the operator,
	// initialises and unseals each daemon's system barrier with. The daemon
	// reads no seal credential.
	barrierPassphrase = "multiprotocol-integration-test-passphrase" // #nosec G101 -- throwaway test daemon
)

// packageDaemon is the quicbaasd TestMain started; nil before it starts.
var packageDaemon *daemon

// daemon is a quicbaasd process in its own process group.
type daemon struct {
	cmd      *exec.Cmd
	logPath  string
	logFile  *os.File
	done     chan struct{}
	waitErr  error
	restPort int
	grpcPort int
	mcpPort  int
	socket   string
	certsDir string
	dataDir  string

	// extraConfig is appended to the rendered configuration: top-level YAML
	// blocks a test's own daemon adds to the package daemon's settings.
	extraConfig string
}

// TestMain starts the package daemon, runs the tests and stops it.
func TestMain(m *testing.M) {
	os.Exit(runWithDaemon(m))
}

func runWithDaemon(m *testing.M) int {
	root, err := os.MkdirTemp("", "qbmp")
	if err != nil {
		fmt.Fprintf(os.Stderr, "multiprotocol: temp dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(root)

	d, err := startDaemon(root, filepath.Join(root, "certs"), "")
	if d != nil {
		defer func() {
			if stopErr := d.stop(); stopErr != nil {
				fmt.Fprintf(os.Stderr, "multiprotocol: stop daemon: %v\n", stopErr)
			}
		}()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "multiprotocol: %v\n", err)
		if d != nil {
			d.printLogTail()
		}
		return 1
	}
	packageDaemon = d

	if err := exportEnvironment(d); err != nil {
		fmt.Fprintf(os.Stderr, "multiprotocol: %v\n", err)
		return 1
	}

	code := m.Run()
	if code != 0 {
		d.printLogTail()
	}
	return code
}

// startDaemon writes the fixture certificates to certsDir (or adopts the set
// already there) and starts quicbaasd with every transport on, on a fresh data
// dir under root, with extraConfig appended to its configuration. initDataDir
// runs `quicbaasd init` before the first start: it initialises the barrier,
// issues the system admin's certificate from the platform's own CA and writes
// it under the data dir (adminCertPath). A non-nil daemon is returned whenever the process was
// started, so the caller can stop it and print its log even when readiness
// failed.
func startDaemon(root, certsDir, extraConfig string) (*daemon, error) {
	binary, err := resolveDaemonBinary()
	if err != nil {
		return nil, err
	}

	topo, err := certfixture.LoadTopology(fixtureTopologyPath)
	if err != nil {
		return nil, fmt.Errorf("load fixture topology: %w", err)
	}
	if topo.SPIFFETrustDomain != helpers.IntegrationTrustDomain {
		return nil, fmt.Errorf("fixture trust domain %q, want %q", topo.SPIFFETrustDomain, helpers.IntegrationTrustDomain)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := certfixture.Ensure(ctx, certsDir, topo); err != nil {
		return nil, fmt.Errorf("write fixture certificates: %w", err)
	}

	dataDir := filepath.Join(root, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("data dir: %w", err)
	}
	ports, err := freePorts(3)
	if err != nil {
		return nil, err
	}
	d := &daemon{
		restPort: ports[0],
		grpcPort: ports[1],
		mcpPort:  ports[2],
		// Under root (a short os.MkdirTemp path) so the socket path stays
		// well inside the Unix socket path limit.
		socket:      filepath.Join(root, "qb.sock"),
		certsDir:    certsDir,
		dataDir:     dataDir,
		extraConfig: extraConfig,
		logPath:     filepath.Join(root, "quicbaasd.log"),
		done:        make(chan struct{}),
	}

	cfgPath := filepath.Join(root, "quicbaas.yaml")
	if err := os.WriteFile(cfgPath, []byte(renderConfig(d)), 0o600); err != nil {
		return nil, fmt.Errorf("write config: %w", err)
	}

	if err := d.initDataDir(ctx, binary, cfgPath); err != nil {
		return nil, err
	}

	logFile, err := os.Create(d.logPath)
	if err != nil {
		return nil, fmt.Errorf("daemon log: %w", err)
	}
	d.logFile = logFile

	cmd := exec.Command(binary, // #nosec G204 -- test-built args
		"start",
		"--config", cfgPath,
		"--data-dir", dataDir,
		"--log-level", "info",
		"--http-port", fmt.Sprint(d.restPort),
		"--grpc-port", fmt.Sprint(d.grpcPort),
		"--unix-socket", d.socket,
	)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = daemonEnv(d, dataDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start quicbaasd: %w", err)
	}
	d.cmd = cmd
	go func() {
		d.waitErr = cmd.Wait()
		close(d.done)
	}()

	readyCtx, readyCancel := context.WithTimeout(context.Background(), daemonStartTimeout)
	defer readyCancel()
	if err := d.unsealBarrier(readyCtx); err != nil {
		return d, err
	}
	if err := d.waitReady(readyCtx); err != nil {
		return d, err
	}
	return d, nil
}

// initDataDir runs `quicbaasd init` on the empty data dir with the daemon's own
// configuration and environment. A barrier cannot be initialised over the API,
// so a node that never ran init stays sealed. The output can hold credentials:
// only its error line is reported.
func (d *daemon) initDataDir(ctx context.Context, binary, cfgPath string) error {
	cmd := exec.CommandContext(ctx, binary, // #nosec G204 -- test-built args
		"init",
		"--config", cfgPath,
		"--data-dir", d.dataDir,
		"--barrier-strategy", "passphrase",
		"--so-pin", "12345678",
		"--user-pin", "87654321",
		"--passphrase", barrierPassphrase,
	)
	cmd.Env = daemonEnv(d, d.dataDir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	detail := "no error line"
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "Error: ") {
			detail = line
		}
	}
	return fmt.Errorf("quicbaasd init on %s: %w: %s", d.dataDir, err, detail)
}

// adminCertPath and adminKeyPath are the system admin's credential: init
// issues it from the platform's own CA and writes it under the data dir. An
// account is identified only by a certificate the platform issued, so a
// fixture CA certificate cannot stand in for it.
func (d *daemon) adminCertPath() string { return filepath.Join(d.dataDir, "admin", "admin.crt") }

func (d *daemon) adminKeyPath() string { return filepath.Join(d.dataDir, "admin", "admin.key") }

// renderConfig is the daemon's configuration: every transport on, PIV login
// on, and the IAM trust domain as test/integration/quicbaas.yaml sets it for
// the docker stack, followed by the daemon's extraConfig. The fixture CA
// reaches TLS and PIV login through security.tls_ca_file (daemonEnv's
// QUICBAAS_SECURITY_TLS_CA_FILE), the operator's client trust-anchor set.
func renderConfig(d *daemon) string {
	return fmt.Sprintf(`server:
  grpc:
    enabled: true
    port: %d
  rest:
    enabled: true
    port: %d
  quic:
    enabled: true
  mcp:
    enabled: true
    port: %d
  unix:
    enabled: true
    socket: %q

auth:
  enabled: true
  token_ttl: 1h
  refresh_token_ttl: 24h
  bootstrap_admin: true
  max_login_attempts: 0

kms:
  enabled: true
  backend: software
  auto_generate_key: true

secrets:
  enabled: true

# The OCI registry at /v2 runs over the node's object-storage service.
object_storage:
  enabled: true

iam:
  enabled: true
  mode: primary
  spiffe_trust_domain: %s
  piv_login:
    enabled: true
    allow_unattested: true
  tenants:
    isolation: strict
`, d.grpcPort, d.restPort, d.mcpPort, d.socket, helpers.IntegrationTrustDomain) + d.extraConfig
}

// daemonEnv is the daemon's environment: loopback only, no discovery, the
// fixture node certificate as the serving identity on every TLS transport.
func daemonEnv(d *daemon, dataDir string) []string {
	ca := certfixture.CACertPath(d.certsDir)
	nodeCert := filepath.Join(d.certsDir, fixtureNodeCertName+".crt")
	nodeKey := filepath.Join(d.certsDir, fixtureNodeCertName+".key")
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dataDir,
		"QUICBAAS_SERVER_HOST=127.0.0.1",
		"QUICBAAS_DISCOVERY_ENABLED=false",
		"QUICBAAS_ENABLE_SCHEDULER=false",
		"QUICBAAS_SERVER_GRPC_ENABLED=true",
		"QUICBAAS_SERVER_REST_ENABLED=true",
		"QUICBAAS_SERVER_QUIC_ENABLED=true",
		"QUICBAAS_SERVER_MCP_ENABLED=true",
		fmt.Sprintf("QUICBAAS_SERVER_MCP_PORT=%d", d.mcpPort),
		"QUICBAAS_SERVER_UNIX_SOCKET=" + d.socket,
		"QUICBAAS_SECURITY_TLS_ENABLED=true",
		"QUICBAAS_SECURITY_TLS_CERT_FILE=" + nodeCert,
		"QUICBAAS_SECURITY_TLS_KEY_FILE=" + nodeKey,
		"QUICBAAS_SECURITY_TLS_CA_FILE=" + ca,
		"QUICBAAS_IAM_PIV_LOGIN_ENABLED=true",
		"QUICBAAS_IAM_PIV_LOGIN_ALLOW_UNATTESTED=true",
		"QUICBAAS_AUTH_ENABLED=true",
		"QUICBAAS_AUTH_BOOTSTRAP_ADMIN=true",
		"QUICBAAS_KMS_ENABLED=true",
		"QUICBAAS_KMS_BACKEND=software",
		"QUICBAAS_SECRETS_ENABLED=true",
		// A node refuses every secret read and write without a seal, and
		// this package's secrets calls need one: the MCP probe and the
		// cross-tenant refusal test store and read secrets on this daemon.
		// Without a TPM the daemon starts sealed and startDaemon unseals it.
		"QUICBAAS_SEAL_ENABLED=true",
		"QUICBAAS_SEAL_STRATEGY=auto",
	}
}

// exportEnvironment points test/integration/cli and helpers at the daemon:
// every transport's address, the fixture CA and the system admin's
// certificate.
func exportEnvironment(d *daemon) error {
	ca := certfixture.CACertPath(d.certsDir)
	rest := fmt.Sprintf("https://127.0.0.1:%d", d.restPort)
	vars := map[string]string{
		"QUICBAAS_NODE1_URL":         rest,
		helpers.IntegrationCAFileEnv: ca,
		"QUICBAAS_TEST_CERTS_DIR":    d.certsDir,
		"QUICBAAS_TEST_PIV_CERT":     d.adminCertPath(),
		"QUICBAAS_TEST_PIV_KEY":      d.adminKeyPath(),
		"QUICBAAS_TEST_PIV_CA":       ca,
		"QUICBAAS_REST_ADDRESS":      rest,
		"QUICBAAS_GRPC_ADDRESS":      fmt.Sprintf("127.0.0.1:%d", d.grpcPort),
		"QUICBAAS_MCP_ADDRESS":       fmt.Sprintf("https://127.0.0.1:%d/mcp", d.mcpPort),
		"QUICBAAS_QUIC_ADDRESS":      fmt.Sprintf("127.0.0.1:%d", d.restPort),
		"QUICBAAS_QUIC_ENABLED":      "true",
		"QUICBAAS_NODE1_UNIX":        d.socket,
		"QUICBAAS_UNIX_SOCKET":       d.socket,
		"QUICBAAS_UNIX_ENABLED":      "true",
	}
	for k, v := range vars {
		if err := os.Setenv(k, v); err != nil {
			return fmt.Errorf("export %s: %w", k, err)
		}
	}
	return nil
}

// waitReady polls REST readiness with the fixture CA, then the gRPC port and
// the Unix socket, until all answer or ctx ends.
func (d *daemon) waitReady(ctx context.Context) error {
	client, err := d.httpClient()
	if err != nil {
		return err
	}
	url := d.baseURL() + "/api/v1/health/ready"
	ticker := time.NewTicker(daemonPollInterval)
	defer ticker.Stop()
	var last error
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("daemon not ready within %s: %w (last: %v)", daemonStartTimeout, ctx.Err(), last)
		case <-d.done:
			return d.exitedError()
		case <-ticker.C:
		}
		if last = probeHTTPS(ctx, client, url); last != nil {
			continue
		}
		if last = probeDial(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", d.grpcPort)); last != nil {
			continue
		}
		if last = probeDial(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", d.mcpPort)); last != nil {
			continue
		}
		if last = probeDial(ctx, "unix", d.socket); last != nil {
			continue
		}
		return nil
	}
}

// unsealBarrier unseals the daemon's system barrier over the
// API, as an operator does for a node without a TPM: until then the daemon
// serves only the barrier surface and is not ready. It stops at once when the
// daemon exits.
func (d *daemon) unsealBarrier(ctx context.Context) error {
	client, err := d.httpClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-d.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := helpers.UnsealSystemBarrier(ctx, client, d.baseURL(), []byte(barrierPassphrase)); err != nil {
		select {
		case <-d.done:
			return d.exitedError()
		default:
			return fmt.Errorf("unseal the daemon: %w", err)
		}
	}
	return nil
}

// exitedError is the error for a daemon that exited before it was ready. Call
// it only after d.done is closed.
func (d *daemon) exitedError() error {
	return fmt.Errorf("daemon exited before ready: %v", d.waitErr)
}

// baseURL is the daemon's REST base URL.
func (d *daemon) baseURL() string {
	return fmt.Sprintf("https://127.0.0.1:%d", d.restPort)
}

// httpClient returns a client that verifies the daemon against the fixture CA.
func (d *daemon) httpClient() (*http.Client, error) {
	pool, err := fixtureCAPool(certfixture.CACertPath(d.certsDir))
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13},
			DisableKeepAlives: true,
		},
	}, nil
}

func fixtureCAPool(caPath string) (*x509.CertPool, error) {
	pemBytes, err := os.ReadFile(caPath) // #nosec G304 -- fixture path under the package temp dir
	if err != nil {
		return nil, fmt.Errorf("read fixture CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("no PEM certificate in %s", caPath)
	}
	return pool, nil
}

func probeHTTPS(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s -> %d", url, resp.StatusCode)
	}
	return nil
}

func probeDial(ctx context.Context, network, addr string) error {
	var dialer net.Dialer
	dctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := dialer.DialContext(dctx, network, addr)
	if err != nil {
		return err
	}
	return conn.Close()
}

// stop sends SIGTERM to the daemon's process group, then SIGKILL after
// daemonStopTimeout.
func (d *daemon) stop() error {
	if d.cmd == nil || d.cmd.Process == nil {
		return nil
	}
	defer d.logFile.Close()
	pgid := -d.cmd.Process.Pid
	select {
	case <-d.done:
		return nil
	default:
	}
	if err := syscall.Kill(pgid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("SIGTERM: %w", err)
	}
	select {
	case <-d.done:
		return nil
	case <-time.After(daemonStopTimeout):
	}
	if err := syscall.Kill(pgid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("SIGKILL: %w", err)
	}
	<-d.done
	return nil
}

// printLogTail writes the last daemonLogTailLines lines of the daemon log to
// stderr.
func (d *daemon) printLogTail() {
	f, err := os.Open(d.logPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "multiprotocol: open daemon log: %v\n", err)
		return
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > daemonLogTailLines {
			lines = lines[1:]
		}
	}
	fmt.Fprintf(os.Stderr, "--- quicbaasd log tail (%s) ---\n%s\n--- end ---\n", d.logPath, strings.Join(lines, "\n"))
}

// freePorts returns n distinct loopback ports that were free for TCP and UDP
// (QUIC is HTTP/3 on the REST port) when probed.
func freePorts(n int) ([]int, error) {
	seen := map[int]bool{}
	var ports []int
	for attempts := 0; len(ports) < n && attempts < 50; attempts++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("probe TCP port: %w", err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		if seen[port] {
			continue
		}
		u, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		_ = u.Close()
		seen[port] = true
		ports = append(ports, port)
	}
	if len(ports) < n {
		return nil, fmt.Errorf("found %d free ports, want %d", len(ports), n)
	}
	return ports, nil
}

// resolveDaemonBinary finds quicbaasd: $QUICBAASD_BINARY, else the repo's
// bin/quicbaasd (make build-daemon).
func resolveDaemonBinary() (string, error) {
	if explicit := os.Getenv(daemonBinaryEnv); explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", fmt.Errorf("resolve $%s: %w", daemonBinaryEnv, err)
		}
		if _, err := os.Stat(abs); err == nil {
			return abs, nil
		}
	}
	candidate, err := filepath.Abs(filepath.Join("..", "..", "..", "bin", "quicbaasd"))
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(candidate); err != nil {
		return "", fmt.Errorf("quicbaasd not found in $%s or %s; run make build-daemon", daemonBinaryEnv, candidate)
	}
	return candidate, nil
}
