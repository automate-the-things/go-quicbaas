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
	"sort"
	"strings"
)

// SortedEnvKeys returns env's keys in ascending order. Go randomizes map
// iteration, so every consumer that must be reproducible (the env file, the
// argument vector, the configuration digest) goes through a sorted key list.
func SortedEnvKeys(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ValidateContainerEnv checks that every entry can be represented faithfully
// in the env-file format. It is called from ContainerSpec.Validate, so an
// unrepresentable entry fails the launch before any file is written.
func ValidateContainerEnv(env map[string]string) error {
	for _, k := range SortedEnvKeys(env) {
		if err := validateEnvEntry(k, env[k]); err != nil {
			return err
		}
	}
	return nil
}

// validateEnvEntry rejects a single environment entry the env-file format
// cannot carry.
//
// These are not cosmetic rules. A value containing a newline would be parsed
// as a second "KEY=VALUE" line, which is an environment-injection primitive:
// a credential store (or a caller-supplied env map) could otherwise smuggle
// variables the spec never declared — and the digest never measured — into the
// container. A key containing "=" or whitespace, or one starting with "#",
// would be silently dropped or mis-split by the runtime's parser. Failing
// closed is the only honest option: there is no argv fallback, by design.
func validateEnvEntry(key, value string) error {
	field := "env[" + key + "]"
	switch {
	case key == "":
		return &InputValidationError{Field: "env", Message: "environment variable name cannot be empty"}
	case strings.ContainsRune(key, '='):
		return &InputValidationError{Field: field, Message: "environment variable name cannot contain '='"}
	case strings.HasPrefix(key, "#"):
		return &InputValidationError{
			Field:   field,
			Message: "environment variable name cannot start with '#': the runtime env-file parser would treat it as a comment",
		}
	case containsEnvFileControlChar(key):
		return &InputValidationError{
			Field:   field,
			Message: "environment variable name cannot contain whitespace or control characters",
		}
	case strings.ContainsAny(value, "\n\r"):
		return &InputValidationError{
			Field:   field,
			Message: "environment variable value cannot contain a newline: the runtime env-file format is line-oriented and a second line would inject an undeclared variable",
		}
	case strings.ContainsRune(value, 0):
		return &InputValidationError{Field: field, Message: "environment variable value cannot contain a NUL byte"}
	}
	return nil
}

// containsEnvFileControlChar reports whether s holds any byte the env-file
// parser treats as a separator or cannot round-trip: space, tab, CR, LF, NUL
// or any other ASCII control character.
func containsEnvFileControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] == 0x7f {
			return true
		}
	}
	return false
}
