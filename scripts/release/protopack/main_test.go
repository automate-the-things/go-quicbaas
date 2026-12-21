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

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// requireProtoc returns the protoc path. It skips the test when protoc is
// not on PATH, unless PROTOPACK_REQUIRE_PROTOC=1 (make
// integration-test-plugin-kit sets it), where a missing protoc fails.
func requireProtoc(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("protoc")
	if err != nil {
		if os.Getenv("PROTOPACK_REQUIRE_PROTOC") == "1" {
			t.Fatalf("protoc not on PATH: %v", err)
		}
		t.Skip("protoc not on PATH")
	}
	return p
}

// qrdbDir returns the proto directory of the go-qrdb SDK module go.mod pins,
// the include root the API protos' qrdb imports resolve against.
func qrdbDir(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/jeremyhahn/go-qrdb/sdk/go")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	cmd.Dir = "../../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list go-qrdb: %v", err)
	}
	d := strings.TrimSpace(string(out))
	if d == "" {
		t.Fatal("go-qrdb is not in the module cache")
	}
	return filepath.Join(d, "proto")
}

func unpack(t *testing.T, data []byte, dir string) {
	t.Helper()
	entries, err := readTarball(data)
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range entries {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const fixtureProto = `syntax = "proto3";
package fixture.plugin.v1;

import "api/proto/kms.proto";
import "api/proto/iam/iam.proto";
import "qrdb/v1/permission.proto";

service FixturePlugin {
  rpc Describe(quicbaas.kms.v1.KeySpec) returns (quicbaas.kms.v1.KeySpec) {
    option (qrdb.v1.permission) = "fixture:read";
  }
}
`

// TestPackedArtifactCompilesFixtureAlone packs the repository's API protos
// and compiles a plugin's proto, kept outside the repository, against the
// unpacked artifact alone.
func TestPackedArtifactCompilesFixtureAlone(t *testing.T) {
	protoc := requireProtoc(t)
	data, err := Pack("../../..", []string{qrdbDir(t)}, protoc, "0.0.0-test")
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if err := Check(data); err != nil {
		t.Fatalf("Check of the packed artifact: %v", err)
	}
	again, err := Pack("../../..", []string{qrdbDir(t)}, protoc, "0.0.0-test")
	if err != nil {
		t.Fatalf("second Pack: %v", err)
	}
	if !bytes.Equal(data, again) {
		t.Fatal("two packs of the same tree differ")
	}

	art := t.TempDir()
	unpack(t, data, art)
	if _, err := os.Stat(filepath.Join(art, "qrdb/v1/permission.proto")); err != nil {
		t.Fatalf("artifact lacks the go-qrdb import: %v", err)
	}
	fix := t.TempDir()
	writeFile(t, fix, "fixture.proto", fixtureProto)
	cmd := exec.Command(protoc, "-I"+art, "-I"+fix, "--descriptor_set_out="+filepath.Join(fix, "out.binpb"), "fixture.proto")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture does not compile against the artifact alone: %v: %s", err, out)
	}

	// Without the artifact the same fixture does not compile: the test
	// proves the artifact supplies the imports.
	cmd = exec.Command(protoc, "-I"+fix, "--descriptor_set_out=/dev/null", "fixture.proto")
	if err := cmd.Run(); err == nil {
		t.Fatal("fixture compiled without the artifact")
	}
}

// artifact builds a tarball holding protos, a descriptor set listing
// listed, and VERSION.
func artifact(t *testing.T, protos map[string]string, listed []string, extra map[string][]byte) []byte {
	t.Helper()
	var set descriptorpb.FileDescriptorSet
	for _, n := range listed {
		set.File = append(set.File, &descriptorpb.FileDescriptorProto{Name: proto.String(n)})
	}
	desc, err := proto.Marshal(&set)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string][]byte{DescriptorSetName: desc, VersionName: []byte("1.2.3\n")}
	for n, b := range protos {
		entries[n] = []byte(b)
	}
	for n, b := range extra {
		entries[n] = b
	}
	data, err := writeTarball(entries)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

const aProto = `syntax = "proto3";
import "google/protobuf/empty.proto";
import "b/b.proto";
`

const bProto = `syntax = "proto3";
`

func TestCheckAcceptsCompleteArtifact(t *testing.T) {
	data := artifact(t, map[string]string{"a/a.proto": aProto, "b/b.proto": bProto},
		[]string{"google/protobuf/empty.proto", "b/b.proto", "a/a.proto"}, nil)
	if err := Check(data); err != nil {
		t.Fatalf("Check: %v", err)
	}
}

func TestCheckRefusesMissingImport(t *testing.T) {
	data := artifact(t, map[string]string{"a/a.proto": aProto}, []string{"a/a.proto"}, nil)
	err := Check(data)
	if err == nil || !strings.Contains(err.Error(), "a/a.proto imports b/b.proto") {
		t.Fatalf("Check = %v, want the missing import named", err)
	}
}

func TestCheckRefusesDescriptorSetMismatch(t *testing.T) {
	protos := map[string]string{"a/a.proto": aProto, "b/b.proto": bProto}
	err := Check(artifact(t, protos, []string{"a/a.proto"}, nil))
	if err == nil || !strings.Contains(err.Error(), "does not list b/b.proto") {
		t.Fatalf("Check = %v, want the unlisted proto named", err)
	}
	err = Check(artifact(t, protos, []string{"a/a.proto", "b/b.proto", "c/c.proto"}, nil))
	if err == nil || !strings.Contains(err.Error(), "lists c/c.proto") {
		t.Fatalf("Check = %v, want the uncarried proto named", err)
	}
}

func TestCheckRefusesOtherEntries(t *testing.T) {
	protos := map[string]string{"b/b.proto": bProto}
	listed := []string{"b/b.proto"}
	cases := map[string]map[string][]byte{
		"stray file":      {"b/b.pb.go": []byte("package b")},
		"well-known type": {"google/protobuf/empty.proto": []byte(bProto)},
		"unclean path":    {"b/../b/c.proto": []byte(bProto)},
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			if err := Check(artifact(t, protos, listed, extra)); err == nil {
				t.Fatal("Check accepted the artifact")
			}
		})
	}
	t.Run("no descriptor set", func(t *testing.T) {
		data, err := writeTarball(map[string][]byte{"b/b.proto": []byte(bProto), VersionName: []byte("1\n")})
		if err != nil {
			t.Fatal(err)
		}
		if err := Check(data); err == nil || !strings.Contains(err.Error(), DescriptorSetName) {
			t.Fatalf("Check = %v, want the descriptor set named", err)
		}
	})
	t.Run("not gzip", func(t *testing.T) {
		if err := Check([]byte("not a tarball")); err == nil {
			t.Fatal("Check accepted bytes that are not a tarball")
		}
	})
}

func TestPackRefusesUnresolvedImport(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "api/proto/a.proto", aProto)
	_, err := Pack(root, []string{t.TempDir()}, "protoc-not-reached", "1")
	if err == nil || !strings.Contains(err.Error(), "api/proto/a.proto imports b/b.proto") {
		t.Fatalf("Pack = %v, want the unresolved import and its importer named", err)
	}
}

func TestPackRefusesProtocFailure(t *testing.T) {
	protoc := requireProtoc(t)
	root := t.TempDir()
	writeFile(t, root, "api/proto/a.proto", "syntax = \"proto3\";\nmessage A { Missing m = 1; }\n")
	_, err := Pack(root, nil, protoc, "1")
	if err == nil || !strings.Contains(err.Error(), "protoc descriptor set") {
		t.Fatalf("Pack = %v, want the protoc failure", err)
	}
}

func TestRunWritesArtifactAndSha256(t *testing.T) {
	protoc := requireProtoc(t)
	root := t.TempDir()
	inc := t.TempDir()
	writeFile(t, root, "api/proto/a.proto", aProto)
	writeFile(t, inc, "b/b.proto", bProto)
	out := filepath.Join(t.TempDir(), "go-quicbaas-protos-1.2.3.tgz")
	if err := run(root, inc, protoc, "1.2.3", out); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := readTarball(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"api/proto/a.proto", "b/b.proto", DescriptorSetName, VersionName} {
		if _, ok := entries[n]; !ok {
			t.Errorf("artifact lacks %s", n)
		}
	}
	if got := string(entries[VersionName]); got != "1.2.3\n" {
		t.Errorf("VERSION = %q", got)
	}
	sumLine, err := os.ReadFile(out + ".sha256")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if want := hex.EncodeToString(sum[:]) + "  go-quicbaas-protos-1.2.3.tgz\n"; string(sumLine) != want {
		t.Fatalf(".sha256 = %q, want %q", sumLine, want)
	}
}

func TestRunRefusesMissingFlags(t *testing.T) {
	if err := run(".", "q", "protoc", "1", ""); err == nil {
		t.Error("run accepted an empty -out")
	}
	if err := run(".", "q", "protoc", "", "x.tgz"); err == nil {
		t.Error("run accepted an empty -version")
	}
	if err := run(".", "", "protoc", "1", "x.tgz"); err == nil {
		t.Error("run accepted an empty -qrdb")
	}
}

func TestImports(t *testing.T) {
	src := []byte("syntax = \"proto3\";\nimport \"x.proto\";\n  import public \"y.proto\";\nimport weak \"z.proto\";\n// import \"no.proto\";\n")
	got, err := Imports(src)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "x.proto,y.proto,z.proto" {
		t.Fatalf("Imports = %v", got)
	}
}
