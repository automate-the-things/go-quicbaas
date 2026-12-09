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

const (
	oneStoreModulePath = "github.com/jeremyhahn/go-quicbaas"
	memoryStoreImport  = oneStoreModulePath + "/pkg/storage/memory"
	fileStoreImport    = oneStoreModulePath + "/pkg/storage/file"

	untaggedSet    = ""
	unitTagSet     = "hashicorpmetrics local canary otel l2_redis rest quic mcp rag codec_json raft vector timeseries"
	buildDaemonSet = "hashicorpmetrics local raft timeseries qrdb_ts vector qrdb_vector rag rest quic mcp " +
		"quicbaas_mqtt quicbaas_amqp quicbaas_stomp codec_json codec_yaml codec_toml codec_msgpack " +
		"codec_bson codec_cbor codec_protobuf gms_pure_go"
)

// TestBinariesLinkNoSecondStore pins the one-datastore rule: quicbaas and
// quicbaasd reach data only through the embedded go-qrdb node, and neither
// links a second store. It lists every package each binary links, the
// daemon with cgo off as build-daemon builds it and the CLI with cgo on, under
// each binary's tag sets, and refuses pkg/storage/memory and
// pkg/storage/file among them.
func TestBinariesLinkNoSecondStore(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	moduleRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	goTool := filepath.Join(build.Default.GOROOT, "bin", "go")

	type tagSet struct {
		name string
		tags string
	}
	binaries := []struct {
		name string
		cgo  string
		sets []tagSet
	}{
		{
			name: "quicbaasd",
			cgo:  "CGO_ENABLED=0",
			sets: []tagSet{
				{"untagged", untaggedSet},
				{"unit tags", unitTagSet},
				{"build-daemon tags", buildDaemonSet},
			},
		},
		{
			name: "quicbaas",
			cgo:  "CGO_ENABLED=1",
			sets: []tagSet{
				{"untagged", untaggedSet},
				{"unit tags", unitTagSet},
				{"build-cli tags", buildDaemonSet + " desktop production webkit2_41"},
			},
		},
	}
	for _, bin := range binaries {
		pkg := "./cmd/" + bin.name
		self := oneStoreModulePath + "/cmd/" + bin.name
		for _, set := range bin.sets {
			t.Run(bin.name+"/"+set.name, func(t *testing.T) {
				cmd := exec.Command(goTool, "list", "-deps", "-tags", set.tags, pkg)
				cmd.Dir = moduleRoot
				cmd.Env = append(os.Environ(), bin.cgo)
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("go list -deps %s: %v", pkg, err)
				}
				deps := strings.Fields(string(out))
				if !slices.Contains(deps, self) {
					t.Fatalf("go list did not list %s itself: %d packages", self, len(deps))
				}
				for _, store := range []string{memoryStoreImport, fileStoreImport} {
					if slices.Contains(deps, store) {
						t.Fatalf("%s links %s", bin.name, store)
					}
				}
			})
		}
	}
}
