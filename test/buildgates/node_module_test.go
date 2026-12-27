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
