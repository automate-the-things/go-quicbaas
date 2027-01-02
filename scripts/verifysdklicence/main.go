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

// Command verifysdklicence proves that every Go file of the SDK carries the
// project's licence notice (#4339).
//
// The notice is the dual-licence comment at the top of this file. Only the
// year of its copyright lines may differ from file to file. It is the first
// comment of the file, or the first after the build constraint, and an empty
// line keeps it apart from the package comment, so that `go doc` does not
// print it as documentation.
//
// Generated files are passed over: their header belongs to the generator. A
// file that came from another project keeps the licence it came with and is
// named in exceptions with the reason. An exception that no longer applies is
// a finding too, so the list cannot outlive the files it names.
//
// EXIT: 0 every file carries the notice · 1 a file does not · 2 the gate could
// not run.
package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

// notice is the licence notice with YEAR in place of each copyright year.
const notice = `// Copyright (c) YEAR Jeremy Hahn
// Copyright (c) YEAR Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.`

// exceptions maps a file, relative to the SDK root and with forward slashes,
// to the reason it keeps another licence. Only a file copied from another
// project belongs here.
var exceptions = map[string]string{}

var (
	copyrightYear = regexp.MustCompile(`(?m)^// Copyright \(c\) \d{4}(-\d{4})? `)
	licenceWords  = regexp.MustCompile(`(?i)copyright|licen[cs]e|SPDX-`)
)

// The reasons a file is reported with.
const (
	reasonNone       = "no licence notice"
	reasonSPDX       = "an SPDX line instead of the notice"
	reasonApache     = "an Apache-2.0 header instead of the notice"
	reasonDiffers    = "a header that differs from the notice"
	reasonAttached   = "the notice is attached to the package clause; put an empty line after it"
	reasonNotFirst   = "the notice is not the first comment after the build constraint"
	reasonNoReason   = "listed as an exception without a reason"
	reasonNeedless   = "listed as an exception but carries the notice"
	reasonMissing    = "listed as an exception but does not exist"
	reasonExGenerate = "listed as an exception but is a generated file"
)

// finding is one file whose header is not the notice.
type finding struct {
	path   string
	reason string
}

// EmptyTreeError reports that the tree holds no Go file to check, which means
// the gate was pointed at the wrong place and not that the tree is clean.
type EmptyTreeError struct {
	Root string
}

func (e *EmptyTreeError) Error() string { return "no Go file to check under " + e.Root }

func main() {
	os.Exit(run(os.Args[1:], exceptions, os.Stdout, os.Stderr))
}

func run(args []string, except map[string]string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("verifysdklicence", flag.ContinueOnError)
	flags.SetOutput(stderr)
	root := flags.String("root", "sdk/go", "directory whose Go files must carry the licence notice")
	if err := flags.Parse(args); err != nil {
		return gate.ExitToolError
	}

	findings, checked, err := check(os.DirFS(*root), except)
	if err == nil && checked == 0 {
		err = &EmptyTreeError{Root: *root}
	}
	if err != nil {
		fmt.Fprintln(stderr, "verify-sdk-licence:", err)
		return gate.ExitToolError
	}
	for _, f := range findings {
		fmt.Fprintf(stdout, "%s/%s: %s\n", strings.TrimSuffix(*root, "/"), f.path, f.reason)
	}
	if len(findings) != 0 {
		fmt.Fprintf(stderr, "verify-sdk-licence: %d file(s) without the licence notice; copy it from scripts/verifysdklicence/main.go\n", len(findings))
		return gate.ExitFindings
	}
	return gate.ExitClean
}

// check reads every Go file of tree. It returns the files whose header is not
// the notice, sorted by path, and how many files it read.
func check(tree fs.FS, except map[string]string) ([]finding, int, error) {
	var findings []finding
	checked := 0
	seen := map[string]bool{}
	err := fs.WalkDir(tree, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := fs.ReadFile(tree, path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ParseComments|parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		checked++
		why, listed := except[path]
		seen[path] = true
		if reason := judge(file, why, listed); reason != "" {
			findings = append(findings, finding{path: path, reason: reason})
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	for path := range except {
		if !seen[path] {
			findings = append(findings, finding{path: path, reason: reasonMissing})
		}
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].path < findings[j].path })
	return findings, checked, nil
}

// judge returns why file is a finding, or "" when it is not one. why and
// listed are the file's entry in the exceptions.
func judge(file *ast.File, why string, listed bool) string {
	generated := ast.IsGenerated(file)
	if !listed {
		if generated {
			return ""
		}
		return headerFault(file)
	}
	switch {
	case generated:
		return reasonExGenerate
	case headerFault(file) == "":
		return reasonNeedless
	case strings.TrimSpace(why) == "":
		return reasonNoReason
	}
	return ""
}

// headerFault returns what is wrong with the header of file, or "" when it is
// the notice.
func headerFault(file *ast.File) string {
	first := true
	fault := reasonNone
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		if isConstraint(group) {
			continue
		}
		text := groupText(group)
		if copyrightYear.ReplaceAllString(text, "// Copyright (c) YEAR ") == notice {
			switch {
			case group == file.Doc:
				return reasonAttached
			case !first:
				return reasonNotFirst
			}
			return ""
		}
		first = false
		if fault == reasonNone {
			fault = classify(text)
		}
	}
	return fault
}

// classify names the kind of licence header text is.
func classify(text string) string {
	switch {
	case strings.Contains(text, "Apache License"):
		return reasonApache
	case strings.Contains(text, "SPDX-License-Identifier"):
		return reasonSPDX
	case licenceWords.MatchString(text):
		return reasonDiffers
	}
	return reasonNone
}

// isConstraint reports whether group holds build constraints and nothing else.
func isConstraint(group *ast.CommentGroup) bool {
	for _, c := range group.List {
		if !constraint.IsGoBuild(c.Text) && !constraint.IsPlusBuild(c.Text) {
			return false
		}
	}
	return true
}

// groupText is the source text of group, one comment per line.
func groupText(group *ast.CommentGroup) string {
	lines := make([]string, 0, len(group.List))
	for _, c := range group.List {
		lines = append(lines, c.Text)
	}
	return strings.Join(lines, "\n")
}
