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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

const (
	// tofuTimeout bounds one tofu command, the download of the docker provider
	// by `tofu init` included.
	tofuTimeout = 5 * time.Minute

	moduleDir     = "deployments/opentofu/modules/node"
	dockerRootDir = "test/integration/node-package/testdata/docker"

	// Where the module places what it is given.
	moduleCAPath   = "/etc/quicbaas/ca.crt"
	moduleSeedPath = "/etc/quicbaas/seed"
)

// tofuDir is a directory of the repository's OpenTofu code, copied so that a
// run leaves no state and no provider in the repository.
type tofuDir struct {
	program string
	dir     string
	env     []string
}

// requireTofu returns the path of the tofu program. The two docker tests call
// it first, so that a missing program fails them before an image is built.
func requireTofu(t *testing.T) string {
	t.Helper()
	program, err := exec.LookPath("tofu")
	if err != nil {
		t.Fatalf("the tofu program (OpenTofu) is not installed; the node module tests run it: %v", err)
	}
	return program
}

// copyTofu copies the module and the docker root into a new directory, at the
// paths they have in the repository, and returns the one at dir. vars are the
// input variables; they travel in the environment, so that no key is in an
// argument or a file.
func copyTofu(t *testing.T, dir string, vars map[string]string) *tofuDir {
	t.Helper()
	program := requireTofu(t)
	work := t.TempDir()
	repo := filepath.Join("..", "..", "..")
	for _, from := range []string{moduleDir, dockerRootDir} {
		if err := os.CopyFS(filepath.Join(work, from), os.DirFS(filepath.Join(repo, from))); err != nil {
			t.Fatalf("copy %s: %v", from, err)
		}
	}
	env := append(os.Environ(), "TF_IN_AUTOMATION=1", "TF_INPUT=0", "TF_DATA_DIR="+t.TempDir())
	for name, value := range vars {
		env = append(env, "TF_VAR_"+name+"="+value)
	}
	return &tofuDir{program: program, dir: filepath.Join(work, dir), env: env}
}

// try runs one tofu command and returns its output.
func (d *tofuDir) try(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tofuTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.program, append([]string{args[0], "-no-color"}, args[1:]...)...) // #nosec G204 - test-controlled
	cmd.Dir = d.dir
	cmd.Env = d.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (d *tofuDir) run(t *testing.T, args ...string) string {
	t.Helper()
	out, err := d.try(args...)
	if err != nil {
		t.Fatalf("tofu %s: %v\noutput:\n%s", args[0], err, out)
	}
	return out
}

// startModuleNode applies the docker root, which starts image from the node
// module's outputs, and returns the root and the node. vars are the root's
// variables next to the name, the image and the trust domain.
func startModuleNode(t *testing.T, image string, vars map[string]string) (*tofuDir, *node) {
	t.Helper()
	n := newContainerNode(image)
	all := map[string]string{"name": n.container, "image": image, "trust_domain": trustDomain}
	for name, value := range vars {
		all[name] = value
	}
	root := copyTofu(t, dockerRootDir, all)
	root.run(t, "init")
	t.Cleanup(func() {
		n.dumpContainerLog(t)
		root.destroy(t, n)
	})
	root.run(t, "apply", "-auto-approve")
	n.watchContainer()
	return root, n
}

// destroy removes what the root made and fails the test when something of it
// is left. What is left is then removed without tofu.
func (d *tofuDir) destroy(t *testing.T, n *node) {
	t.Helper()
	if out, err := d.try("destroy", "-auto-approve"); err != nil {
		t.Errorf("tofu destroy: %v\noutput:\n%s", err, out)
	}
	if out := docker(t, dockerTimeout, "ps", "--all", "--quiet", "--filter", "name="+n.container); out != "" {
		t.Errorf("tofu destroy left the container %s", n.container)
		docker(t, dockerTimeout, "rm", "--force", "--volumes", n.container)
	}
	if out := docker(t, dockerTimeout, "volume", "ls", "--quiet", "--filter", "name="+n.container); out != "" {
		t.Errorf("tofu destroy left the volume %s", out)
		docker(t, dockerTimeout, append([]string{"volume", "rm", "--force"}, strings.Fields(out)...)...)
	}
}

// TestNodePackage_ModuleRender: `tofu test` of the node module. Its golden
// files are what test/buildgates loads with the daemon's configuration loader.
func TestNodePackage_ModuleRender(t *testing.T) {
	requireGate(t)
	module := copyTofu(t, moduleDir, nil)
	module.run(t, "init")
	module.run(t, "test")
}

// TestNodePackage_ModuleDocker: the released image, started by the docker
// provider from the node module's outputs, serves with mTLS on every
// transport under the certificate the module was given. A second plan reports
// no change, a plan with another port of the module replaces the container,
// and destroying the root removes the container and its volume.
func TestNodePackage_ModuleDocker(t *testing.T) {
	requireGate(t)
	requireTofu(t)
	ca, cert, key := newServingCertificate(t)
	seed := base64Std("\x00\xff signed seed, byte for byte\r\n\x80")
	root, n := startModuleNode(t, buildReleasedImage(t), map[string]string{
		"tls_ca_pem":          ca,
		"tls_certificate_pem": cert,
		"tls_private_key_pem": key,
		"seed_base64":         seed,
	})
	n.ca = moduleCAPath
	anonymous := client{home: "/tmp"}

	if st := n.barrierStatus(t, anonymous, "grpc"); !st.Sealed || st.initialized() {
		t.Fatalf("the module's node did not start sealed and uninitialised on an empty volume: %+v", st)
	}
	n.initImageBarrier(t, anonymous)
	n.serveEveryTransport(t)

	if got := docker(t, dockerTimeout, "exec", n.container, "base64", "-w", "0", moduleSeedPath); got != seed {
		t.Errorf("the seed in the container is %q (base64), want %q", got, seed)
	}
	for _, port := range []string{"8080/tcp", "8080/udp", "8888/tcp", "9090/tcp"} {
		if out, err := tryDocker(dockerTimeout, "port", n.container, port); err != nil || !strings.HasPrefix(out, "127.0.0.1:") {
			t.Errorf("port %s is not published on the loopback address: %v: %s", port, err, out)
		}
	}

	// Exit code 0 is an empty plan, 2 a plan with changes.
	if out, err := root.try("plan", "-detailed-exitcode"); err != nil {
		t.Errorf("a second plan is not empty: %v\noutput:\n%s", err, out)
	}

	// The container ignores the order the provider reads its ports in; a
	// changed port of the module still replaces it, through the ports resource.
	out, err := root.try("plan", "-detailed-exitcode", "-var", "mcp_port=8889")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Errorf("a plan with another MCP port: %v, want exit code 2\noutput:\n%s", err, out)
	}
	if !strings.Contains(out, "# docker_container.node will be replaced due to changes in replace_triggered_by") {
		t.Errorf("a plan with another MCP port does not replace the container through the ports resource:\n%s", out)
	}
}

// TestNodePackage_ModuleCreatesNothingInPlatform: a node started from the
// module holds the tenants, users and roles of a node started without it.
func TestNodePackage_ModuleCreatesNothingInPlatform(t *testing.T) {
	requireGate(t)
	requireTofu(t)
	image := buildReleasedImage(t)
	_, module := startModuleNode(t, image, nil)
	plain := startNodeOfImage(t, image)
	anonymous := client{home: "/tmp"}
	for _, n := range []*node{module, plain} {
		n.barrierStatus(t, anonymous, "grpc") // the sealed window serves
		n.initImageBarrier(t, anonymous)
		n.login(t, "rest")
	}

	for _, kind := range []string{"tenant", "user", "role"} {
		t.Run(kind, func(t *testing.T) {
			got, want := module.platformRecords(t, kind), plain.platformRecords(t, kind)
			if len(want) == 0 {
				t.Fatalf("a node started without the module lists no %s: nothing to compare with", kind)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s records of the module's node:\n%s\nwant those of a node started without it:\n%s",
					kind, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// platformRecords is what `quicbaas iam <kind> list` returns to the
// administrator, one JSON text per record, sorted, without what differs
// between any two nodes: the times, and the generated ID of a user. It reads
// over REST: role administration has no gRPC grant.
func (n *node) platformRecords(t *testing.T, kind string) []string {
	t.Helper()
	out, err := n.cli(t, n.admin(), "rest", "iam", kind, "list", "--output", "json", "--log-level", "error")
	if err != nil {
		t.Fatalf("iam %s list over REST: %v\noutput:\n%s", kind, err, out)
	}
	var records []map[string]any
	start := strings.Index(out, "[")
	if start < 0 {
		err = errors.New("no JSON array in the output")
	} else {
		err = json.Unmarshal([]byte(out[start:]), &records)
	}
	if err != nil {
		t.Fatalf("iam %s list over REST: %v\noutput:\n%s", kind, err, out)
	}
	texts := make([]string, 0, len(records))
	for _, record := range records {
		delete(record, "created_at")
		delete(record, "updated_at")
		if kind == "user" {
			delete(record, "id")
		}
		text, err := json.Marshal(record)
		if err != nil {
			t.Fatalf("encode a %s record: %v", kind, err)
		}
		texts = append(texts, string(text))
	}
	sort.Strings(texts)
	return texts
}

// newServingCertificate makes a CA and a serving certificate for the loopback
// address under it, and returns the PEM text of both and of the key.
func newServingCertificate(t *testing.T) (ca, cert, key string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the CA key: %v", err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate the serving key: %v", err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "node-package test CA"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "node-package test node"},
		NotBefore:    caTemplate.NotBefore,
		NotAfter:     caTemplate.NotAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create the CA certificate: %v", err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caTemplate, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create the serving certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatalf("encode the serving key: %v", err)
	}
	text := func(kind string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	return text("CERTIFICATE", caDER), text("CERTIFICATE", leafDER), text("EC PRIVATE KEY", keyDER)
}
