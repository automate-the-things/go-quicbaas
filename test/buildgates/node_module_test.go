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
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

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

// TestNodeModuleClusterConfigIsAccepted: the render of a cluster member that
// `tofu test` compares with tests/testdata/cluster.yaml loads and validates
// as a daemon's configuration, with the raft and server.mode keys the cluster
// inputs name.
func TestNodeModuleClusterConfigIsAccepted(t *testing.T) {
	file := filepath.Join(repoRoot, "deployments", "opentofu", "modules", "node", "tests", "testdata", "cluster.yaml")
	// The image names the data directory in its environment.
	data := t.TempDir()
	t.Setenv("QUICBAAS_STORAGE_DATA_DIR", data)
	t.Setenv("QUICBAAS_STORAGE_WAL_DIR", data)
	cfg, err := config.LoadFromFile(file)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if cfg.Server.Mode != config.ServerModeCluster {
		t.Errorf("server.mode = %q, want %q", cfg.Server.Mode, config.ServerModeCluster)
	}
	r := cfg.Raft
	if r.NodeID != 2 || r.DeploymentID != 42 || r.RaftAddress != "node-2:63001" || r.Join {
		t.Errorf("raft node_id %d, deployment_id %d, raft_address %q, join %v: not the inputs of the render",
			r.NodeID, r.DeploymentID, r.RaftAddress, r.Join)
	}
	wantMembers := []string{"1=node-1:63001", "2=node-2:63001", "3=node-3:63001"}
	if !slices.Equal(r.JoinAddresses, wantMembers) {
		t.Errorf("raft.join_addresses = %q, want %q", r.JoinAddresses, wantMembers)
	}
	wantIdentities := []string{
		"1=spki:" + strings.Repeat("a1", 32),
		"2=spki:" + strings.Repeat("b2", 32),
		"3=spki:" + strings.Repeat("c3", 32),
	}
	if !slices.Equal(r.MemberIdentities, wantIdentities) {
		t.Errorf("raft.member_identities = %q, want %q", r.MemberIdentities, wantIdentities)
	}
	wantFiles := []string{"/etc/quicbaas/raft/node.crt", "/etc/quicbaas/raft/node.key", "/etc/quicbaas/raft/ca.crt"}
	if got := []string{r.TLSCertFile, r.TLSKeyFile, r.TLSCAFile}; !slices.Equal(got, wantFiles) {
		t.Errorf("raft TLS files = %q, want %q", got, wantFiles)
	}
	if cfg.Seal.Strategy != "auto" || cfg.IAM.SPIFFETrustDomain != "example.org" {
		t.Errorf("seal strategy %q, trust domain %q: not the module's", cfg.Seal.Strategy, cfg.IAM.SPIFFETrustDomain)
	}

	// Validation may want the Raft TLS files to exist: stand-ins for the ones
	// the host has at those paths.
	for _, path := range []*string{&cfg.Raft.TLSCertFile, &cfg.Raft.TLSKeyFile, &cfg.Raft.TLSCAFile} {
		*path = filepath.Join(data, filepath.Base(*path))
		if err := os.WriteFile(*path, nil, 0o600); err != nil {
			t.Fatalf("write %s: %v", *path, err)
		}
	}
	if err := config.Validate(cfg); err != nil {
		t.Fatalf("validate: %v", err)
	}
}

// TestNodeModuleDockerRootsIgnorePortOrder: the docker provider reads a
// container's ports back sorted by port number only, so 8080/tcp and 8080/udp
// of the node come back in either order. Every root of the node-package tests
// that publishes module.node.ports through a docker_container ignores that
// order and is replaced through a terraform_data that holds the module's ports.
// TestNodeModuleClusterRules: the node module keeps the rules that only a plan
// applies, so that losing one fails here, where no tofu is needed. A node of
// more than one member has a Raft listener, whose certificate the other
// members pin; a node of one has none, and nothing to join.
func TestNodeModuleClusterRules(t *testing.T) {
	dir := filepath.Join(repoRoot, "deployments", "opentofu", "modules", "node")
	blockRe := regexp.MustCompile(`(?m)^(?:variable|output)\s+"(\w+)"\s*\{`)
	for _, rule := range []struct{ file, block, want string }{
		{"variables.tf", "raft_tls_certificate_path", `condition = length(var.members) <= 1 || var.raft_tls_certificate_path != null error_message =`},
		{"variables.tf", "join", `condition = !var.join || length(var.members) > 1 error_message =`},
		{"variables.tf", "members", `condition = alltrue([ for address in values(var.members) : ` +
			`try(tonumber(regex(":([0-9]+)$", address)[0]) >= 1 && tonumber(regex(":([0-9]+)$", address)[0]) <= 65535, false) ]) error_message =`},
		{"outputs.tf", "raft_ports", `value = length(var.members) > 1 ? [`},
	} {
		t.Run(rule.block, func(t *testing.T) {
			blocks := tfBlocks(tfWithoutComments(readFile(t, filepath.Join(dir, rule.file))), blockRe)
			if got := strings.Join(strings.Fields(blocks[rule.block]), " "); !strings.Contains(got, rule.want) {
				t.Errorf("%s: %q does not hold %q", rule.file, rule.block, rule.want)
			}
		})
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
