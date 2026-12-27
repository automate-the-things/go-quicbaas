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
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

func TestFormatSecretsGetResponse_RawValue(t *testing.T) {
	format := func(t *testing.T, payload []byte, format string) []byte {
		t.Helper()
		var buf bytes.Buffer
		resp := &service.GetSecretResponse{SecretID: "a/b", Version: 2, Data: payload}
		require.NoError(t, formatSecretsGetResponse(resp, format, &buf))
		return buf.Bytes()
	}

	tests := []struct {
		name    string
		payload []byte
		table   string
	}{
		{"text", []byte("not-json"), "not-json"},
		{"array", []byte(`["a"]`), `["a"]`},
		{"string", []byte(`"text"`), `"text"`},
		{"null", []byte("null"), "null"},
		{"tabs", []byte("a\tb\nc"), "a\tb\nc"},
		{"empty", nil, ""},
		{"binary", []byte{0xff, 0x00, 0x01}, "/wAB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, string(tt.payload), string(format(t, tt.payload, "raw")))

			decoders := map[string]func([]byte, interface{}) error{"json": json.Unmarshal, "yaml": yaml.Unmarshal}
			for name, decode := range decoders {
				var out map[string]interface{}
				require.NoError(t, decode(format(t, tt.payload, name), &out), name)
				data, ok := out["data"].(string)
				require.True(t, ok, "%s: data is %T", name, out["data"])
				got, err := base64.StdEncoding.DecodeString(data)
				require.NoError(t, err, name)
				assert.Equal(t, string(tt.payload), string(got), name)
			}

			table := string(format(t, tt.payload, "table"))
			assert.Contains(t, table, "Secret ID:")
			assert.Contains(t, table, "\nData:\n  "+tt.table+"\n")
		})
	}

	t.Run("object", func(t *testing.T) {
		payload := []byte(`{"user":"admin"}`)
		var out map[string]interface{}
		require.NoError(t, json.Unmarshal(format(t, payload, "json"), &out))
		assert.Equal(t, map[string]interface{}{"user": "admin"}, out["data"])
		assert.Equal(t, "user=admin\n", string(format(t, payload, "raw")))
	})
}
