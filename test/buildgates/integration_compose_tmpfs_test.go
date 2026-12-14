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
	"path"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// storageDirVars are the environment variables that place a node's
// replicated, durable state.
var storageDirVars = []string{"QUICBAAS_STORAGE_DATA_DIR", "QUICBAAS_STORAGE_WAL_DIR"}

// composeService is the part of a compose service the storage check reads.
type composeService struct {
	Environment []string `yaml:"environment"`
	Tmpfs       []string `yaml:"tmpfs"`
	Volumes     []string `yaml:"volumes"`
}

// mountTarget returns the container path of a short-syntax tmpfs entry
// ("/data" or "/data:size=1g") or volume entry ("name:/data[:ro]").
func mountTarget(entry string, volume bool) string {
	parts := strings.Split(entry, ":")
	if volume && len(parts) > 1 {
		return parts[1]
	}
	return parts[0]
}

// underMount reports whether dir is target or inside it.
func underMount(dir, target string) bool {
	dir, target = path.Clean(dir), path.Clean(target)
	return dir == target || strings.HasPrefix(dir, target+"/")
}

// storageOffTmpfs returns, for one service, each storage directory that is
// not on a tmpfs mount or that a volume mount shadows.
func storageOffTmpfs(svc composeService) []string {
	var bad []string
	for _, kv := range svc.Environment {
		name, dir, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		isStorage := false
		for _, v := range storageDirVars {
			isStorage = isStorage || name == v
		}
		if !isStorage {
			continue
		}
		onTmpfs := false
		for _, m := range svc.Tmpfs {
			onTmpfs = onTmpfs || underMount(dir, mountTarget(m, false))
		}
		onVolume := false
		for _, m := range svc.Volumes {
			onVolume = onVolume || underMount(dir, mountTarget(m, true))
		}
		if !onTmpfs || onVolume {
			bad = append(bad, name+"="+dir)
		}
	}
	return bad
}

// TestIntegrationNodesKeepStorageOnTmpfs: every node of the integration stack
// keeps its data and WAL on memory-backed storage, so a replicated write never
// waits on the runner's disk sync (issue #3465: on runners with a slow disk
// every cluster write took ~40x longer). No suite on this stack restarts a
// node and expects its data back; the SIGKILL durability proof runs on
// docker-compose.cluster.yml, which keeps its volumes.
func TestIntegrationNodesKeepStorageOnTmpfs(t *testing.T) {
	var doc struct {
		Services map[string]composeService `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, integrationComposePath)), &doc); err != nil {
		t.Fatalf("decode %s: %v", integrationComposePath, err)
	}
	nodes := 0
	for name, svc := range doc.Services {
		hasStorage := false
		for _, kv := range svc.Environment {
			hasStorage = hasStorage || strings.HasPrefix(kv, "QUICBAAS_STORAGE_DATA_DIR=")
		}
		if !hasStorage {
			continue
		}
		nodes++
		if bad := storageOffTmpfs(svc); len(bad) > 0 {
			t.Errorf("service %s keeps %v off tmpfs: every durable write then waits on the runner's disk", name, bad)
		}
	}
	if nodes == 0 {
		t.Fatal("no service of the integration compose sets QUICBAAS_STORAGE_DATA_DIR")
	}
}

func TestStorageOffTmpfsFindsDiskBackedStorage(t *testing.T) {
	env := []string{"QUICBAAS_STORAGE_DATA_DIR=/data", "QUICBAAS_STORAGE_WAL_DIR=/data/wal", "OTHER=/x"}
	cases := map[string]struct {
		svc  composeService
		want string
	}{
		"on tmpfs":         {svc: composeService{Environment: env, Tmpfs: []string{"/tmp", "/data"}, Volumes: []string{"certs:/etc/certs:ro"}}},
		"tmpfs options":    {svc: composeService{Environment: env, Tmpfs: []string{"/data:size=1g"}}},
		"on a volume":      {svc: composeService{Environment: env, Tmpfs: []string{"/tmp"}, Volumes: []string{"node1:/data"}}, want: "QUICBAAS_STORAGE_DATA_DIR=/data,QUICBAAS_STORAGE_WAL_DIR=/data/wal"},
		"volume shadows":   {svc: composeService{Environment: env, Tmpfs: []string{"/data"}, Volumes: []string{"wal:/data/wal"}}, want: "QUICBAAS_STORAGE_WAL_DIR=/data/wal"},
		"prefix not a dir": {svc: composeService{Environment: env, Tmpfs: []string{"/dat"}}, want: "QUICBAAS_STORAGE_DATA_DIR=/data,QUICBAAS_STORAGE_WAL_DIR=/data/wal"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := strings.Join(storageOffTmpfs(tc.svc), ","); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
