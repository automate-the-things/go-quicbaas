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

package nodepackage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// imageConfigPath is where the released image reads its configuration.
	imageConfigPath = "/etc/quicbaas/config.yaml"

	imageBuildTimeout = 5 * time.Minute
	dockerTimeout     = time.Minute

	// imageConfig is the node's one configuration file. It names no data
	// directory and no socket: the image sets both.
	imageConfig = `server:
  host: 0.0.0.0
  rest:
    port: 8080
  grpc:
    enabled: true
    port: 9090
  unix:
    enabled: true
  mcp:
    enabled: true
    port: 8888
storage:
  backend: pebble
seal:
  enabled: true
  strategy: auto
iam:
  spiffe_trust_domain: ` + trustDomain + `
`
)

// docker runs one docker command and returns its trimmed output.
func docker(t *testing.T, timeout time.Duration, args ...string) string {
	t.Helper()
	out, err := tryDocker(timeout, args...)
	if err != nil {
		t.Fatalf("docker %s: %v\noutput:\n%s", args[0], err, out)
	}
	return out
}

func tryDocker(timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput() // #nosec G204 - test-controlled
	return strings.TrimSpace(string(out)), err
}

// imageOnce holds the result of the one image build of this process.
type imageOnce struct {
	mu   sync.Mutex
	done bool
	tag  string
	err  error
}

// releasedImage is the released image every test of the package shares.
var releasedImage imageOnce

// get returns the tag of the first build that ran to its end, or its error. A
// build that stops its test before that leaves nothing behind, so the next
// call builds.
func (i *imageOnce) get(build func() (string, error)) (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.done {
		i.tag, i.err = build()
		i.done = true
	}
	return i.tag, i.err
}

// remove removes the image if one was built.
func (i *imageOnce) remove(rmi func(tag string) error) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.done || i.err != nil {
		return nil
	}
	return rmi(i.tag)
}

// TestMain removes the shared image after the last test. A failed removal is
// printed and leaves the exit code as the tests set it.
func TestMain(m *testing.M) {
	code := m.Run()
	err := releasedImage.remove(func(tag string) error {
		if out, err := tryDocker(dockerTimeout, "rmi", "-f", tag); err != nil {
			return fmt.Errorf("remove image %s: %w: %s", tag, err, out)
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

// buildReleasedImage returns the image the release publishes, built from the
// repository's Dockerfile by the first call; later calls return the same image,
// or fail with the same message if its build failed. Its runtime stage, which
// is the image, is built as written; the builder stage is replaced by a
// directory that holds the two binaries the target already compiled, so nothing
// is compiled a second time.
func buildReleasedImage(t *testing.T) string {
	t.Helper()
	tag, err := releasedImage.get(func() (string, error) {
		builder := t.TempDir()
		if err := os.Mkdir(filepath.Join(builder, "build"), 0o755); err != nil { // #nosec G301 - a build context
			t.Fatalf("make the builder context: %v", err)
		}
		copyBinary(t, requireBinary(t, "QUICBAASD_BINARY"), filepath.Join(builder, "build", "quicbaasd"))
		copyBinary(t, requireBinary(t, "QUICBAAS_BINARY"), filepath.Join(builder, "build", "quicbaas"))

		tag := "quicbaas-node-package-test:" + strconv.FormatInt(time.Now().UnixNano(), 36)
		out, err := tryDocker(imageBuildTimeout, "buildx", "build", "--load",
			"--build-context", "builder="+builder,
			"--file", filepath.Join("..", "..", "..", "Dockerfile"),
			"--tag", tag, t.TempDir())
		if err != nil {
			return "", fmt.Errorf("docker buildx: %w\noutput:\n%s", err, out)
		}
		return tag, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

// TestImageOnce: one process builds the image once and removes it once, and a
// failed build is remembered with its message and leaves nothing to remove. It
// needs no docker.
func TestImageOnce(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		removed int
	}{
		{name: "built", removed: 1},
		{name: "failed", err: errors.New("docker buildx: exit status 1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var image imageOnce
			builds, removed := 0, 0
			rmi := func(string) error { removed++; return nil }
			if err := image.remove(rmi); err != nil || removed != 0 {
				t.Fatalf("remove before a build: err = %v, %d removals, want none", err, removed)
			}
			for range 3 {
				tag, err := image.get(func() (string, error) {
					builds++
					return "tag-" + strconv.Itoa(builds), tc.err
				})
				if tag != "tag-1" || !errors.Is(err, tc.err) {
					t.Errorf("get = %q, %v, want the first build's tag-1, %v", tag, err, tc.err)
				}
			}
			if err := image.remove(rmi); err != nil {
				t.Errorf("remove: %v", err)
			}
			if builds != 1 || removed != tc.removed {
				t.Errorf("%d builds and %d removals, want 1 and %d", builds, removed, tc.removed)
			}
		})
	}
}

func copyBinary(t *testing.T, from, to string) {
	t.Helper()
	src, err := os.Open(from) // #nosec G304 - test-controlled
	if err != nil {
		t.Fatalf("open %s: %v", from, err)
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755) // #nosec G302 G304 - an executable in the test's dir
	if err != nil {
		t.Fatalf("create %s: %v", to, err)
	}
	_, err = io.Copy(dst, src)
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("copy %s: %v", from, err)
	}
}

// startImageNode starts the released image with its default command, one
// configuration file at imageConfigPath and an empty data volume. No init
// runs, no TPM and no seal credential reach the container.
func startImageNode(t *testing.T) *node {
	t.Helper()
	return startNodeOfImage(t, buildReleasedImage(t))
}

// startNodeOfImage is startImageNode for an image that is already built.
func startNodeOfImage(t *testing.T, image string) *node {
	t.Helper()
	n := newContainerNode()
	docker(t, dockerTimeout, "create", "--name", n.container, image)
	t.Cleanup(func() {
		n.dumpContainerLog(t)
		// --volumes removes the anonymous data volume with the container.
		if out, err := tryDocker(dockerTimeout, "rm", "--force", "--volumes", n.container); err != nil {
			t.Logf("remove container %s: %v: %s", n.container, err, out)
		}
	})
	n.copyIn(t, imageConfig, imageConfigPath)
	n.startContainer(t)
	return n
}

// newContainerNode describes a node of the released image: a container name of
// its own, and the paths and ports the image serves on.
func newContainerNode() *node {
	return &node{
		container: "quicbaas-node-package-" + strconv.FormatInt(time.Now().UnixNano(), 36),
		dir:       "/home/quicbaas",
		dataDir:   "/data",
		rest:      8080,
		grpc:      9090,
		mcp:       8888,
		socket:    "/var/run/quicbaas/quicbaas.sock",
	}
}

// dumpContainerLog logs the tail of the node's log when the test failed.
func (n *node) dumpContainerLog(t *testing.T) {
	t.Helper()
	if !t.Failed() {
		return
	}
	out, err := tryDocker(dockerTimeout, "logs", "--tail", "80", n.container)
	t.Logf("node log tail (err=%v):\n%s", err, out)
}

// copyIn writes content to path in the container, readable by the node's user.
func (n *node) copyIn(t *testing.T, content, path string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil { // #nosec G306 - the image's non-root user reads it
		t.Fatalf("write %s: %v", path, err)
	}
	docker(t, dockerTimeout, "cp", file, n.container+":"+path)
}

// startContainer starts the node's container and watches for its exit.
func (n *node) startContainer(t *testing.T) {
	t.Helper()
	docker(t, dockerTimeout, "start", n.container)
	n.watchContainer()
}

// watchContainer closes n.done when the node's container stops, as the exit of
// a process does.
func (n *node) watchContainer() {
	done := make(chan struct{})
	n.done = done
	n.waitErr = nil
	go func() {
		// No timeout: it ends when the container stops or is removed.
		out, err := exec.Command("docker", "wait", n.container).CombinedOutput() // #nosec G204 - test-controlled
		n.waitErr = fmt.Errorf("the container stopped: exit code %s (docker wait: %v)", strings.TrimSpace(string(out)), err)
		close(done)
	}()
}

// restartContainer stops the container and starts it again on its volume.
func (n *node) restartContainer(t *testing.T) {
	t.Helper()
	docker(t, dockerTimeout, "stop", "-t", strconv.Itoa(int(stopTimeout.Seconds())), n.container)
	<-n.done
	n.startContainer(t)
}

// initImageBarrier unseals a first-started image node over the API. The
// container has no TPM, so the operator's init is its one way out of the
// sealed window.
func (n *node) initImageBarrier(t *testing.T, operator client) {
	t.Helper()
	const soPINFile, userPINFile = "/tmp/so-pin", "/tmp/user-pin"
	n.copyIn(t, testSOPin, soPINFile)
	n.copyIn(t, testUserPin, userPINFile)
	n.initBarrier(t, operator, soPINFile, userPINFile)
}

// TestNodePackage_ImageFirstStart: the released image, run with its default
// command, starts a node from one configuration file at
// /etc/quicbaas/config.yaml on an empty data volume. With no TPM it starts
// sealed; once unsealed over the API it serves with mTLS on every transport,
// in the same start, and refuses a caller with no client certificate.
func TestNodePackage_ImageFirstStart(t *testing.T) {
	requireGate(t)
	n := startImageNode(t)
	anonymous := client{home: "/tmp"}

	if st := n.barrierStatus(t, anonymous, "grpc"); !st.Sealed || st.initialized() {
		t.Fatalf("the image did not start sealed and uninitialised on an empty volume: %+v", st)
	}
	if err := n.stat(n.adminCert()); err == nil {
		t.Fatal("a sealed node ran first boot: the admin certificate exists")
	}

	n.initImageBarrier(t, anonymous)
	n.serveEveryTransport(t)

	for _, transport := range transports {
		t.Run("no client certificate/"+transport, func(t *testing.T) {
			key, value := storedValue(transport)
			out, err := n.cli(t, anonymous, transport, "data", "get", "nodepackage", key, "--output", "json")
			if err == nil {
				t.Errorf("data get over %s was served:\n%s", transport, out)
			}
			if strings.Contains(strings.ReplaceAll(out, `\"`, `"`), value) || strings.Contains(out, base64Std(value)) {
				t.Errorf("data get over %s returned the value:\n%s", transport, out)
			}
		})
	}
}

// TestNodePackage_ImageRestartKeepsState: a restarted image node comes back on
// its volume as the same node. It is initialised and, holding no seal
// credential, sealed; after the unseal its administrator's certificate is the
// one first boot issued and every value written before the restart is read
// back over the transport that wrote it.
func TestNodePackage_ImageRestartKeepsState(t *testing.T) {
	requireGate(t)
	n := startImageNode(t)
	anonymous := client{home: "/tmp"}

	n.barrierStatus(t, anonymous, "grpc") // the sealed window serves
	n.initImageBarrier(t, anonymous)
	n.serveEveryTransport(t)
	adminCert := docker(t, dockerTimeout, "exec", n.container, "cat", n.adminCert())

	n.restartContainer(t)
	if st := n.barrierStatus(t, anonymous, "rest"); !st.Sealed || !st.initialized() || st.Strategy != "passphrase" {
		t.Fatalf("after a restart the barrier is %+v; want initialised and sealed under passphrase", st)
	}
	if out, err := n.cli(t, anonymous, "rest", "barrier", "unseal", "--passphrase", testPassphrase); err != nil {
		t.Fatalf("barrier unseal over REST: %v\noutput:\n%s", err, out)
	}

	for _, transport := range transports {
		t.Run("after the restart/"+transport, func(t *testing.T) {
			n.login(t, transport)
			n.readBack(t, transport)
		})
	}
	if got := docker(t, dockerTimeout, "exec", n.container, "cat", n.adminCert()); got != adminCert {
		t.Error("the restart issued a new administrator certificate; first boot ran again")
	}
}

// manifestProbe returns the command of one probe of the Kubernetes manifest and
// the CA file that command verifies the server against.
func manifestProbe(t *testing.T, probe string) (command []string, caFile string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "deployments", "kubernetes", "statefulset.yaml"))
	if err != nil {
		t.Fatalf("read the manifest: %v", err)
	}
	type container map[string]any
	var manifest struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []container `yaml:"containers"`
				} `yaml:"spec"`
			} `yaml:"template"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("decode the manifest: %v", err)
	}
	containers := manifest.Spec.Template.Spec.Containers
	if len(containers) != 1 {
		t.Fatalf("the manifest has %d containers, want 1", len(containers))
	}
	text, err := yaml.Marshal(containers[0][probe])
	if err != nil {
		t.Fatalf("encode %s: %v", probe, err)
	}
	var decoded struct {
		Exec struct {
			Command []string `yaml:"command"`
		} `yaml:"exec"`
	}
	if err := yaml.Unmarshal(text, &decoded); err != nil {
		t.Fatalf("decode %s: %v", probe, err)
	}
	command = decoded.Exec.Command
	for _, arg := range command {
		if file, ok := strings.CutPrefix(arg, "SSL_CERT_FILE="); ok {
			caFile = file
		}
	}
	if len(command) == 0 || caFile == "" {
		t.Fatalf("%s runs %q, want a command that names its CA file", probe, command)
	}
	return command, caFile
}

// TestNodePackage_ImageAnswersTheProbeWhileSealed: the startup and liveness
// commands of the Kubernetes manifest, run in the released image, succeed while
// the node waits for its operator and again once it has booted in full. They
// fail as long as the CA they name does not verify the node's certificate.
func TestNodePackage_ImageAnswersTheProbeWhileSealed(t *testing.T) {
	requireGate(t)
	n := startImageNode(t)
	anonymous := client{home: "/tmp"}
	probes := []string{"startupProbe", "livenessProbe"}
	run := func(command []string) (string, error) {
		return tryDocker(dockerTimeout, append([]string{"exec", n.container}, command...)...)
	}

	if st := n.barrierStatus(t, anonymous, "rest"); !st.Sealed {
		t.Fatalf("the image did not start sealed: %+v", st)
	}
	for _, probe := range probes {
		command, _ := manifestProbe(t, probe)
		if out, err := run(command); err == nil || !strings.Contains(out, "certificate verify failed") {
			t.Errorf("%s without its CA: err = %v, want a refused certificate\noutput:\n%s", probe, err, out)
		}
	}

	// The pod mounts the CA from a Secret. Here it is the node's own CA.
	chain := docker(t, dockerTimeout, "exec", n.container, "cat", n.caPath())
	for _, probe := range probes {
		command, caFile := manifestProbe(t, probe)
		// Readable by all: the image runs as a non-root user.
		mount := filepath.Join(t.TempDir(), "mount")
		if err := os.Mkdir(mount, 0o755); err != nil {
			t.Fatalf("make the CA directory: %v", err)
		}
		if err := os.WriteFile(filepath.Join(mount, filepath.Base(caFile)), []byte(chain+"\n"), 0o644); err != nil {
			t.Fatalf("write the CA: %v", err)
		}
		if err := n.stat(filepath.Dir(caFile)); err != nil {
			docker(t, dockerTimeout, "cp", mount, n.container+":"+filepath.Dir(caFile))
		}
		if out, err := run(command); err != nil {
			t.Errorf("%s while sealed: %v\noutput:\n%s", probe, err, out)
		}
	}
	if st := n.barrierStatus(t, anonymous, "rest"); !st.Sealed {
		t.Fatalf("the node was unsealed while the probes ran: %+v", st)
	}

	n.initImageBarrier(t, anonymous)
	n.login(t, "rest") // served by the full boot alone
	for _, probe := range probes {
		command, _ := manifestProbe(t, probe)
		if out, err := run(command); err != nil {
			t.Errorf("%s after the unseal: %v\noutput:\n%s", probe, err, out)
		}
	}
}
