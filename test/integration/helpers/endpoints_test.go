// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

//go:build integration

package helpers

import (
	"os"
	"strings"
	"testing"
)

var nodeURLVars = []string{
	"QUICBAAS_NODE1_URL",
	"QUICBAAS_NODE2_URL",
	"QUICBAAS_NODE3_URL",
	"QUICBAAS_NODE4_URL",
}

func TestRebindNodeURLs(t *testing.T) {
	const (
		n1Old = "http://localhost:32001"
		n2Old = "http://localhost:32002"
		n3Old = "http://localhost:32003"
		n4Old = "http://localhost:32004"
		n1New = "http://localhost:33001"
		n2New = "http://localhost:33002"
		n3New = "http://localhost:33003"
		n4New = "http://localhost:33004"
	)

	tests := []struct {
		name    string
		env     map[string]string // variables to set; others are unset
		before  []string
		after   []string
		want    map[string]string // expected values; absent means unset
		wantErr string            // substring of the error; empty means no error
	}{
		{
			name: "containers out of node order",
			env: map[string]string{
				"QUICBAAS_NODE1_URL": n1Old, "QUICBAAS_NODE2_URL": n2Old,
				"QUICBAAS_NODE3_URL": n3Old, "QUICBAAS_NODE4_URL": n4Old,
			},
			before: []string{n3Old, n1Old, n4Old, n2Old},
			after:  []string{n3New, n1New, n4New, n2New},
			want: map[string]string{
				"QUICBAAS_NODE1_URL": n1New, "QUICBAAS_NODE2_URL": n2New,
				"QUICBAAS_NODE3_URL": n3New, "QUICBAAS_NODE4_URL": n4New,
			},
		},
		{
			name: "unset variable stays unset",
			env: map[string]string{
				"QUICBAAS_NODE1_URL": n1Old, "QUICBAAS_NODE2_URL": n2Old,
				"QUICBAAS_NODE3_URL": n3Old,
			},
			before: []string{n1Old, n2Old, n3Old, n4Old},
			after:  []string{n1New, n2New, n3New, n4New},
			want: map[string]string{
				"QUICBAAS_NODE1_URL": n1New, "QUICBAAS_NODE2_URL": n2New,
				"QUICBAAS_NODE3_URL": n3New,
			},
		},
		{
			name: "set variable matching no old URL is an error",
			env: map[string]string{
				"QUICBAAS_NODE1_URL": n1Old, "QUICBAAS_NODE2_URL": "http://localhost:39999",
			},
			before: []string{n1Old},
			after:  []string{n1New},
			want: map[string]string{
				"QUICBAAS_NODE1_URL": n1Old, "QUICBAAS_NODE2_URL": "http://localhost:39999",
			},
			wantErr: "QUICBAAS_NODE2_URL",
		},
		{
			name:    "before and after of different lengths is an error",
			env:     map[string]string{"QUICBAAS_NODE1_URL": n1Old},
			before:  []string{n1Old, n2Old},
			after:   []string{n1New},
			want:    map[string]string{"QUICBAAS_NODE1_URL": n1Old},
			wantErr: "length",
		},
		{
			name: "unchanged port keeps the value",
			env: map[string]string{
				"QUICBAAS_NODE1_URL": n1Old, "QUICBAAS_NODE2_URL": n2Old,
			},
			before: []string{n1Old, n2Old},
			after:  []string{n1Old, n2New},
			want: map[string]string{
				"QUICBAAS_NODE1_URL": n1Old, "QUICBAAS_NODE2_URL": n2New,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, name := range nodeURLVars {
				// t.Setenv restores the original value when the subtest ends;
				// unset the ones the case leaves out.
				t.Setenv(name, tt.env[name])
				if _, ok := tt.env[name]; !ok {
					if err := os.Unsetenv(name); err != nil {
						t.Fatalf("unset %s: %v", name, err)
					}
				}
			}

			err := RebindNodeURLs(tt.before, tt.after)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("RebindNodeURLs: unexpected error: %v", err)
				}
			} else {
				if err == nil {
					t.Fatalf("RebindNodeURLs: want an error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("RebindNodeURLs error %q does not contain %q", err, tt.wantErr)
				}
			}

			for _, name := range nodeURLVars {
				got, ok := os.LookupEnv(name)
				want, wantSet := tt.want[name]
				if ok != wantSet {
					t.Errorf("%s set=%v, want set=%v", name, ok, wantSet)
					continue
				}
				if got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
		})
	}
}
