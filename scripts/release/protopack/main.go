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

// Command protopack builds the go-quicbaas API proto artifact a release
// publishes (plugin-kit, #3571), so a plugin in any language obtains the
// API protos from the release and needs no SDK of ours.
//
// It collects every .proto under <root>/api/proto and, transitively, every
// file they import, from the repository root or the go-qrdb SDK module's
// proto directory (-qrdb, at the version go.mod pins), keeping each at its import path so
// `protoc -I <unpacked>` resolves it. google/protobuf/* imports are left out:
// protoc ships the well-known types. It compiles the set with protoc into a
// descriptor set (descriptor_set.binpb, imports and source info included),
// writes VERSION, packs everything as one deterministic gzipped tarball at
// -out, checks it and writes -out.sha256 (sha256sum format).
//
// The check refuses an artifact that is missing a file one of its protos
// imports, whose descriptor set does not list exactly its protos, or that
// carries anything else. -check runs it alone on an existing artifact.
//
//	go run ./scripts/release/protopack -root . -qrdb <go-qrdb sdk/go dir>/proto -version <ver> -out go-quicbaas-protos-<ver>.tgz
//	go run ./scripts/release/protopack -check go-quicbaas-protos-<ver>.tgz
package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	// apiDir is the directory, relative to -root, whose protos are published.
	apiDir = "api/proto"
	// DescriptorSetName is the descriptor set's name in the artifact.
	DescriptorSetName = "descriptor_set.binpb"
	// VersionName is the version file's name in the artifact.
	VersionName = "VERSION"
	// wellKnownPrefix marks the imports protoc ships itself.
	wellKnownPrefix = "google/protobuf/"
)

func main() {
	root := flag.String("root", ".", "the go-quicbaas repository root")
	qrdb := flag.String("qrdb", "", "the go-qrdb SDK proto directory the API protos import from")
	protoc := flag.String("protoc", "protoc", "the protoc binary")
	version := flag.String("version", "", "the release version written to VERSION")
	out := flag.String("out", "", "the artifact path")
	check := flag.String("check", "", "check an existing artifact and exit")
	flag.Parse()
	if *check != "" {
		data, err := os.ReadFile(*check)
		if err == nil {
			err = Check(data)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "protopack:", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stdout, "protopack: checked", *check)
		return
	}
	if err := run(*root, *qrdb, *protoc, *version, *out); err != nil {
		fmt.Fprintln(os.Stderr, "protopack:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stdout, "protopack: staged", *out)
}

// run builds the artifact at out, checks it and writes out.sha256.
func run(root, qrdb, protoc, version, out string) error {
	if out == "" {
		return errors.New("-out is required")
	}
	if version == "" {
		return errors.New("-version is required")
	}
	if qrdb == "" {
		return errors.New("-qrdb is required: the go-qrdb SDK proto directory the API protos import")
	}
	data, err := Pack(root, []string{qrdb}, protoc, version)
	if err != nil {
		return err
	}
	if err := Check(data); err != nil {
		return fmt.Errorf("check the built artifact: %w", err)
	}
	if err := os.WriteFile(out, data, 0o600); err != nil {
		return fmt.Errorf("write artifact %s: %w", out, err)
	}
	sum := sha256.Sum256(data)
	line := hex.EncodeToString(sum[:]) + "  " + filepath.Base(out) + "\n"
	if err := os.WriteFile(out+".sha256", []byte(line), 0o600); err != nil {
		return fmt.Errorf("write %s.sha256: %w", out, err)
	}
	return nil
}

// Pack collects the protos under root/api/proto and their import closure,
// resolved against root and then each of includes, compiles their
// descriptor set with protoc and returns the gzipped tarball.
func Pack(root string, includes []string, protoc, version string) ([]byte, error) {
	roots, err := apiProtos(root)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("no .proto files under %s", filepath.Join(root, apiDir))
	}
	dirs := append([]string{root}, includes...)
	files, err := closure(roots, dirs)
	if err != nil {
		return nil, err
	}
	desc, err := descriptorSet(protoc, dirs, roots)
	if err != nil {
		return nil, err
	}
	entries := make(map[string][]byte, len(files)+2)
	for name, src := range files {
		entries[name] = src
	}
	entries[DescriptorSetName] = desc
	entries[VersionName] = []byte(version + "\n")
	return writeTarball(entries)
}

// apiProtos lists the .proto files under root/api/proto as import paths.
func apiProtos(root string) ([]string, error) {
	var out []string
	base := filepath.Join(root, apiDir)
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(p) != ".proto" {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list protos under %s: %w", base, err)
	}
	sort.Strings(out)
	return out, nil
}

// closure reads roots and every file they import, transitively, from the
// first of dirs holding it. Well-known imports are skipped.
func closure(roots, dirs []string) (map[string][]byte, error) {
	files := make(map[string][]byte)
	queue := append([]string(nil), roots...)
	importer := make(map[string]string)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, done := files[name]; done {
			continue
		}
		src, err := readImport(name, dirs)
		if err != nil {
			if by, ok := importer[name]; ok {
				return nil, fmt.Errorf("%s imports %s: %w", by, name, err)
			}
			return nil, err
		}
		files[name] = src
		imports, err := Imports(src)
		if err != nil {
			return nil, fmt.Errorf("read imports of %s: %w", name, err)
		}
		for _, imp := range imports {
			if strings.HasPrefix(imp, wellKnownPrefix) {
				continue
			}
			if _, seen := importer[imp]; !seen {
				importer[imp] = name
			}
			queue = append(queue, imp)
		}
	}
	return files, nil
}

// readImport reads the import path name from the first of dirs holding it.
func readImport(name string, dirs []string) ([]byte, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	for _, d := range dirs {
		src, err := os.ReadFile(filepath.Join(d, filepath.FromSlash(name)))
		if err == nil {
			return src, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read %s under %s: %w", name, d, err)
		}
	}
	return nil, fmt.Errorf("%s not found under %s", name, strings.Join(dirs, ", "))
}

// descriptorSet compiles roots with protoc against dirs into a descriptor
// set carrying every import and the source info.
func descriptorSet(protoc string, dirs, roots []string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "protopack-")
	if err != nil {
		return nil, fmt.Errorf("create descriptor set dir: %w", err)
	}
	defer os.RemoveAll(tmp)
	outFile := filepath.Join(tmp, DescriptorSetName)
	args := make([]string, 0, len(dirs)+len(roots)+3)
	for _, d := range dirs {
		args = append(args, "-I"+d)
	}
	args = append(args, "--include_imports", "--include_source_info", "--descriptor_set_out="+outFile)
	args = append(args, roots...)
	cmd := exec.Command(protoc, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("protoc descriptor set: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		return nil, fmt.Errorf("read descriptor set: %w", err)
	}
	return data, nil
}

// writeTarball packs entries, sorted by name with fixed metadata, so the
// same input gives the same bytes.
func writeTarball(entries map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, n := range names {
		hdr := &tar.Header{Name: n, Mode: 0o644, Size: int64(len(entries[n])), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, fmt.Errorf("write tar header %s: %w", n, err)
		}
		if _, err := tw.Write(entries[n]); err != nil {
			return nil, fmt.Errorf("write tar entry %s: %w", n, err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("close tar: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("close gzip: %w", err)
	}
	return buf.Bytes(), nil
}

// Check refuses an artifact that carries anything but .proto files, the
// descriptor set and VERSION; that misses a file one of its protos imports
// (well-known types aside); or whose descriptor set does not list exactly
// its protos and the well-known types they import.
func Check(data []byte) error {
	entries, err := readTarball(data)
	if err != nil {
		return err
	}
	desc, ok := entries[DescriptorSetName]
	if !ok {
		return fmt.Errorf("artifact has no %s", DescriptorSetName)
	}
	if v, ok := entries[VersionName]; !ok || strings.TrimSpace(string(v)) == "" {
		return fmt.Errorf("artifact has no %s", VersionName)
	}
	protos := make(map[string]bool)
	for name := range entries {
		switch {
		case name == DescriptorSetName || name == VersionName:
		case path.Ext(name) == ".proto":
			if strings.HasPrefix(name, wellKnownPrefix) {
				return fmt.Errorf("artifact carries well-known type %s: protoc ships it", name)
			}
			protos[name] = true
		default:
			return fmt.Errorf("artifact carries %s: only .proto files, %s and %s belong in it", name, DescriptorSetName, VersionName)
		}
	}
	if len(protos) == 0 {
		return errors.New("artifact carries no .proto files")
	}
	var missing []string
	for _, name := range sortedKeys(protos) {
		imports, err := Imports(entries[name])
		if err != nil {
			return fmt.Errorf("read imports of %s: %w", name, err)
		}
		for _, imp := range imports {
			if strings.HasPrefix(imp, wellKnownPrefix) || protos[imp] {
				continue
			}
			missing = append(missing, name+" imports "+imp)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("artifact is missing imported files: %s", strings.Join(missing, "; "))
	}
	var set descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(desc, &set); err != nil {
		return fmt.Errorf("parse %s: %w", DescriptorSetName, err)
	}
	listed := make(map[string]bool)
	for _, f := range set.GetFile() {
		name := f.GetName()
		if strings.HasPrefix(name, wellKnownPrefix) {
			continue
		}
		if !protos[name] {
			return fmt.Errorf("%s lists %s, which the artifact does not carry", DescriptorSetName, name)
		}
		listed[name] = true
	}
	for _, name := range sortedKeys(protos) {
		if !listed[name] {
			return fmt.Errorf("%s does not list %s", DescriptorSetName, name)
		}
	}
	return nil
}

// readTarball returns the regular files of a gzipped tarball by name,
// refusing any other entry type and any name that is not a clean relative
// path.
func readTarball(data []byte) (map[string][]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("open artifact gzip: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	entries := make(map[string][]byte)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read artifact tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("artifact entry %s is not a regular file", hdr.Name)
		}
		if err := validName(hdr.Name); err != nil {
			return nil, fmt.Errorf("artifact entry: %w", err)
		}
		if _, dup := entries[hdr.Name]; dup {
			return nil, fmt.Errorf("artifact carries %s twice", hdr.Name)
		}
		body, err := io.ReadAll(tr) // #nosec G110 -- a release tool reading the artifact it built or its operator named.
		if err != nil {
			return nil, fmt.Errorf("read artifact entry %s: %w", hdr.Name, err)
		}
		entries[hdr.Name] = body
	}
	return entries, nil
}

// validName refuses a name that is empty, absolute or not clean.
func validName(name string) error {
	if name == "" || path.IsAbs(name) || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") {
		return fmt.Errorf("%q is not a clean relative path", name)
	}
	return nil
}

var importRE = regexp.MustCompile(`^\s*import\s+(?:public\s+|weak\s+)?"([^"]+)"\s*;`)

// Imports returns the import paths a .proto source declares.
func Imports(src []byte) ([]string, error) {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(src))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if m := importRE.FindSubmatch(sc.Bytes()); m != nil {
			out = append(out, string(m[1]))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan proto source: %w", err)
	}
	return out, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
