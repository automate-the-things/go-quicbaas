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

package buildgates

import (
	"encoding/base64"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// TestNodeModuleRendersAcceptedConfig: the files `tofu test` compares the node
// module's render with (deployments/opentofu/modules/node/tests) load and
// validate as a daemon's configuration, with the values they name.
func TestNodeModuleRendersAcceptedConfig(t *testing.T) {
	dir := filepath.Join(repoRoot, "deployments", "opentofu", "modules", "node", "tests", "testdata")
	for file, wantCert := range map[string]string{
		"defaults.yaml": "",
		"tls.yaml":      "/etc/quicbaas/server.crt",
	} {
		t.Run(file, func(t *testing.T) {
			// The image names the data directory in its environment.
			data := t.TempDir()
			t.Setenv("QUICBAAS_STORAGE_DATA_DIR", data)
			t.Setenv("QUICBAAS_STORAGE_WAL_DIR", data)
			cfg, err := config.LoadFromFile(filepath.Join(dir, file))
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if cfg.Security.TLSCertFile != wantCert {
				t.Errorf("tls_cert_file = %q, want %q", cfg.Security.TLSCertFile, wantCert)
			}
			// Validation wants the TLS files to exist: stand-ins for the
			// ones the module places on the node.
			for _, path := range []*string{&cfg.Security.TLSCertFile, &cfg.Security.TLSKeyFile, &cfg.Security.TLSCAFile} {
				if *path == "" {
					continue
				}
				*path = filepath.Join(data, filepath.Base(*path))
				if err := os.WriteFile(*path, nil, 0o600); err != nil {
					t.Fatalf("write %s: %v", *path, err)
				}
			}
			if err := config.Validate(cfg); err != nil {
				t.Fatalf("validate: %v", err)
			}
			if cfg.IAM.SPIFFETrustDomain != "example.org" || cfg.Server.REST.Port != 8080 ||
				cfg.Server.GRPC.Port != 9090 || cfg.Server.MCP.Port != 8888 {
				t.Errorf("trust domain %q, ports %d %d %d: not the module's defaults", cfg.IAM.SPIFFETrustDomain,
					cfg.Server.REST.Port, cfg.Server.GRPC.Port, cfg.Server.MCP.Port)
			}
			if !cfg.Seal.Enabled || cfg.Seal.Strategy != "auto" {
				t.Errorf("seal enabled=%v strategy=%q, want auto", cfg.Seal.Enabled, cfg.Seal.Strategy)
			}
		})
	}
}

// TestOpenTofuPinsAgree: the toolchain image and the integration image install
// the same OpenTofu release; the toolchain image builds it from source, so only
// the integration image pins the release's checksums.
func TestOpenTofuPinsAgree(t *testing.T) {
	mk := readFile(t, filepath.Join(repoRoot, "pkg", "version", "toolchain.mk"))
	image := readFile(t, filepath.Join(repoRoot, "test", "integration", "Dockerfile"))
	for _, pin := range []struct{ mk, arg string }{
		{`OPENTOFU_VERSION := v`, `ARG TOFU_VERSION=`},
	} {
		value := func(body, prefix string) string {
			m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(prefix) + `(\S+)$`).FindStringSubmatch(body)
			if m == nil {
				t.Fatalf("no line %q", prefix)
			}
			return m[1]
		}
		if a, b := value(mk, pin.mk), value(image, pin.arg); a != b {
			t.Errorf("%s%s, but %s%s", pin.mk, a, pin.arg, b)
		}
	}
}

// The cloud-init user data and the host's unit.

// cloudInitFile is one entry of write_files in the module's user data.
type cloudInitFile struct {
	Path     string `yaml:"path"`
	Encoding string `yaml:"encoding"`
	Content  string `yaml:"content"`
}

// cloudInitFiles returns the files a user data text places, decoded.
func cloudInitFiles(userData string) ([]cloudInitFile, error) {
	var doc struct {
		WriteFiles []cloudInitFile `yaml:"write_files"`
	}
	if err := yaml.Unmarshal([]byte(userData), &doc); err != nil {
		return nil, err
	}
	for i, f := range doc.WriteFiles {
		if f.Encoding == "b64" {
			raw, err := base64.StdEncoding.DecodeString(f.Content)
			if err != nil {
				return nil, err
			}
			doc.WriteFiles[i].Content = string(raw)
		}
	}
	return doc.WriteFiles, nil
}

// cloudInitPrivateKeyFindings lists what puts a private key in user data: a
// placed file with PEM key text, or the template or its arguments naming the
// key input or the secret files.
func cloudInitPrivateKeyFindings(template, arguments, userData string) []string {
	var findings []string
	for what, text := range map[string]string{"the template": template, "the template's arguments": arguments} {
		if m := regexp.MustCompile(`private_key_pem|secret_`).FindString(text); m != "" {
			findings = append(findings, what+" names "+m)
		}
	}
	files, err := cloudInitFiles(userData)
	if err != nil {
		return append(findings, "the user data does not parse: "+err.Error())
	}
	for _, f := range files {
		if strings.Contains(f.Content, "PRIVATE KEY") || strings.HasSuffix(f.Path, ".key") {
			findings = append(findings, "the user data places a private key at "+f.Path)
		}
	}
	return findings
}

// TestNodeModuleUserDataHoldsNoPrivateKey: user data can be read through a
// cloud's metadata service, so the node module's cloud_init_user_data never
// carries a private key: its template and the values main.tf hands it name no
// key, and the rendered golden files place none.
func TestNodeModuleUserDataHoldsNoPrivateKey(t *testing.T) {
	module := filepath.Join(repoRoot, "deployments", "opentofu", "modules", "node")
	template := readFile(t, filepath.Join(module, "templates", "cloud-init.yaml.tftpl"))
	m := regexp.MustCompile(`(?s)cloud_init_user_data = templatefile\((.*?)\n  \}\)`).FindStringSubmatch(readFile(t, filepath.Join(module, "main.tf")))
	if m == nil {
		t.Fatal("main.tf renders no cloud_init_user_data with templatefile")
	}
	goldens, err := filepath.Glob(filepath.Join(module, "tests", "testdata", "cloud-init*.yaml"))
	if err != nil || len(goldens) == 0 {
		t.Fatalf("no golden user data in tests/testdata: %v", err)
	}
	for _, golden := range goldens {
		for _, finding := range cloudInitPrivateKeyFindings(template, m[1], readFile(t, golden)) {
			t.Errorf("%s: %s", filepath.Base(golden), finding)
		}
	}
}

// unitSealFindings lists the lines of a unit or environment file that name
// a seal variable.
func unitSealFindings(text string) []string {
	var findings []string
	for _, line := range strings.Split(text, "\n") {
		if regexp.MustCompile(`(?i)seal`).MatchString(line) {
			findings = append(findings, line)
		}
	}
	return findings
}

// TestNodeUnitNamesNoSealVariable: the host's unit starts the node with no
// seal credential. Neither deployments/node/quicbaasd.service nor the
// node.env the module renders names a seal variable, and the unit the user
// data places is that file byte for byte.
func TestNodeUnitNamesNoSealVariable(t *testing.T) {
	unit := readFile(t, filepath.Join(repoRoot, "deployments", "node", "quicbaasd.service"))
	for _, line := range unitSealFindings(unit) {
		t.Errorf("quicbaasd.service names a seal variable: %q", line)
	}
	golden := filepath.Join(repoRoot, "deployments", "opentofu", "modules", "node", "tests", "testdata", "cloud-init.yaml")
	files, err := cloudInitFiles(readFile(t, golden))
	if err != nil {
		t.Fatalf("parse %s: %v", golden, err)
	}
	placed := map[string]string{}
	for _, f := range files {
		placed[f.Path] = f.Content
	}
	if got, ok := placed["/etc/systemd/system/quicbaasd.service"]; !ok || got != unit {
		t.Errorf("the user data places a unit other than deployments/node/quicbaasd.service (placed: %v)", ok)
	}
	env, ok := placed["/etc/quicbaas/node.env"]
	if !ok || !strings.Contains(env, "QUICBAAS_IMAGE=") {
		t.Fatal("the user data places no node.env that names the image")
	}
	for _, line := range unitSealFindings(env) {
		t.Errorf("node.env names a seal variable: %q", line)
	}
}

// TestNodeModuleDockerRootsIgnorePortOrder: the docker provider reads a
// container's ports back sorted by port number only, so 8080/tcp and 8080/udp
// of the node come back in either order. Every root of the node-package tests
// that publishes module.node.ports through a docker_container ignores that
// order and is replaced through a terraform_data that holds the module's ports.
// TestNodePackageGuestTestsCarryTheKVMTag: the standard integration shard runs
// test/integration/node-package with the tag integration in a container that
// has no /dev/kvm. So every test file there that calls requireKVM builds only
// with the tag node_kvm as well, and make integration-test-node-package, which
// runs those tests, sets both.
func TestNodePackageGuestTestsCarryTheKVMTag(t *testing.T) {
	const pkg = "test/integration/node-package"
	files, err := filepath.Glob(filepath.Join(repoRoot, filepath.FromSlash(pkg), "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	callRe := regexp.MustCompile(`(?m)^\s+requireKVM\(`)
	found := 0
	for _, file := range files {
		if !callRe.MatchString(readFile(t, file)) {
			continue
		}
		found++
		rel := pkg + "/" + filepath.Base(file)
		expr := buildConstraint(t, rel)
		if expr == nil || expr.Eval(func(tag string) bool { return tag != "node_kvm" }) {
			t.Errorf("%s boots a guest and builds without the tag node_kvm", rel)
			continue
		}
		if !expr.Eval(func(tag string) bool { return tag == "integration" || tag == "node_kvm" }) {
			t.Errorf("%s does not build with the tags integration and node_kvm", rel)
		}
	}
	if found == 0 {
		t.Fatalf("no test file of %s calls requireKVM", pkg)
	}

	recipe := regexp.MustCompile(`(?m)^integration-test-node-package:.*\n((?:\t.*\n)+)`).
		FindStringSubmatch(readFile(t, filepath.Join(repoRoot, "Makefile")))
	if recipe == nil {
		t.Fatal("the Makefile has no recipe integration-test-node-package")
	}
	if !regexp.MustCompile(`go test [^\n]*-tags 'integration node_kvm' [^\n]*\./` + pkg + `/`).MatchString(recipe[1]) {
		t.Errorf("make integration-test-node-package does not run ./%s with -tags 'integration node_kvm'", pkg)
	}
}

func TestNodeModuleDockerRootsIgnorePortOrder(t *testing.T) {
	dir := filepath.Join(repoRoot, "test", "integration", "node-package", "testdata")
	containerRe := regexp.MustCompile(`(?m)^resource\s+"docker_container"\s+"(\w+)"\s*\{`)
	holderRe := regexp.MustCompile(`(?m)^resource\s+"terraform_data"\s+"(\w+)"\s*\{`)
	publishesRe := regexp.MustCompile(`(?m)^\s*for_each\s*=\s*module\.node\.ports\s*$`)
	holdsRe := regexp.MustCompile(`(?m)^\s*input\s*=\s*module\.node\.ports\s*$`)
	ignoresRe := regexp.MustCompile(`(?m)^\s*ignore_changes\s*=\s*\[[^\]]*\bports\b[^\]]*\]`)
	triggersRe := regexp.MustCompile(`(?m)^\s*replace_triggered_by\s*=\s*\[([^\]]*)\]`)
	found := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".tf" {
			return err
		}
		body := tfWithoutComments(readFile(t, path))
		holders := map[string]bool{}
		for name, block := range tfBlocks(body, holderRe) {
			holders[name] = holdsRe.MatchString(block)
		}
		for name, block := range tfBlocks(body, containerRe) {
			if !publishesRe.MatchString(block) {
				continue
			}
			found++
			where := path + ": docker_container." + name
			if !ignoresRe.MatchString(block) {
				t.Errorf("%s does not ignore changes of its ports", where)
			}
			replaced := false
			if m := triggersRe.FindStringSubmatch(block); m != nil {
				for _, ref := range strings.Split(m[1], ",") {
					holder, ok := strings.CutPrefix(strings.TrimSpace(ref), "terraform_data.")
					replaced = replaced || ok && holders[holder]
				}
			}
			if !replaced {
				t.Errorf("%s is not replaced through a terraform_data whose input is module.node.ports", where)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	if found == 0 {
		t.Fatalf("no root under %s publishes module.node.ports through a docker_container", dir)
	}
}

// tfWithoutComments drops the lines of OpenTofu code that are only a comment.
func tfWithoutComments(body string) string {
	lines := strings.Split(body, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "//") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// tfBlocks returns, by name, the bodies of the blocks whose header header
// matches; the header's first group is the name and it ends with the opening brace.
func tfBlocks(body string, header *regexp.Regexp) map[string]string {
	blocks := map[string]string{}
	for _, m := range header.FindAllStringSubmatchIndex(body, -1) {
		depth, end := 1, m[1]
		for ; end < len(body) && depth > 0; end++ {
			switch body[end] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		blocks[body[m[2]:m[3]]] = body[m[1]:end]
	}
	return blocks
}
