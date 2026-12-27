// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package main

import (
	"go/build"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestBinariesLinkNoSecondStore pins the one-datastore rule: both binaries
// reach data only through the embedded go-qrdb node, and neither links a
// second store. It lists every package quicbaasd links (cgo off, as
// build-daemon builds it) and every package quicbaas links (cgo on, as the
// CLI builds it), untagged, under the unit tags and under the build tags,
// and refuses pkg/storage/memory and pkg/storage/file among them.
func TestBinariesLinkNoSecondStore(t *testing.T) {
	const module = "github.com/jeremyhahn/go-quicbaas"
	forbidden := []string{
		module + "/pkg/storage/memory",
		module + "/pkg/storage/file",
	}

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	moduleRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	goTool := filepath.Join(build.Default.GOROOT, "bin", "go")

	const unitTags = "hashicorpmetrics local canary otel l2_redis rest quic mcp rag codec_json raft vector timeseries"
	const daemonTags = "hashicorpmetrics local raft timeseries qrdb_ts vector qrdb_vector rag rest quic mcp " +
		"quicbaas_mqtt quicbaas_amqp quicbaas_stomp codec_json codec_yaml codec_toml codec_msgpack " +
		"codec_bson codec_cbor codec_protobuf gms_pure_go"

	type tagSet struct{ name, tags string }
	binaries := []struct {
		name, pkg, cgo string
		sets           []tagSet
	}{
		{"quicbaasd", "./cmd/quicbaasd", "0", []tagSet{
			{"untagged", ""},
			{"unit tags", unitTags},
			{"build-daemon tags", daemonTags},
		}},
		{"quicbaas", "./cmd/quicbaas", "1", []tagSet{
			{"untagged", ""},
			{"unit tags", unitTags},
			{"build-cli tags", daemonTags + " desktop production webkit2_41"},
		}},
	}

	for _, bin := range binaries {
		for _, set := range bin.sets {
			t.Run(bin.name+"/"+set.name, func(t *testing.T) {
				cmd := exec.Command(goTool, "list", "-deps", "-tags", set.tags, bin.pkg)
				cmd.Dir = moduleRoot
				cmd.Env = append(os.Environ(), "CGO_ENABLED="+bin.cgo)
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("go list -deps %s: %v", bin.pkg, err)
				}
				deps := strings.Fields(string(out))
				self := module + "/cmd/" + bin.name
				if !slices.Contains(deps, self) {
					t.Fatalf("go list did not list %s itself: %d packages", self, len(deps))
				}
				for _, pkg := range forbidden {
					if slices.Contains(deps, pkg) {
						t.Fatalf("%s links %s: a second store beside the embedded go-qrdb node", bin.name, pkg)
					}
				}
			})
		}
	}
}
