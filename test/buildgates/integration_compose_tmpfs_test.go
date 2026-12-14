// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package buildgates

import (
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// integrationCompose is the part of the integration compose file the data
// volume gate reads.
type integrationCompose struct {
	Services map[string]struct {
		Environment []string `yaml:"environment"`
		Volumes     []string `yaml:"volumes"`
		Tmpfs       []string `yaml:"tmpfs"`
	} `yaml:"services"`
	Volumes map[string]*struct {
		Driver     string            `yaml:"driver"`
		DriverOpts map[string]string `yaml:"driver_opts"`
	} `yaml:"volumes"`
}

// nodeDataDirsOnDisk returns, for each service that sets
// QUICBAAS_STORAGE_DATA_DIR, the data directory's mount when it is not
// memory-backed: a host path, an undeclared volume, or a named volume
// whose driver_opts are not type tmpfs. A data directory with no mount at
// all is reported too: it sits on the container's writable layer, which is
// the runner's disk.
func nodeDataDirsOnDisk(compose integrationCompose) []string {
	var onDisk []string
	for name, svc := range compose.Services {
		dataDir := ""
		for _, env := range svc.Environment {
			if v, ok := strings.CutPrefix(env, "QUICBAAS_STORAGE_DATA_DIR="); ok {
				dataDir = v
			}
		}
		if dataDir == "" {
			continue
		}
		mount := ""
		for _, tmpfs := range svc.Tmpfs {
			if strings.SplitN(tmpfs, ":", 2)[0] == dataDir {
				mount = "tmpfs"
			}
		}
		for _, vol := range svc.Volumes {
			parts := strings.Split(vol, ":")
			if len(parts) >= 2 && parts[1] == dataDir {
				mount = parts[0]
			}
		}
		switch {
		case mount == "tmpfs":
			continue
		case mount == "":
			onDisk = append(onDisk, name+": "+dataDir+" has no memory-backed mount")
			continue
		}
		decl, declared := compose.Volumes[mount]
		if !declared || decl == nil || decl.DriverOpts["type"] != "tmpfs" {
			onDisk = append(onDisk, name+": "+dataDir+" on "+mount)
		}
	}
	sort.Strings(onDisk)
	return onDisk
}

// TestIntegrationNodeDataIsMemoryBacked guards #3465: every integration node
// keeps its data and WAL on tmpfs, so the cost of a replicated, durable
// write does not depend on how fast the runner's disk syncs.
func TestIntegrationNodeDataIsMemoryBacked(t *testing.T) {
	var compose integrationCompose
	if err := yaml.Unmarshal([]byte(readFile(t, integrationComposePath)), &compose); err != nil {
		t.Fatalf("parse %s: %v", integrationComposePath, err)
	}
	nodes := 0
	for _, svc := range compose.Services {
		for _, env := range svc.Environment {
			if strings.HasPrefix(env, "QUICBAAS_STORAGE_DATA_DIR=") {
				nodes++
			}
		}
	}
	if nodes == 0 {
		t.Fatalf("%s: no service sets QUICBAAS_STORAGE_DATA_DIR", integrationComposePath)
	}
	if onDisk := nodeDataDirsOnDisk(compose); len(onDisk) > 0 {
		t.Errorf("%s: node data on the runner's disk, so each write waits on its sync:\n%s",
			integrationComposePath, strings.Join(onDisk, "\n"))
	}
}

func TestNodeDataDirsOnDiskFindsDiskMounts(t *testing.T) {
	const text = `
services:
  mem:
    environment: [QUICBAAS_STORAGE_DATA_DIR=/data]
    volumes: [mem-data:/data]
  tmp:
    environment: [QUICBAAS_STORAGE_DATA_DIR=/data]
    tmpfs: [/data]
  disk:
    environment: [QUICBAAS_STORAGE_DATA_DIR=/data]
    volumes: [disk-data:/data]
  bind:
    environment: [QUICBAAS_STORAGE_DATA_DIR=/data]
    volumes: [./data:/data]
  layer:
    environment: [QUICBAAS_STORAGE_DATA_DIR=/data]
  other:
    volumes: [disk-data:/data]
volumes:
  mem-data:
    driver: local
    driver_opts: {type: tmpfs, device: tmpfs}
  disk-data:
    driver: local
`
	var compose integrationCompose
	if err := yaml.Unmarshal([]byte(text), &compose); err != nil {
		t.Fatal(err)
	}
	got := nodeDataDirsOnDisk(compose)
	want := []string{
		"bind: /data on ./data",
		"disk: /data on disk-data",
		"layer: /data has no memory-backed mount",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("nodeDataDirsOnDisk = %q, want %q", got, want)
	}
}
