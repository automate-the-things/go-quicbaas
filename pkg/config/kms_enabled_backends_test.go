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

package config

import (
	"errors"
	"strings"
	"testing"
)

// TestKMSConfig_EnabledBackends proves every name in kms.enabled_backends must
// be a backend type, so a misspelt name fails validation with a typed error.
func TestKMSConfig_EnabledBackends(t *testing.T) {
	// The software backend's name without its "t", as an operator may mistype it
	misspelt := strings.Replace(string(BackendTypeSoftware), "t", "", 1)
	cases := map[string]struct {
		disabled bool
		backends []BackendType
		wantErr  bool
		wantName string
	}{
		"known names":           {backends: []BackendType{BackendTypeSoftware, BackendTypeTPM2}},
		"nil list":              {},
		"misspelt name":         {backends: []BackendType{BackendTypeSoftware, BackendType(misspelt)}, wantErr: true, wantName: misspelt},
		"empty name":            {backends: []BackendType{""}, wantErr: true},
		"disabled unknown name": {disabled: true, backends: []BackendType{BackendType(misspelt)}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := DefaultKMSConfig()
			c.Enabled = !tc.disabled
			c.Backend = BackendTypeSoftware
			c.EnabledBackends = tc.backends

			err := c.Validate()
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("Validate() = %v, want *ValidationError", err)
			}
			if ve.Field != "kms.enabled_backends" {
				t.Errorf("Field = %q, want kms.enabled_backends", ve.Field)
			}
			if !strings.Contains(ve.Message, tc.wantName) {
				t.Errorf("Message = %q, want it to name %q", ve.Message, tc.wantName)
			}
		})
	}
}
