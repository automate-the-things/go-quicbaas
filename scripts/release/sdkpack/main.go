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

// Command sdkpack checks the TypeScript SDK tarball `npm pack --json` made
// for a release and stages it as a release asset (#3466).
//
// It reads npm's JSON report, refuses the tarball unless it holds only
// package/package.json and the built package/dist output, refuses it unless
// the sha512 integrity string npm reported is the tarball's own, then
// renames it to -out and writes -out.sha256 (sha256sum format) and
// -out.integrity (the npm integrity string).
//
//	go run ./scripts/release/sdkpack -npm-json sdk-pack.json -dir . -out go-quicbaas-sdk-<ver>.tgz
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// packReport is the part of one `npm pack --json` entry sdkpack reads.
type packReport struct {
	Filename  string `json:"filename"`
	Integrity string `json:"integrity"`
}

func main() {
	npmJSON := flag.String("npm-json", "", "the output of `npm pack --json`")
	dir := flag.String("dir", ".", "the directory npm packed the tarball into")
	out := flag.String("out", "", "the release asset path the tarball is renamed to")
	flag.Parse()
	if err := run(*npmJSON, *dir, *out); err != nil {
		fmt.Fprintln(os.Stderr, "sdkpack:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stdout, "sdkpack: staged", *out)
}

func run(npmJSON, dir, out string) error {
	if npmJSON == "" || out == "" {
		return errors.New("-npm-json and -out are required")
	}
	raw, err := os.ReadFile(npmJSON)
	if err != nil {
		return fmt.Errorf("read npm pack report: %w", err)
	}
	report, err := parseReport(raw)
	if err != nil {
		return fmt.Errorf("parse npm pack report %s: %w", npmJSON, err)
	}
	packed := filepath.Join(dir, report.Filename)
	tarball, err := os.ReadFile(packed)
	if err != nil {
		return fmt.Errorf("read packed tarball: %w", err)
	}
	if err := checkTarball(tarball, report.Integrity); err != nil {
		return fmt.Errorf("check %s: %w", packed, err)
	}
	if err := os.Rename(packed, out); err != nil {
		return fmt.Errorf("stage tarball: %w", err)
	}
	sum := sha256.Sum256(tarball)
	if err := os.WriteFile(out+".sha256", []byte(hex.EncodeToString(sum[:])+"  "+filepath.Base(out)+"\n"), 0o600); err != nil {
		return fmt.Errorf("write checksum of %s: %w", out, err)
	}
	if err := os.WriteFile(out+".integrity", []byte(Integrity(tarball)+"\n"), 0o600); err != nil {
		return fmt.Errorf("write integrity of %s: %w", out, err)
	}
	return nil
}

// parseReport returns the single package `npm pack --json` reported.
func parseReport(raw []byte) (packReport, error) {
	var reports []packReport
	if err := json.Unmarshal(raw, &reports); err != nil {
		return packReport{}, err
	}
	if len(reports) != 1 {
		return packReport{}, fmt.Errorf("reports %d packages, want 1", len(reports))
	}
	r := reports[0]
	if r.Filename == "" || r.Filename != filepath.Base(r.Filename) || !strings.HasSuffix(r.Filename, ".tgz") {
		return packReport{}, fmt.Errorf("filename %q is not a bare .tgz name", r.Filename)
	}
	if r.Integrity == "" {
		return packReport{}, errors.New("reports no integrity string")
	}
	return r, nil
}

// Integrity is npm's sha512 integrity string (SRI) of a tarball.
func Integrity(tarball []byte) string {
	sum := sha512.Sum512(tarball)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

// checkTarball refuses a tarball whose integrity is not want, or that holds
// anything but package/package.json and regular files under package/dist,
// or that lacks either.
func checkTarball(tarball []byte, want string) error {
	if got := Integrity(tarball); got != want {
		return fmt.Errorf("integrity %s, npm reported %s", got, want)
	}
	zr, err := gzip.NewReader(bytes.NewReader(tarball))
	if err != nil {
		return fmt.Errorf("open gzip: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	var manifest, dist bool
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}
		name := hdr.Name
		if path.Clean(name) != name {
			return fmt.Errorf("entry %q is not a clean path", name)
		}
		if hdr.Typeflag == tar.TypeDir {
			if name != "package" && name != "package/dist" && !strings.HasPrefix(name, "package/dist/") {
				return fmt.Errorf("directory %q is outside package/dist", name)
			}
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("entry %q is not a regular file", name)
		}
		switch {
		case name == "package/package.json":
			manifest = true
		case strings.HasPrefix(name, "package/dist/"):
			dist = true
		default:
			return fmt.Errorf("file %q is not the manifest or built dist output", name)
		}
	}
	if !manifest {
		return errors.New("no package/package.json")
	}
	if !dist {
		return errors.New("no package/dist output")
	}
	return nil
}
