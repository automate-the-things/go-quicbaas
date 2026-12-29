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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// guestReadyTimeout bounds the guest's first boot: cloud-init installs the
	// container engine from the distribution and the unit starts the node.
	guestReadyTimeout = 20 * time.Minute
	// unitRestartTimeout bounds systemd's restart of a failed unit.
	unitRestartTimeout = 2 * time.Minute

	// unitContainer is the container the unit quicbaasd.service runs.
	unitContainer = "quicbaasd"
	// guestImageSerial names the second disk, which holds this build's image.
	guestImageSerial = "quicbaasimage"
	// guestDockerPort is where the test's vendor data has the guest's engine
	// listen, so that the docker helpers of this package drive it.
	guestDockerPort = 2375
)

// guest is a QEMU/KVM virtual machine of the pinned cloud image.
type guest struct {
	console string
	done    chan struct{}
	waitErr error
}

// requireKVM fails, and does not skip, a test that boots a guest where the
// machine has no KVM.
func requireKVM(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/dev/kvm"); err != nil {
		t.Fatalf("the cloud-init tests boot a cloud image under KVM: %v", err)
	}
}

// cloudImage returns the path of the pinned cloud image after checking it
// against the SHA-256 of the publisher's checksum file (pkg/version/toolchain.mk).
func cloudImage(t *testing.T) string {
	t.Helper()
	path, want := os.Getenv("NODE_CLOUD_IMAGE"), os.Getenv("NODE_CLOUD_IMAGE_SHA256")
	if path == "" || want == "" {
		t.Fatal("NODE_CLOUD_IMAGE and NODE_CLOUD_IMAGE_SHA256 are not set: run `make integration-test-node-package`")
	}
	f, err := os.Open(path) // #nosec G304 - test-controlled
	if err != nil {
		t.Fatalf("open the cloud image: %v", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatalf("read the cloud image: %v", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		t.Fatalf("the cloud image %s has SHA-256 %s, want the pinned %s", path, got, want)
	}
	return path
}

// renderUserData returns the node module's cloud_init_user_data for image,
// from a root that calls the module with its defaults.
func renderUserData(t *testing.T, image string) string {
	t.Helper()
	module := copyTofu(t, moduleDir, map[string]string{"image": image, "trust_domain": trustDomain})
	root := &tofuDir{program: module.program, dir: filepath.Join(filepath.Dir(module.dir), "cloud-init-root"), env: module.env}
	if err := os.Mkdir(root.dir, 0o750); err != nil {
		t.Fatalf("make the root: %v", err)
	}
	mainTF := `variable "image" { type = string }
variable "trust_domain" { type = string }
module "node" {
  source       = "../node"
  image        = var.image
  trust_domain = var.trust_domain
}
output "user_data" { value = module.node.cloud_init_user_data }
`
	if err := os.WriteFile(filepath.Join(root.dir, "main.tf"), []byte(mainTF), 0o600); err != nil {
		t.Fatalf("write the root: %v", err)
	}
	root.run(t, "init")
	root.run(t, "apply", "-auto-approve")
	out, err := root.try("output", "-raw", "user_data")
	if err != nil {
		t.Fatalf("tofu output: %v\noutput:\n%s", err, out)
	}
	return out
}

// vendorData is what the test adds to the guest, beside the user data it gets
// unchanged: the guest's engine also listens on guestDockerPort, and the unit
// loads this build's image from the second disk before it starts. bootcmd is
// a key the module's user data does not use, so the user data overrides none
// of it.
func vendorData() string {
	dockerDropIn := "[Service]\nExecStart=\nExecStart=/usr/bin/dockerd -H fd:// -H tcp://0.0.0.0:" +
		strconv.Itoa(guestDockerPort) + " --tls=false --containerd=/run/containerd/containerd.sock\n"
	unitDropIn := "[Service]\nExecStartPre=/bin/sh -c 'docker image inspect \"$$QUICBAAS_IMAGE\" >/dev/null 2>&1 || docker load -i /dev/disk/by-id/virtio-" +
		guestImageSerial + "'\n"
	write := func(dir, file, content string) string {
		return fmt.Sprintf("  - [sh, -c, \"mkdir -p %s && echo %s | base64 -d > %s/%s\"]\n",
			dir, base64.StdEncoding.EncodeToString([]byte(content)), dir, file)
	}
	return "#cloud-config\nbootcmd:\n" +
		write("/etc/systemd/system/docker.service.d", "test-tcp.conf", dockerDropIn) +
		write("/etc/systemd/system/quicbaasd.service.d", "test-image.conf", unitDropIn)
}

// serveSeed serves the NoCloud seed: the user data byte for byte, the vendor
// data and the instance's metadata. It returns the port.
func serveSeed(t *testing.T, userData string) int {
	t.Helper()
	docs := map[string]string{
		"/user-data":   userData,
		"/vendor-data": vendorData(),
		"/meta-data":   "instance-id: quicbaas-node-test\nlocal-hostname: quicbaas-node\n",
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for the seed: %v", err)
	}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		doc, ok := docs[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, doc)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

// freePort returns a TCP port of the loopback address that nothing listens on.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port
}

// qemuArgs returns the program and the machine arguments for this machine's
// architecture.
func qemuArgs(t *testing.T) (string, []string) {
	t.Helper()
	switch runtime.GOARCH {
	case "amd64":
		return "qemu-system-x86_64", []string{"-machine", "q35,accel=kvm", "-cpu", "host"}
	case "arm64":
		return "qemu-system-aarch64", []string{"-machine", "virt,accel=kvm", "-cpu", "host",
			"-bios", "/usr/share/qemu-efi-aarch64/QEMU_EFI.fd"}
	default:
		t.Fatalf("no cloud image is pinned for %s", runtime.GOARCH)
		return "", nil
	}
}

// bootGuest builds this build's released image, renders the module's user
// data for it and boots a guest of the pinned cloud image from that user
// data. The docker helpers of this package then drive the guest's engine.
// It returns the guest, the node the unit runs in it and the user data.
func bootGuest(t *testing.T) (*guest, *node, string) {
	t.Helper()
	requireGate(t)
	requireKVM(t)
	requireTofu(t)
	base := cloudImage(t)
	work := t.TempDir()

	image := buildReleasedImage(t)
	imageTar := filepath.Join(work, "image.tar")
	docker(t, imageBuildTimeout, "save", "--output", imageTar, image)
	userData := renderUserData(t, image)

	overlay := filepath.Join(work, "root.qcow2")
	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "qemu-img", "create", "-q", "-f", "qcow2", "-F", "qcow2", "-b", base, overlay, "20G").CombinedOutput(); err != nil { // #nosec G204 - test-controlled
		t.Fatalf("qemu-img create: %v: %s", err, out)
	}

	seedPort := serveSeed(t, userData)
	dockerPort := freePort(t)
	program, args := qemuArgs(t)
	g := &guest{console: filepath.Join(work, "console.log"), done: make(chan struct{})}
	args = append(args, "-smp", "2", "-m", "2048", "-display", "none", "-monitor", "none",
		"-serial", "file:"+g.console,
		"-drive", "file="+overlay+",if=virtio,format=qcow2",
		"-drive", "file="+imageTar+",if=virtio,format=raw,readonly=on,serial="+guestImageSerial,
		"-netdev", fmt.Sprintf("user,id=net0,hostfwd=tcp:127.0.0.1:%d-:%d", dockerPort, guestDockerPort),
		"-device", "virtio-net-pci,netdev=net0",
		"-smbios", fmt.Sprintf("type=1,serial=ds=nocloud;s=http://10.0.2.2:%d/", seedPort))
	cmd := exec.Command(program, args...) // #nosec G204 - test-controlled
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", program, err)
	}
	go func() {
		err := cmd.Wait()
		g.waitErr = fmt.Errorf("the guest stopped: %v", err)
		close(g.done)
	}()
	t.Cleanup(func() {
		g.dumpConsole(t)
		_ = cmd.Process.Kill()
		<-g.done
	})

	// From here on, docker means the guest's engine.
	t.Setenv("DOCKER_HOST", fmt.Sprintf("tcp://127.0.0.1:%d", dockerPort))
	n := newContainerNode()
	n.container = unitContainer
	g.waitFor(t, "the unit quicbaasd.service runs the node's container", guestReadyTimeout, func() (string, error) {
		return containerRunning(n.container)
	})
	n.watchContainer()
	return g, n, userData
}

// containerRunning reports the ID of the container when it runs.
func containerRunning(name string) (string, error) {
	out, err := tryDocker(dockerTimeout, "inspect", "--format", "{{.State.Running}} {{.Id}}", name)
	if err != nil {
		return out, err
	}
	running, id, _ := strings.Cut(out, " ")
	if running != "true" {
		return out, fmt.Errorf("the container %s is not running", name)
	}
	return id, nil
}

// waitFor retries fn until it succeeds, the guest stops or timeout passes, and
// fails the test with fn's last output.
func (g *guest) waitFor(t *testing.T, what string, timeout time.Duration, fn func() (string, error)) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		select {
		case <-g.done:
			t.Fatalf("%s: %v", what, g.waitErr)
		default:
		}
		out, err := fn()
		if err == nil {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s: %v\noutput:\n%s", what, timeout, err, out)
		}
		time.Sleep(retryInterval)
	}
}

// dumpConsole logs the tail of the guest's serial console when the test failed.
func (g *guest) dumpConsole(t *testing.T) {
	t.Helper()
	if !t.Failed() {
		return
	}
	out, err := os.ReadFile(g.console)
	if len(out) > 8192 {
		out = out[len(out)-8192:]
	}
	t.Logf("guest console tail (err=%v):\n%s", err, out)
}

// guestFile reads a file of the guest's root file system, as root, through a
// container of image.
func guestFile(t *testing.T, image, path string) string {
	t.Helper()
	out, err := exec.Command("docker", "run", "--rm", "--user", "0", "--entrypoint", "cat", // #nosec G204 - test-controlled
		"--volume", path+":/guest-file:ro", image, "/guest-file").Output()
	if err != nil {
		t.Fatalf("read %s in the guest: %v", path, err)
	}
	return string(out)
}

// TestNodePackage_ModuleCloudInit: a guest of a released cloud image, booted
// from the node module's cloud_init_user_data unchanged, installs the
// container engine, places the files and starts the unit, which runs the
// released image. With no TPM the node starts sealed; once unsealed over the
// API it serves with mTLS on every transport, with the CLI run on the host.
func TestNodePackage_ModuleCloudInit(t *testing.T) {
	_, n, userData := bootGuest(t)
	anonymous := client{home: "/tmp"}

	image := docker(t, dockerTimeout, "inspect", "--format", "{{.Config.Image}}", n.container)
	if got := guestFile(t, image, "/var/lib/cloud/instance/user-data.txt"); got != userData {
		t.Errorf("the guest's user data is not the module's rendering:\n%s\nwant:\n%s", got, userData)
	}
	for _, port := range []string{"8080/tcp", "8080/udp", "8888/tcp", "9090/tcp"} {
		if out, err := tryDocker(dockerTimeout, "port", n.container, port); err != nil || out == "" {
			t.Errorf("the unit does not publish port %s: %v: %s", port, err, out)
		}
	}

	if st := n.barrierStatus(t, anonymous, "grpc"); !st.Sealed || st.initialized() {
		t.Fatalf("the unit's node did not start sealed and uninitialised: %+v", st)
	}
	n.initImageBarrier(t, anonymous)
	n.serveEveryTransport(t)
}

// TestNodePackage_UnitRestartKeepsState: when the node's container fails, the
// unit's Restart=on-failure starts it again on the same volume. The node is
// initialised and sealed; after the unseal its administrator's certificate is
// the one first boot issued and every value written before is read back.
func TestNodePackage_UnitRestartKeepsState(t *testing.T) {
	g, n, _ := bootGuest(t)
	anonymous := client{home: "/tmp"}

	n.barrierStatus(t, anonymous, "grpc") // the sealed window serves
	n.initImageBarrier(t, anonymous)
	n.serveEveryTransport(t)
	adminCert := docker(t, dockerTimeout, "exec", n.container, "cat", n.adminCert())
	before, err := containerRunning(n.container)
	if err != nil {
		t.Fatalf("the node's container: %v: %s", err, before)
	}

	docker(t, dockerTimeout, "kill", n.container)
	<-n.done
	g.waitFor(t, "systemd restarts the failed unit", unitRestartTimeout, func() (string, error) {
		id, err := containerRunning(n.container)
		if err == nil && id == before {
			return id, fmt.Errorf("the killed container %s still runs", id)
		}
		return id, err
	})
	n.watchContainer()

	if st := n.barrierStatus(t, anonymous, "rest"); !st.Sealed || !st.initialized() || st.Strategy != "passphrase" {
		t.Fatalf("after the restart the barrier is %+v; want initialised and sealed under passphrase", st)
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
