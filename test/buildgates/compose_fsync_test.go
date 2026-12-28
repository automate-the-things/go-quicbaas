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
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// noSyncVar is the qrdb opt-in that skips fsync on every write
// (pkg/server/qrdb_node.go). It stays for local benchmarks, but an
// integration compose file that sets it makes the SIGKILL durability tests
// (#2516) pass without proving anything.
const noSyncVar = "QRDB_NOSYNC_WRITES"

// noSyncLines returns "file:line: text" for every non-comment line of a
// compose file that sets QRDB_NOSYNC_WRITES.
func noSyncLines(name, content string) []string {
	var found []string
	for i, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || !strings.Contains(trimmed, noSyncVar) {
			continue
		}
		found = append(found, fmt.Sprintf("%s:%d: %s", name, i+1, trimmed))
	}
	return found
}

// integrationComposeFiles lists every docker-compose*.yml under
// test/integration (recursively) and at the repository root.
func integrationComposeFiles(t *testing.T) []string {
	t.Helper()
	isCompose := func(name string) bool {
		return strings.HasPrefix(name, "docker-compose") &&
			(strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml"))
	}
	var files []string
	root := filepath.Join(repoRoot, "test", "integration")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && isCompose(d.Name()) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	entries, err := os.ReadDir(repoRoot)
	if err != nil {
		t.Fatalf("read %s: %v", repoRoot, err)
	}
	for _, e := range entries {
		if !e.IsDir() && isCompose(e.Name()) {
			files = append(files, filepath.Join(repoRoot, e.Name()))
		}
	}
	return files
}

// TestIntegrationComposeFilesKeepFsync fails when any integration compose
// file turns qrdb fsync off again (#2516).
func TestIntegrationComposeFilesKeepFsync(t *testing.T) {
	files := integrationComposeFiles(t)
	if len(files) == 0 {
		t.Fatal("found no docker-compose*.yml under test/integration or the repository root")
	}
	for _, path := range files {
		for _, hit := range noSyncLines(path, readFile(t, path)) {
			t.Errorf("compose file turns fsync off (%s): %s", noSyncVar, hit)
		}
	}
}

// TestNoSyncLinesFindsTheOptIn proves the gate detects the variable in both
// compose environment forms and ignores it in a comment.
func TestNoSyncLinesFindsTheOptIn(t *testing.T) {
	fixture := strings.Join([]string{
		"services:",
		"  node1:",
		"    environment:",
		"      - QRDB_NOSYNC_WRITES=1",
		"      # QRDB_NOSYNC_WRITES=1 was removed for #2516",
		"  node2:",
		"    environment:",
		"      QRDB_NOSYNC_WRITES: \"true\"",
	}, "\n")
	got := noSyncLines("fixture.yml", fixture)
	want := []string{
		"fixture.yml:4: - QRDB_NOSYNC_WRITES=1",
		"fixture.yml:8: QRDB_NOSYNC_WRITES: \"true\"",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("noSyncLines = %q, want %q", got, want)
	}
	if hits := noSyncLines("clean.yml", "services:\n  node1:\n    image: x\n"); len(hits) != 0 {
		t.Fatalf("noSyncLines on a clean file = %q, want none", hits)
	}
}

// storageDataDirVar is the node setting that names the directory holding a
// node's data and WAL.
const storageDataDirVar = "QUICBAAS_STORAGE_DATA_DIR"

// composeMount is one entry of a compose service's volumes list, in either the
// short ("source:target[:mode]") or the long syntax.
type composeMount struct {
	Type   string
	Source string
	Target string
}

// composeDataDirMounts maps each service of a compose file whose environment
// sets QUICBAAS_STORAGE_DATA_DIR to its data directory and to the mounts of
// that directory, from its tmpfs list (type "tmpfs") and its volumes.
func composeDataDirMounts(t *testing.T, path string) map[string][]composeMount {
	t.Helper()
	var doc struct {
		Services map[string]struct {
			Environment yaml.Node   `yaml:"environment"`
			Tmpfs       yaml.Node   `yaml:"tmpfs"`
			Volumes     []yaml.Node `yaml:"volumes"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, path)), &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	found := make(map[string][]composeMount)
	for name, svc := range doc.Services {
		dataDir := composeEnvValue(svc.Environment, storageDataDirVar)
		if dataDir == "" {
			continue
		}
		mounts := []composeMount{}
		for _, target := range composeTmpfsTargets(svc.Tmpfs) {
			if target == dataDir {
				mounts = append(mounts, composeMount{Type: "tmpfs", Target: target})
			}
		}
		for _, v := range svc.Volumes {
			m, err := parseComposeMount(v)
			if err != nil {
				t.Fatalf("%s: service %s: %v", path, name, err)
			}
			if m.Target == dataDir {
				mounts = append(mounts, m)
			}
		}
		found[name+" ("+dataDir+")"] = mounts
	}
	return found
}

// composeEnvValue returns the value of key in a compose environment, given as
// a list of KEY=value or as a mapping, or "" when it is not set.
func composeEnvValue(env yaml.Node, key string) string {
	switch env.Kind {
	case yaml.SequenceNode:
		for _, item := range env.Content {
			if k, v, ok := strings.Cut(item.Value, "="); ok && k == key {
				return v
			}
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(env.Content); i += 2 {
			if env.Content[i].Value == key {
				return env.Content[i+1].Value
			}
		}
	}
	return ""
}

// composeTmpfsTargets returns the directories of a service's tmpfs key, given
// as one path or a list, each path optionally followed by ":options".
func composeTmpfsTargets(tmpfs yaml.Node) []string {
	var entries []*yaml.Node
	switch tmpfs.Kind {
	case yaml.ScalarNode:
		entries = []*yaml.Node{&tmpfs}
	case yaml.SequenceNode:
		entries = tmpfs.Content
	}
	targets := make([]string, 0, len(entries))
	for _, e := range entries {
		target, _, _ := strings.Cut(e.Value, ":")
		targets = append(targets, target)
	}
	return targets
}

// parseComposeMount reads one volumes entry. A short-syntax source that is a
// path is a bind mount; any other source names a volume.
func parseComposeMount(v yaml.Node) (composeMount, error) {
	switch v.Kind {
	case yaml.ScalarNode:
		parts := strings.Split(v.Value, ":")
		if len(parts) < 2 {
			return composeMount{Type: "volume", Target: parts[0]}, nil
		}
		m := composeMount{Type: "volume", Source: parts[0], Target: parts[1]}
		if strings.HasPrefix(m.Source, ".") || strings.HasPrefix(m.Source, "/") || strings.HasPrefix(m.Source, "$") || strings.HasPrefix(m.Source, "~") {
			m.Type = "bind"
		}
		return m, nil
	case yaml.MappingNode:
		var m composeMount
		if err := v.Decode(&m); err != nil {
			return composeMount{}, err
		}
		return m, nil
	}
	return composeMount{}, fmt.Errorf("volumes entry at line %d is neither a string nor a mapping", v.Line)
}

// TestIntegrationComposeNodeDataOnTmpfs fails when a node of the integration
// stack keeps its data and WAL on the runner's disk again: every quorum write
// is synced, and a slow disk multiplied each one (#3465). The cluster stack,
// whose suite restarts nodes and expects their data back, must keep its data
// directories on disk.
func TestIntegrationComposeNodeDataOnTmpfs(t *testing.T) {
	integration := filepath.Join(repoRoot, "test", "integration", "docker-compose.integration.yml")
	nodes := composeDataDirMounts(t, integration)
	if len(nodes) == 0 {
		t.Fatalf("%s: no service sets %s", integration, storageDataDirVar)
	}
	tmpfsVolumes, err := composeTmpfsVolumes([]byte(readFile(t, integration)))
	if err != nil {
		t.Fatalf("parse %s: %v", integration, err)
	}
	for node, mounts := range nodes {
		if !dataMountOnTmpfs(mounts, tmpfsVolumes) {
			t.Errorf("%s: service %s mounts its data directory as %+v, want one mount of type tmpfs or of a volume whose driver_opts type is tmpfs", integration, node, mounts)
		}
	}

	cluster := filepath.Join(repoRoot, "test", "integration", "docker-compose.cluster.yml")
	nodes = composeDataDirMounts(t, cluster)
	if len(nodes) == 0 {
		t.Fatalf("%s: no service sets %s", cluster, storageDataDirVar)
	}
	for node, mounts := range nodes {
		if len(mounts) != 1 || (mounts[0].Type != "volume" && mounts[0].Type != "bind") {
			t.Errorf("%s: service %s mounts its data directory as %+v, want one volume or bind mount that survives a restart", cluster, node, mounts)
		}
	}
}

// composeTmpfsVolumes returns the top-level named volumes of a compose file
// that the local driver backs with tmpfs (driver_opts type: tmpfs), so a
// service may share one with another container and still keep its data off disk.
func composeTmpfsVolumes(compose []byte) (map[string]bool, error) {
	var doc struct {
		Volumes map[string]*struct {
			Driver     string            `yaml:"driver"`
			DriverOpts map[string]string `yaml:"driver_opts"`
		} `yaml:"volumes"`
	}
	if err := yaml.Unmarshal(compose, &doc); err != nil {
		return nil, fmt.Errorf("parse compose volumes: %w", err)
	}
	vols := make(map[string]bool)
	for name, v := range doc.Volumes {
		if v == nil || (v.Driver != "" && v.Driver != "local") {
			continue
		}
		if v.DriverOpts["type"] == "tmpfs" {
			vols[name] = true
		}
	}
	return vols, nil
}

// dataMountOnTmpfs reports whether a node's data directory is exactly one
// mount held in memory: a tmpfs mount, or a named volume in tmpfsVolumes.
func dataMountOnTmpfs(mounts []composeMount, tmpfsVolumes map[string]bool) bool {
	if len(mounts) != 1 {
		return false
	}
	switch mounts[0].Type {
	case "tmpfs":
		return true
	case "volume":
		return tmpfsVolumes[mounts[0].Source]
	default:
		return false
	}
}

func TestDataMountOnTmpfsRefusesDiskVolumes(t *testing.T) {
	compose := []byte(`
volumes:
  mem:
    driver: local
    driver_opts:
      type: tmpfs
      device: tmpfs
  disk:
    driver: local
  plain:
  other-driver:
    driver: nfs
    driver_opts:
      type: tmpfs
`)
	vols, err := composeTmpfsVolumes(compose)
	if err != nil {
		t.Fatalf("composeTmpfsVolumes: %v", err)
	}
	cases := []struct {
		name   string
		mounts []composeMount
		want   bool
	}{
		{"tmpfs mount", []composeMount{{Type: "tmpfs", Target: "/data"}}, true},
		{"tmpfs-backed volume", []composeMount{{Type: "volume", Source: "mem", Target: "/data"}}, true},
		{"disk volume", []composeMount{{Type: "volume", Source: "disk", Target: "/data"}}, false},
		{"volume without options", []composeMount{{Type: "volume", Source: "plain", Target: "/data"}}, false},
		{"non-local driver", []composeMount{{Type: "volume", Source: "other-driver", Target: "/data"}}, false},
		{"undeclared volume", []composeMount{{Type: "volume", Source: "missing", Target: "/data"}}, false},
		{"bind mount", []composeMount{{Type: "bind", Source: "/srv", Target: "/data"}}, false},
		{"no mount", nil, false},
		{"two mounts", []composeMount{{Type: "tmpfs", Target: "/data"}, {Type: "volume", Source: "mem", Target: "/data"}}, false},
	}
	for _, c := range cases {
		if got := dataMountOnTmpfs(c.mounts, vols); got != c.want {
			t.Errorf("%s: dataMountOnTmpfs = %v, want %v", c.name, got, c.want)
		}
	}
}
