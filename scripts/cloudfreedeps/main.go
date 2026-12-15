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

// Command cloudfreedeps proves that a build with no cloud tag links no AWS, GCP
// or Azure SDK package, and that each cloud umbrella alone links only its own
// provider's packages.
//
// Each -pass name:provider:tags runs `go list -deps -tags <tags> ./...`. Every
// package of a provider other than the pass's provider is a finding. A pass that
// names a provider must also list at least one of that provider's packages;
// otherwise its umbrella set no tag, which is a finding too. Each -require
// name:importpath makes pass name fail unless importpath is among its listed
// packages, so a provider package other than the required one cannot satisfy it.
//
// EXIT: 0 every pass is clean · 1 a finding · 2 the gate could not run.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

// providers are the cloud providers the gate knows, in report order.
var providers = []string{"aws", "gcp", "azure"}

// exempt holds module paths that carry a provider's prefix but are not its
// cloud SDK. Their subpackages are exempt too.
var exempt = []string{
	"github.com/Azure/go-ntlmssp",
}

// pass is one -pass flag: a name, the provider whose packages it may list (empty
// for none), and its build tags.
type pass struct {
	name     string
	provider string
	tags     []string
}

// passList collects the repeatable -pass flag.
type passList []pass

// requireList is the repeatable -require name:importpath flag: pass name must
// list importpath among its dependencies.
type requireList []struct{ pass, pkg string }

func (r *requireList) String() string {
	parts := make([]string, 0, len(*r))
	for _, q := range *r {
		parts = append(parts, q.pass+":"+q.pkg)
	}
	return strings.Join(parts, ",")
}

func (r *requireList) Set(v string) error {
	f := strings.SplitN(v, ":", 2)
	if len(f) != 2 || f[0] == "" || f[1] == "" {
		return fmt.Errorf("-require %q: want name:importpath", v)
	}
	*r = append(*r, struct{ pass, pkg string }{f[0], f[1]})
	return nil
}

func (p *passList) String() string { return fmt.Sprint(len(*p)) }

func (p *passList) Set(v string) error {
	parts := strings.SplitN(v, ":", 3)
	if len(parts) != 3 {
		return fmt.Errorf("pass %q: want name:provider:tags", v)
	}
	name, provider := parts[0], parts[1]
	if name == "" {
		return fmt.Errorf("pass %q: empty name", v)
	}
	if provider != "" && !isProvider(provider) {
		return fmt.Errorf("pass %q: provider %q is not one of aws, gcp, azure or empty", v, provider)
	}
	*p = append(*p, pass{name: name, provider: provider, tags: strings.Fields(parts[2])})
	return nil
}

func isProvider(s string) bool {
	for _, p := range providers {
		if p == s {
			return true
		}
	}
	return false
}

func hasPathPrefix(pkg, prefix string) bool {
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}

// providerOf returns the cloud provider a package import path belongs to, or ""
// when it is no provider's SDK.
func providerOf(pkg string) string {
	for _, e := range exempt {
		if hasPathPrefix(pkg, e) {
			return ""
		}
	}
	switch {
	case strings.HasPrefix(pkg, "github.com/aws/"):
		return "aws"
	case strings.HasPrefix(pkg, "cloud.google.com/"), hasPathPrefix(pkg, "google.golang.org/api"):
		return "gcp"
	case strings.HasPrefix(pkg, "github.com/Azure/"):
		return "azure"
	}
	return ""
}

// classify returns the packages in pkgs that belong to a provider other than
// provider, and whether at least one package of provider itself was seen.
func classify(pkgs []string, provider string) (bad []string, ownSeen bool) {
	for _, pkg := range pkgs {
		p := providerOf(pkg)
		switch p {
		case "":
		case provider:
			ownSeen = true
		default:
			bad = append(bad, pkg)
		}
	}
	return bad, ownSeen
}

func goListDeps(tags []string) ([]string, error) {
	// #nosec G204 -- fixed go binary, tags from the Makefile
	cmd := exec.Command("go", "list", "-deps", "-tags", strings.Join(tags, ","), "./...")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -deps -tags %s ./...: %w\n%s", strings.Join(tags, ","), err, stderr.String())
	}
	return strings.Fields(string(out)), nil
}

// listDeps lists a pass's dependencies; tests replace it with a fixed list.
var listDeps = goListDeps

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cloudfreedeps", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var passes passList
	fs.Var(&passes, "pass", "name:provider:tags (repeatable); provider is empty, aws, gcp or azure; tags are space-separated")
	var requires requireList
	fs.Var(&requires, "require", "name:importpath (repeatable); pass name must list importpath")
	if err := fs.Parse(args); err != nil {
		return gate.ExitToolError
	}
	if len(passes) == 0 {
		fmt.Fprintln(stderr, "check-cloud-free: no -pass given")
		return gate.ExitToolError
	}
	for _, q := range requires {
		known := false
		for _, p := range passes {
			if p.name == q.pass {
				known = true
				break
			}
		}
		if !known {
			fmt.Fprintf(stderr, "check-cloud-free: -require: no pass named %q\n", q.pass)
			return gate.ExitToolError
		}
	}

	findings := 0
	for _, p := range passes {
		pkgs, err := listDeps(p.tags)
		if err != nil {
			fmt.Fprintln(stderr, "check-cloud-free:", err)
			return gate.ExitToolError
		}
		bad, ownSeen := classify(pkgs, p.provider)
		for _, pkg := range bad {
			fmt.Fprintf(stdout, "pass %s: %s\n", p.name, pkg)
		}
		findings += len(bad)
		if p.provider != "" && !ownSeen {
			fmt.Fprintf(stdout, "pass %s: no %s package listed; the umbrella set no %s tag\n", p.name, p.provider, p.provider)
			findings++
		}
		for _, q := range requires {
			if q.pass == p.name && !slices.Contains(pkgs, q.pkg) {
				fmt.Fprintf(stdout, "pass %s: required package %s not listed\n", p.name, q.pkg)
				findings++
			}
		}
	}
	if findings != 0 {
		fmt.Fprintf(stderr, "check-cloud-free: %d finding(s)\n", findings)
		return gate.ExitFindings
	}
	fmt.Fprintln(stdout, "check-cloud-free: no cloud SDK without its tag, and each umbrella links only its own provider")
	return gate.ExitClean
}
