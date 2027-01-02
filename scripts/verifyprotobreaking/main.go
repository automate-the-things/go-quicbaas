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

// Command verifyprotobreaking is `make proto-breaking`: buf's breaking-change
// check of api/proto against a baseline commit (the gRPC protos guard of SPEC
// row public-surface-stability, #3527).
//
// BUF IS REQUIRED. The recipe this replaces printed "buf not installed,
// skipping" and exited 0, so a tree without buf read as a tree without a break.
// `make proto-breaking` installs the pinned buf when none is on PATH and passes
// it with -buf; without buf, a baseline or the go-qrdb protos this tool exits 2.
//
// WHY TEMPORARY TREES. The protos import go-qrdb's authz.proto by its path in
// that module (pkg/api/grpc/proto/qrdbv1/authz.proto), which protoc finds with
// -I$(PROTO_QRDB_DIR) and buf, reading buf.yaml at the repository root, does
// not. So the working tree's protos and the baseline's are each laid out in a
// temporary module with the repository's buf.yaml and the same copy of
// authz.proto, and buf compares the two. The copy is the same file in both, so
// it never reports a break of its own.
//
// THE BASELINE is -base when given; else the merge base of HEAD and main (or
// origin/main), the commit the change forked from; else, when HEAD is a merge
// commit (a pull request's merge ref, checked out two commits deep), its first
// parent. On main itself the merge base is HEAD, which would compare the tree
// with itself, so the baseline is HEAD's first parent. With none of them the
// tool exits 2: there is nothing to compare with.
//
// BEFORE THE FREEZE a deliberate break lists its file under breaking.ignore in
// buf.yaml in its own commit (publicsurface.FreezeRelease).
//
// EXIT: 0 no breaking change · 1 a breaking change · 2 the check could not run.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

const (
	protoDir = "api/proto"
	bufYAML  = "buf.yaml"
	// qrdbAuthz is the go-qrdb proto the protos import, by its path in the
	// go-qrdb module, which is also the path they import it by.
	qrdbAuthz = "pkg/api/grpc/proto/qrdbv1/authz.proto"
	// bufBreakingFound is buf's exit status for "breaking changes found".
	bufBreakingFound = 100
)

func main() {
	os.Exit(run(os.Args[1:], ".", os.Stdout, os.Stderr))
}

func run(args []string, root string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("verifyprotobreaking", flag.ContinueOnError)
	fl.SetOutput(stderr)
	base := fl.String("base", "", "the baseline commit (default: the merge base of HEAD and main, or HEAD's first parent on main)")
	buf := fl.String("buf", "buf", "the buf binary")
	qrdbDir := fl.String("qrdb-dir", "", "the go-qrdb module directory (PROTO_QRDB_DIR)")
	if err := fl.Parse(args); err != nil {
		return gate.ExitToolError
	}

	code, err := check(root, *base, *buf, *qrdbDir, stdout)
	if err != nil {
		fmt.Fprintf(stderr, "proto-breaking: %v\n", err)
	}
	return code
}

func check(root, base, buf, qrdbDir string, stdout io.Writer) (int, error) {
	bufPath, err := exec.LookPath(buf)
	if err != nil {
		return gate.ExitToolError, &gate.MissingInputError{
			Input: "buf (" + buf + ")",
			Why:   "the breaking-change check of api/proto runs buf; `make proto-breaking` installs it when none is on PATH: " + err.Error(),
		}
	}
	if qrdbDir == "" {
		return gate.ExitToolError, &gate.MissingInputError{Input: "-qrdb-dir", Why: "the protos import go-qrdb's " + qrdbAuthz}
	}
	authz, err := os.ReadFile(filepath.Join(qrdbDir, qrdbAuthz))
	if err != nil {
		return gate.ExitToolError, &gate.MissingInputError{Input: "-qrdb-dir " + qrdbDir, Why: "read go-qrdb's " + qrdbAuthz + ": " + err.Error()}
	}
	if base == "" {
		base, err = resolveBase(root)
		if err != nil {
			return gate.ExitToolError, err
		}
	}

	tmp, err := os.MkdirTemp("", "proto-breaking-")
	if err != nil {
		return gate.ExitToolError, fmt.Errorf("make the work directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	current, baseline := filepath.Join(tmp, "current"), filepath.Join(tmp, "baseline")

	config, err := os.ReadFile(filepath.Join(root, bufYAML))
	if err != nil {
		return gate.ExitToolError, fmt.Errorf("read %s: %w", bufYAML, err)
	}
	if err := copyWorkingProtos(root, current); err != nil {
		return gate.ExitToolError, err
	}
	if err := writeBaseProtos(root, base, baseline); err != nil {
		return gate.ExitToolError, err
	}
	for _, dir := range []string{current, baseline} {
		if err := writeFile(filepath.Join(dir, bufYAML), config); err != nil {
			return gate.ExitToolError, err
		}
		if err := writeFile(filepath.Join(dir, qrdbAuthz), authz); err != nil {
			return gate.ExitToolError, err
		}
	}

	fmt.Fprintf(stdout, "proto-breaking: %s against %s\n", protoDir, base)
	cmd := exec.Command(bufPath, "breaking", current, "--against", baseline)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	// The temporary paths mean nothing to the reader; the repository's do.
	report := strings.NewReplacer(current+string(filepath.Separator), "", baseline+string(filepath.Separator), "base:").Replace(out.String())
	fmt.Fprint(stdout, report)
	if runErr == nil {
		fmt.Fprintln(stdout, "proto-breaking OK: no breaking change")
		return gate.ExitClean, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() == bufBreakingFound {
		return gate.ExitFindings, fmt.Errorf("breaking changes in %s against %s (before the freeze, a deliberate break lists its file under breaking.ignore in %s)", protoDir, base, bufYAML)
	}
	return gate.ExitToolError, fmt.Errorf("buf breaking against %s: %w", base, runErr)
}

// resolveBase picks the baseline commit when -base is not given. It never
// answers HEAD.
func resolveBase(root string) (string, error) {
	for _, ref := range []string{"main", "origin/main"} {
		if _, err := git(root, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
			continue
		}
		mb, err := git(root, "merge-base", "HEAD", ref)
		if err != nil {
			return "", fmt.Errorf("merge base of HEAD and %s: %w", ref, err)
		}
		head, err := git(root, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return "", fmt.Errorf("resolve HEAD: %w", err)
		}
		if mb != head {
			return mb, nil
		}
		return firstParent(root, head)
	}
	if _, err := git(root, "rev-parse", "--verify", "--quiet", "HEAD^2"); err == nil {
		parent, err := git(root, "rev-parse", "--verify", "HEAD^1")
		if err != nil {
			return "", fmt.Errorf("first parent of the merge commit HEAD: %w", err)
		}
		return parent, nil
	}
	return "", &gate.MissingInputError{
		Input: "-base (PROTO_BREAKING_BASE)",
		Why:   "no main or origin/main to take the merge base with, and HEAD is not a merge commit: there is no baseline to compare api/proto with",
	}
}

// firstParent is the first parent of head, the commit HEAD names. A clone too
// shallow to hold it is an error that names it: the commit object records its
// parents where the clone's history ends.
func firstParent(root, head string) (string, error) {
	parent, err := git(root, "rev-parse", "--verify", "--quiet", head+"^1")
	if err == nil {
		return parent, nil
	}
	object, err := git(root, "cat-file", "commit", head)
	if err != nil {
		return "", fmt.Errorf("read the commit HEAD: %w", err)
	}
	header, _, _ := strings.Cut(object, "\n\n")
	for _, line := range strings.Split(header, "\n") {
		if id, ok := strings.CutPrefix(line, "parent "); ok {
			return "", &gate.MissingInputError{
				Input: "commit " + id,
				Why:   "HEAD is on main, so the baseline is its first parent, which this clone is too shallow to hold: fetch it or name a baseline with -base (PROTO_BREAKING_BASE)",
			}
		}
	}
	return "", &gate.MissingInputError{
		Input: "a parent of " + head,
		Why:   "HEAD is on main and is its first commit: there is no baseline to compare api/proto with",
	}
}

// copyWorkingProtos copies the working tree's .proto files under api/proto
// into dst at the same paths.
func copyWorkingProtos(root, dst string) error {
	n := 0
	err := filepath.WalkDir(filepath.Join(root, protoDir), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".proto" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		n++
		return writeFile(filepath.Join(dst, rel), b)
	})
	if err != nil {
		return fmt.Errorf("copy the working tree's %s: %w", protoDir, err)
	}
	if n == 0 {
		return fmt.Errorf("the working tree has no .proto file under %s", protoDir)
	}
	return nil
}

// writeBaseProtos writes base's .proto files under api/proto into dst.
func writeBaseProtos(root, base, dst string) error {
	list, err := git(root, "ls-tree", "-r", "--name-only", base, "--", protoDir)
	if err != nil {
		return fmt.Errorf("list %s at %s: %w", protoDir, base, err)
	}
	n := 0
	for _, path := range strings.Split(list, "\n") {
		if filepath.Ext(path) != ".proto" {
			continue
		}
		cmd := exec.Command("git", "show", base+":"+path)
		cmd.Dir = root
		b, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("read %s at %s: %w", path, base, gitErr(err))
		}
		if err := writeFile(filepath.Join(dst, filepath.FromSlash(path)), b); err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("the baseline %s has no .proto file under %s", base, protoDir)
	}
	return nil
}

func git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), gitErr(err))
	}
	return strings.TrimSpace(string(out)), nil
}

// gitErr carries git's own complaint into the error.
func gitErr(err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(bytes.TrimSpace(exitErr.Stderr)) > 0 {
		return fmt.Errorf("%w: %s", err, bytes.TrimSpace(exitErr.Stderr))
	}
	return err
}

func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
