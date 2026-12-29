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
// the same OpenTofu release with the same checksums.
func TestOpenTofuPinsAgree(t *testing.T) {
	mk := readFile(t, filepath.Join(repoRoot, "pkg", "version", "toolchain.mk"))
	image := readFile(t, filepath.Join(repoRoot, "test", "integration", "Dockerfile"))
	for _, pin := range []struct{ mk, arg string }{
		{`OPENTOFU_VERSION := v`, `ARG TOFU_VERSION=`},
		{`OPENTOFU_SHA256_X86_64 := `, `ARG TOFU_SHA256_amd64=`},
		{`OPENTOFU_SHA256_AARCH64 := `, `ARG TOFU_SHA256_arm64=`},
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
