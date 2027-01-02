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

package secrets

import (
	"testing"
)

// TestParseDEKID_Valid tests parsing valid DEKID strings.
func TestParseDEKID_Valid(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected DEKID
	}{
		{
			name:     "global DEKID",
			input:    "dek:global",
			expected: DEKIDGlobal,
		},
		{
			name:     "tenant DEKID with simple ID",
			input:    "dek:tenant:abc123",
			expected: DEKID("dek:tenant:abc123"),
		},
		{
			name:     "tenant DEKID with UUID",
			input:    "dek:tenant:550e8400-e29b-41d4-a716-446655440000",
			expected: DEKID("dek:tenant:550e8400-e29b-41d4-a716-446655440000"),
		},
		{
			name:     "tenant DEKID with complex ID",
			input:    "dek:tenant:org-123-prod",
			expected: DEKID("dek:tenant:org-123-prod"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ParseDEKID(tt.input)
			if err != nil {
				t.Fatalf("ParseDEKID(%q) returned unexpected error: %v", tt.input, err)
			}
			if result != tt.expected {
				t.Errorf("ParseDEKID(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

// TestParseDEKID_Invalid tests parsing invalid DEKID strings.
func TestParseDEKID_Invalid(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		expectedErr error
	}{
		{
			name:        "empty string",
			input:       "",
			expectedErr: ErrEmptyDEKID,
		},
		{
			name:        "whitespace only",
			input:       "   ",
			expectedErr: ErrEmptyDEKID,
		},
		{
			name:        "missing dek prefix",
			input:       "global",
			expectedErr: ErrInvalidDEKIDFormat,
		},
		{
			name:        "wrong prefix",
			input:       "kek:global",
			expectedErr: ErrInvalidDEKIDFormat,
		},
		{
			name:        "global with extra parts",
			input:       "dek:global:extra",
			expectedErr: ErrInvalidDEKIDFormat,
		},
		{
			name:        "tenant without ID",
			input:       "dek:tenant:",
			expectedErr: ErrInvalidTenantID,
		},
		{
			name:        "tenant with empty ID after trim",
			input:       "dek:tenant:   ",
			expectedErr: ErrInvalidTenantID,
		},
		{
			name:        "invalid scope",
			input:       "dek:invalid",
			expectedErr: ErrInvalidDEKIDFormat,
		},
		{
			name:        "only dek prefix",
			input:       "dek:",
			expectedErr: ErrInvalidDEKIDFormat,
		},
		{
			name:        "malformed tenant format",
			input:       "dek:tenant",
			expectedErr: ErrInvalidDEKIDFormat,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ParseDEKID(tt.input)
			if err == nil {
				t.Fatalf("ParseDEKID(%q) expected error %v, but got result: %q", tt.input, tt.expectedErr, result)
			}
			if err != tt.expectedErr {
				t.Errorf("ParseDEKID(%q) error = %v, want %v", tt.input, err, tt.expectedErr)
			}
		})
	}
}

// TestIsDEKID tests the IsDEKID validation function.
func TestIsDEKID(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected bool
	}{
		{
			name:     "valid global DEKID",
			input:    "dek:global",
			expected: true,
		},
		{
			name:     "valid tenant DEKID",
			input:    "dek:tenant:abc123",
			expected: true,
		},
		{
			name:     "empty string",
			input:    "",
			expected: false,
		},
		{
			name:     "no dek prefix",
			input:    "global",
			expected: false,
		},
		{
			name:     "wrong prefix",
			input:    "kek:global",
			expected: false,
		},
		{
			name:     "partial prefix",
			input:    "de:global",
			expected: false,
		},
		{
			name:     "dek in middle",
			input:    "prefix:dek:global",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := IsDEKID(tt.input)
			if result != tt.expected {
				t.Errorf("IsDEKID(%q) = %v, want %v", tt.input, result, tt.expected)
			}
		})
	}
}

// TestNewTenantDEKID tests creating tenant DEKIDs.
func TestNewTenantDEKID(t *testing.T) {
	tests := []struct {
		name      string
		tenantID  string
		expected  DEKID
		shouldErr bool
	}{
		{
			name:      "valid tenant ID",
			tenantID:  "tenant-123",
			expected:  DEKID("dek:tenant:tenant-123"),
			shouldErr: false,
		},
		{
			name:      "UUID tenant ID",
			tenantID:  "550e8400-e29b-41d4-a716-446655440000",
			expected:  DEKID("dek:tenant:550e8400-e29b-41d4-a716-446655440000"),
			shouldErr: false,
		},
		{
			name:      "empty tenant ID",
			tenantID:  "",
			expected:  "",
			shouldErr: true,
		},
		{
			name:      "whitespace tenant ID",
			tenantID:  "   ",
			expected:  "",
			shouldErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Using defer/recover to catch panics if implementation uses panic
			// But we expect proper error handling
			result := NewTenantDEKID(tt.tenantID)

			if tt.shouldErr {
				// Empty result indicates error condition
				if result != "" {
					t.Errorf("NewTenantDEKID(%q) expected empty result for invalid input, got %q", tt.tenantID, result)
				}
			} else {
				if result != tt.expected {
					t.Errorf("NewTenantDEKID(%q) = %q, want %q", tt.tenantID, result, tt.expected)
				}
			}
		})
	}
}

// TestDEKID_String tests the String method.
func TestDEKID_String(t *testing.T) {
	tests := []struct {
		name     string
		dekid    DEKID
		expected string
	}{
		{
			name:     "global DEKID",
			dekid:    DEKIDGlobal,
			expected: "dek:global",
		},
		{
			name:     "tenant DEKID",
			dekid:    DEKID("dek:tenant:abc123"),
			expected: "dek:tenant:abc123",
		},
		{
			name:     "empty DEKID",
			dekid:    DEKID(""),
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := tt.dekid.String()
			if result != tt.expected {
				t.Errorf("DEKID.String() = %q, want %q", result, tt.expected)
			}
		})
	}
}

// TestDEKID_RoundTrip tests parsing and converting back to string.
func TestDEKID_RoundTrip(t *testing.T) {
	tests := []string{
		"dek:global",
		"dek:tenant:abc123",
		"dek:tenant:550e8400-e29b-41d4-a716-446655440000",
		"dek:tenant:org-prod-123",
	}

	for _, tt := range tests {
		t.Run(tt, func(t *testing.T) {
			dekid, err := ParseDEKID(tt)
			if err != nil {
				t.Fatalf("ParseDEKID(%q) error: %v", tt, err)
			}
			result := dekid.String()
			if result != tt {
				t.Errorf("Round trip: %q -> %q, want %q", tt, result, tt)
			}
		})
	}
}

// TestDEKID_EdgeCases tests edge cases and boundary conditions.
func TestDEKID_EdgeCases(t *testing.T) {
	t.Run("tenant ID with colons", func(t *testing.T) {
		// Tenant IDs with colons should work as the format is dek:tenant:{everything-else}
		input := "dek:tenant:org:team:id"
		dekid, err := ParseDEKID(input)
		if err != nil {
			t.Fatalf("ParseDEKID(%q) error: %v", input, err)
		}
		if dekid != DEKID(input) {
			t.Errorf("ParseDEKID(%q) = %q, want the input", input, dekid)
		}
	})

	t.Run("case sensitivity", func(t *testing.T) {
		// DEKIDs should be case-sensitive
		_, err := ParseDEKID("DEK:GLOBAL")
		if err == nil {
			t.Error("ParseDEKID(\"DEK:GLOBAL\") should return error for uppercase prefix")
		}
	})

	t.Run("special characters in tenant ID", func(t *testing.T) {
		specialChars := []string{
			"dek:tenant:id-with-dashes",
			"dek:tenant:id_with_underscores",
			"dek:tenant:id.with.dots",
		}

		for _, input := range specialChars {
			dekid, err := ParseDEKID(input)
			if err != nil {
				t.Errorf("ParseDEKID(%q) should accept special characters, got error: %v", input, err)
			}
			if dekid != DEKID(input) {
				t.Errorf("ParseDEKID(%q) = %q, want the input", input, dekid)
			}
		}
	})
}

// TestDEKIDGlobal_Constant tests the global constant is correctly defined.
func TestDEKIDGlobal_Constant(t *testing.T) {
	if DEKIDGlobal != DEKID("dek:global") {
		t.Errorf("DEKIDGlobal = %q, want %q", DEKIDGlobal, "dek:global")
	}
}

// TestParseDEKID_DatabaseFormat tests parsing database-format DEKIDs.
func TestParseDEKID_DatabaseFormat(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		expected    DEKID
		wantErr     bool
		expectedErr error
	}{
		{
			name:     "valid database DEKID",
			input:    "dek:tenant:tenant-123:db:mydb",
			expected: DEKID("dek:tenant:tenant-123:db:mydb"),
		},
		{
			name:     "database DEKID with UUID tenant",
			input:    "dek:tenant:550e8400-e29b-41d4-a716-446655440000:db:analytics",
			expected: DEKID("dek:tenant:550e8400-e29b-41d4-a716-446655440000:db:analytics"),
		},
		{
			name:        "database DEKID with empty tenant",
			input:       "dek:tenant::db:mydb",
			wantErr:     true,
			expectedErr: ErrInvalidTenantID,
		},
		{
			name:        "database DEKID with empty db name",
			input:       "dek:tenant:tenant-123:db:",
			wantErr:     true,
			expectedErr: ErrInvalidDBName,
		},
		{
			name:        "trailing db without name",
			input:       "dek:tenant:tenant-123:db",
			wantErr:     true,
			expectedErr: ErrInvalidDBName,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ParseDEKID(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseDEKID(%q) expected error, got result: %q", tt.input, result)
				}
				if tt.expectedErr != nil && err != tt.expectedErr {
					t.Errorf("ParseDEKID(%q) error = %v, want %v", tt.input, err, tt.expectedErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseDEKID(%q) unexpected error: %v", tt.input, err)
			}
			if result != tt.expected {
				t.Errorf("ParseDEKID(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}
