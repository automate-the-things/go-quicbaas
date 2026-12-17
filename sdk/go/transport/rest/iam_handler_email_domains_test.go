// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.

package rest

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/cli"
)

// TestTypedProviderUpdateNamesEmailDomains pins that a typed provider update
// naming allowed_email_domains is recognized, by pointer and by value and an
// empty non-nil list included, through the request type's own method rather
// than a dependency on the server's cli package.
func TestTypedProviderUpdateNamesEmailDomains(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  interface{}
		want bool
	}{
		{name: "pointer with domains", req: &cli.UpdateProviderOptions{AllowedEmailDomains: []string{"example.com"}}, want: true},
		{name: "pointer with empty list", req: &cli.UpdateProviderOptions{AllowedEmailDomains: []string{}}, want: true},
		{name: "pointer without domains", req: &cli.UpdateProviderOptions{}, want: false},
		{name: "nil pointer", req: (*cli.UpdateProviderOptions)(nil), want: false},
		{name: "value with domains", req: cli.UpdateProviderOptions{AllowedEmailDomains: []string{"example.com"}}, want: true},
		{name: "value without domains", req: cli.UpdateProviderOptions{}, want: false},
		{name: "map", req: map[string]interface{}{"allowed_email_domains": []string{"x"}}, want: false},
		{name: "nil", req: nil, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := typedProviderUpdateNamesEmailDomains(tc.req); got != tc.want {
				t.Fatalf("typedProviderUpdateNamesEmailDomains() = %v, want %v", got, tc.want)
			}
		})
	}
}
