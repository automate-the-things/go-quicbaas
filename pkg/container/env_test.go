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

package container

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// credentialFixture stands in for the provider credentials
// resolveAccount merges into a spawn's environment. Every assertion in this
// file is "this string must not appear anywhere an unprivileged local user or a
// log reader can see it".
const credentialFixture = "fixture-credential-value"

// TestValidateEnvEntry covers the entries the line-oriented env-file format
// cannot carry. The newline case is the important one: it would inject a
// variable the spec never declared and the configuration digest never measured.
func TestValidateEnvEntry(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		key     string
		value   string
		wantErr bool
	}{
		{name: "OrdinaryEntry", key: "ANTHROPIC_API_KEY", value: credentialFixture},
		{name: "EmptyValueIsFine", key: "EMPTY", value: ""},
		{name: "ValueWithEqualsAndHashIsFine", key: "JSON", value: `{"a":"b=c#d"}`},
		{name: "EmptyKey", key: "", value: "x", wantErr: true},
		{name: "KeyWithEquals", key: "A=B", value: "x", wantErr: true},
		{name: "KeyWithSpace", key: "A B", value: "x", wantErr: true},
		{name: "KeyWithNewline", key: "A\nB", value: "x", wantErr: true},
		{name: "CommentKey", key: "#A", value: "x", wantErr: true},
		{name: "ValueWithNewline", key: "A", value: "x\nB=y", wantErr: true},
		{name: "ValueWithCarriageReturn", key: "A", value: "x\rB=y", wantErr: true},
		{name: "ValueWithNUL", key: "A", value: "x\x00y", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateEnvEntry(tc.key, tc.value)
			if tc.wantErr {
				var validErr *InputValidationError
				if !errors.As(err, &validErr) {
					t.Fatalf("expected InputValidationError, got %T: %v", err, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestContainerEnvFileError(t *testing.T) {
	t.Parallel()

	err := &ContainerEnvFileError{Operation: "write", Cause: os.ErrPermission}
	if !errors.Is(err, ErrContainerEnvFile) {
		t.Error("expected errors.Is(err, ErrContainerEnvFile)")
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Error("expected the cause to be unwrapped")
	}
	if !strings.Contains(err.Error(), "write") {
		t.Errorf("Error() = %q, want it to name the failed operation", err.Error())
	}

	bare := &ContainerEnvFileError{}
	if !errors.Is(bare, ErrContainerEnvFile) {
		t.Error("expected a causeless error to still match the sentinel")
	}
}
