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
	"slices"
	"testing"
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
