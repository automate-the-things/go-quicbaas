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
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/scripts/internal/gate"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		name     string
		pkgs     []string
		provider string
		wantBad  []string
		wantOwn  bool
	}{
		{
			name:     "clean none pass",
			pkgs:     []string{"fmt", "github.com/jeremyhahn/go-quicbaas/pkg/server", "golang.org/x/oauth2"},
			provider: "",
		},
		{
			name:     "aws package in the none pass",
			pkgs:     []string{"fmt", "github.com/aws/aws-sdk-go-v2/service/kms"},
			provider: "",
			wantBad:  []string{"github.com/aws/aws-sdk-go-v2/service/kms"},
		},
		{
			name:     "gcp package in the aws pass",
			pkgs:     []string{"github.com/aws/aws-sdk-go-v2/service/s3", "cloud.google.com/go/compute/metadata", "google.golang.org/api/option"},
			provider: "aws",
			wantBad:  []string{"cloud.google.com/go/compute/metadata", "google.golang.org/api/option"},
			wantOwn:  true,
		},
		{
			name:     "ntlmssp is exempt",
			pkgs:     []string{"github.com/Azure/go-ntlmssp", "github.com/Azure/go-ntlmssp/internal/x"},
			provider: "",
		},
		{
			name:     "apiextensions is not gcp",
			pkgs:     []string{"google.golang.org/apiextensions", "google.golang.org/grpc"},
			provider: "",
		},
		{
			name:     "google.golang.org/api itself is gcp",
			pkgs:     []string{"google.golang.org/api"},
			provider: "gcp",
			wantOwn:  true,
		},
		{
			name:     "own provider missing",
			pkgs:     []string{"fmt", "github.com/Azure/go-ntlmssp"},
			provider: "azure",
			wantOwn:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bad, own := classify(tc.pkgs, tc.provider)
			if !slices.Equal(bad, tc.wantBad) {
				t.Errorf("bad = %v, want %v", bad, tc.wantBad)
			}
			if own != tc.wantOwn {
				t.Errorf("ownSeen = %v, want %v", own, tc.wantOwn)
			}
		})
	}
}

// TestRun drives the command through run with an injected dependency
// lister, so the exit codes and messages of every outcome are pinned.
func TestRun(t *testing.T) {
	const (
		awsKMS   = "github.com/aws/aws-sdk-go-v2/service/kms"
		gcpMeta  = "cloud.google.com/go/compute/metadata"
		listFail = "go list exploded"

		glacierPkg = "github.com/jeremyhahn/go-objstore/pkg/glacier"
	)
	cases := []struct {
		name       string
		args       []string
		deps       map[string][]string // keyed by the pass's tags joined with spaces
		listErr    bool
		wantCode   int
		wantStdout string
		wantStderr string
		wantTags   [][]string
	}{
		{
			name:       "clean",
			args:       []string{"-pass", "none::", "-pass", "aws:aws:awskms awss3"},
			deps:       map[string][]string{"": {"fmt"}, "awskms awss3": {"fmt", awsKMS}},
			wantCode:   gate.ExitClean,
			wantStdout: "no cloud SDK without its tag",
			wantTags:   [][]string{nil, {"awskms", "awss3"}},
		},
		{
			name:       "forbidden package",
			args:       []string{"-pass", "none::"},
			deps:       map[string][]string{"": {"fmt", awsKMS}},
			wantCode:   gate.ExitFindings,
			wantStdout: "pass none: " + awsKMS,
		},
		{
			name:       "another provider in an umbrella pass",
			args:       []string{"-pass", "aws:aws:awskms"},
			deps:       map[string][]string{"awskms": {awsKMS, gcpMeta}},
			wantCode:   gate.ExitFindings,
			wantStdout: "pass aws: " + gcpMeta,
		},
		{
			name:       "provider package missing",
			args:       []string{"-pass", "azure:azure:azurekv"},
			deps:       map[string][]string{"azurekv": {"fmt"}},
			wantCode:   gate.ExitFindings,
			wantStdout: "no azure package listed",
		},
		{
			name:       "go list fails",
			args:       []string{"-pass", "none::"},
			listErr:    true,
			wantCode:   gate.ExitToolError,
			wantStderr: listFail,
		},
		{
			name:       "no -pass",
			wantCode:   gate.ExitToolError,
			wantStderr: "no -pass given",
		},
		{
			name:       "malformed -pass",
			args:       []string{"-pass", "x"},
			wantCode:   gate.ExitToolError,
			wantStderr: "want name:provider:tags",
		},
		{
			name:       "unknown provider",
			args:       []string{"-pass", "x:oracle:"},
			wantCode:   gate.ExitToolError,
			wantStderr: `provider "oracle"`,
		},
		{
			name:       "required package listed",
			args:       []string{"-pass", "aws:aws:awskms glacier", "-require", "aws:" + glacierPkg},
			deps:       map[string][]string{"awskms glacier": {"fmt", awsKMS, glacierPkg}},
			wantCode:   gate.ExitClean,
			wantStdout: "no cloud SDK without its tag",
		},
		{
			name:       "required package missing",
			args:       []string{"-pass", "aws:aws:awskms glacier", "-require", "aws:" + glacierPkg},
			deps:       map[string][]string{"awskms glacier": {"fmt", awsKMS}},
			wantCode:   gate.ExitFindings,
			wantStdout: "pass aws: required package " + glacierPkg,
		},
		{
			name:       "require names no pass",
			args:       []string{"-pass", "none::", "-require", "aws:" + glacierPkg},
			deps:       map[string][]string{"": {"fmt"}},
			wantCode:   gate.ExitToolError,
			wantStderr: `no pass named "aws"`,
		},
		{
			name:     "malformed require",
			args:     []string{"-pass", "none::", "-require", "aws"},
			deps:     map[string][]string{"": {"fmt"}},
			wantCode: gate.ExitToolError,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotTags [][]string
			orig := listDeps
			t.Cleanup(func() { listDeps = orig })
			listDeps = func(tags []string) ([]string, error) {
				gotTags = append(gotTags, tags)
				if tc.listErr {
					return nil, errors.New(listFail)
				}
				pkgs, ok := tc.deps[strings.Join(tags, " ")]
				if !ok {
					t.Fatalf("listDeps called with unexpected tags %q", tags)
				}
				return pkgs, nil
			}
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d\nstdout: %s\nstderr: %s", code, tc.wantCode, stdout.String(), stderr.String())
			}
			if tc.wantStdout != "" && !strings.Contains(stdout.String(), tc.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", stdout.String(), tc.wantStdout)
			}
			if tc.wantStderr != "" && !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tc.wantStderr)
			}
			if tc.wantTags != nil {
				if len(gotTags) != len(tc.wantTags) {
					t.Fatalf("listDeps called with %q, want %q", gotTags, tc.wantTags)
				}
				for i := range tc.wantTags {
					if !slices.Equal(gotTags[i], tc.wantTags[i]) {
						t.Errorf("pass %d tags = %q, want %q", i, gotTags[i], tc.wantTags[i])
					}
				}
			}
		})
	}
}

// TestGoListDeps runs the real lister in this package's directory, whose
// dependencies include fmt.
func TestGoListDeps(t *testing.T) {
	pkgs, err := goListDeps(nil)
	if err != nil {
		t.Fatalf("goListDeps: %v", err)
	}
	if !slices.Contains(pkgs, "fmt") {
		t.Errorf("goListDeps(nil) = %d packages without fmt", len(pkgs))
	}
}
