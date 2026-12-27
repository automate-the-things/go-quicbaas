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

package main

import (
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestTruncateString_CountsCharacters(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxLen   int
		expected string
	}{
		{name: "accented text is cut with an ellipsis", input: "éééééééééé", maxLen: 8, expected: "ééééé..."},
		{name: "accented text of the exact length", input: "ééééé", maxLen: 5, expected: "ééééé"},
		{name: "no room for an ellipsis", input: "ééééé", maxLen: 3, expected: "ééé"},
		{name: "Japanese text of the exact length", input: "日本語のテナント名", maxLen: 9, expected: "日本語のテナント名"},
		{name: "Japanese text is cut with an ellipsis", input: "日本語のテナント名", maxLen: 7, expected: "日本語の..."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateString(tt.input, tt.maxLen)
			assert.Equal(t, tt.expected, got)
			assert.True(t, utf8.ValidString(got), "result %q is not valid UTF-8", got)
		})
	}
}
