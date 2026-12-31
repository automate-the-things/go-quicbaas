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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type entry struct {
	name string
	typ  byte
}

// tgz builds an npm-style tarball holding entries.
func tgz(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o644}
		var body []byte
		switch e.typ {
		case tar.TypeReg:
			body = []byte("content of " + e.name)
			hdr.Size = int64(len(body))
		case tar.TypeSymlink:
			hdr.Linkname = "/etc/passwd"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func file(name string) entry { return entry{name, tar.TypeReg} }

var distOnly = []entry{file("package/package.json"), file("package/dist/index.js"), file("package/dist/index.d.ts")}

func TestCheckTarballAcceptsDistOnly(t *testing.T) {
	tb := tgz(t, distOnly...)
	if err := checkTarball(tb, Integrity(tb)); err != nil {
		t.Fatalf("dist-only tarball refused: %v", err)
	}
}

func TestCheckTarballRefuses(t *testing.T) {
	cases := map[string][]entry{
		"sources":         append(append([]entry{}, distOnly...), file("package/src/index.ts")),
		"tests":           append(append([]entry{}, distOnly...), file("package/test/client.test.ts")),
		"tsconfig":        append(append([]entry{}, distOnly...), file("package/tsconfig.json")),
		"nested package":  append(append([]entry{}, distOnly...), file("package/svelte-security/package.json")),
		"symlink in dist": append(append([]entry{}, distOnly...), entry{"package/dist/x.js", tar.TypeSymlink}),
		"dot-dot path":    append(append([]entry{}, distOnly...), file("package/dist/../src/a.ts")),
		"no manifest":     {file("package/dist/index.js")},
		"no dist":         {file("package/package.json")},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			tb := tgz(t, entries...)
			if err := checkTarball(tb, Integrity(tb)); err == nil {
				t.Fatal("tarball accepted, want refused")
			}
		})
	}
}

func TestCheckTarballRefusesForeignIntegrity(t *testing.T) {
	tb := tgz(t, distOnly...)
	other := tgz(t, append(append([]entry{}, distOnly...), file("package/dist/extra.js"))...)
	err := checkTarball(tb, Integrity(other))
	if err == nil || !strings.Contains(err.Error(), "integrity") {
		t.Fatalf("err = %v, want an integrity mismatch", err)
	}
	if err := checkTarball([]byte("not gzip"), Integrity([]byte("not gzip"))); err == nil {
		t.Fatal("non-gzip tarball accepted")
	}
}

func TestParseReportRefuses(t *testing.T) {
	for name, raw := range map[string]string{
		"not json":     `npm ERR!`,
		"two packages": `[{"filename":"a.tgz","integrity":"sha512-x"},{"filename":"b.tgz","integrity":"sha512-y"}]`,
		"none":         `[]`,
		"path name":    `[{"filename":"../a.tgz","integrity":"sha512-x"}]`,
		"no integrity": `[{"filename":"a.tgz"}]`,
	} {
		if _, err := parseReport([]byte(raw)); err == nil {
			t.Errorf("%s: report accepted", name)
		}
	}
}

func writeReport(t *testing.T, dir, filename, integrity string) string {
	t.Helper()
	raw, err := json.Marshal([]packReport{{Filename: filename, Integrity: integrity}})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "pack.json")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunStagesTarballWithChecksumAndIntegrity(t *testing.T) {
	dir := t.TempDir()
	tb := tgz(t, distOnly...)
	if err := os.WriteFile(filepath.Join(dir, "quicbaas-sdk-0.17.0-alpha.tgz"), tb, 0o644); err != nil {
		t.Fatal(err)
	}
	report := writeReport(t, dir, "quicbaas-sdk-0.17.0-alpha.tgz", Integrity(tb))
	out := filepath.Join(dir, "go-quicbaas-sdk-0.17.0-alpha.tgz")
	if err := run(report, dir, out); err != nil {
		t.Fatal(err)
	}
	staged, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(staged, tb) {
		t.Fatalf("staged tarball: err=%v, equal=%v", err, bytes.Equal(staged, tb))
	}
	sum := sha256.Sum256(tb)
	wantSum := hex.EncodeToString(sum[:]) + "  go-quicbaas-sdk-0.17.0-alpha.tgz\n"
	if got, _ := os.ReadFile(out + ".sha256"); string(got) != wantSum {
		t.Errorf(".sha256 = %q, want %q", got, wantSum)
	}
	if got, _ := os.ReadFile(out + ".integrity"); string(got) != Integrity(tb)+"\n" {
		t.Errorf(".integrity = %q, want %q", got, Integrity(tb))
	}
}

func TestRunRefusesASourceTarballAndStagesNothing(t *testing.T) {
	dir := t.TempDir()
	tb := tgz(t, append(append([]entry{}, distOnly...), file("package/src/index.ts"))...)
	if err := os.WriteFile(filepath.Join(dir, "p.tgz"), tb, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "go-quicbaas-sdk-1.tgz")
	if err := run(writeReport(t, dir, "p.tgz", Integrity(tb)), dir, out); err == nil {
		t.Fatal("tarball with sources staged")
	}
	for _, p := range []string{out, out + ".sha256", out + ".integrity"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s exists after a refusal (err=%v)", p, err)
		}
	}
	if err := run("", dir, out); err == nil {
		t.Error("run without -npm-json accepted")
	}
}
