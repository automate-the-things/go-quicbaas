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
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	clisecrets "github.com/jeremyhahn/go-quicbaas/pkg/cli/secrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

func TestSecretsFormatters_YAML(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	secretValue := []byte{0xff, 0x00, 'v'}

	tests := []struct {
		name   string
		format func(format string, w io.Writer) error
	}{
		{"rotate", func(f string, w io.Writer) error {
			return formatSecretsRotateResponse(&service.RotateSecretResponse{SecretID: "a/b", OldVersion: 1, NewVersion: 2, Timestamp: at}, f, w)
		}},
		{"store", func(f string, w io.Writer) error {
			return formatSecretsStoreResponse(&service.StoreSecretResponse{SecretID: "a/b", Version: 3, Timestamp: at}, f, w)
		}},
		{"get", func(f string, w io.Writer) error {
			return formatSecretsGetResponse(&service.GetSecretResponse{
				SecretID: "a/b", Version: 3, CreatedAt: at,
				Data: []byte(`{"user":"admin","port":5432,"nested":{"on":true}}`),
			}, f, w)
		}},
		{"list", func(f string, w io.Writer) error {
			return formatSecretsListResponse(&service.ListSecretsResponse{
				Secrets: []*service.Secret{{SecretID: "a/b", Name: "b", CurrentVersion: 2, CreatedAt: at, UpdatedAt: at}},
			}, f, w)
		}},
		{"delete", func(f string, w io.Writer) error {
			return formatSecretsDeleteResponse(&service.DeleteSecretResponse{SecretID: "a/b", Deleted: true, Timestamp: at}, f, w)
		}},
		{"versions", func(f string, w io.Writer) error {
			return formatSecretsVersionsResponse(&service.ListSecretVersionsResponse{
				Versions: []*service.SecretVersion{{SecretID: "a/b", Version: 1, Data: secretValue, CreatedAt: at, CreatedBy: "me"}},
			}, f, w)
		}},
		{"rollback", func(f string, w io.Writer) error {
			return formatSecretsRollbackResponse(&service.RollbackSecretResponse{SecretID: "a/b", NewVersion: 4, Timestamp: at}, f, w)
		}},
		{"status", func(f string, w io.Writer) error {
			return formatSecretsStatusResponse(&service.UpdateSecretStatusResponse{
				SecretID: "a/b", OldStatus: service.SecretStatusEnabled, NewStatus: service.SecretStatusDisabled, Timestamp: at,
			}, f, w)
		}},
		{"get-prefix", func(f string, w io.Writer) error {
			return formatSecretsGetPrefixResponse(&service.GetSecretsByPrefixResponse{
				Secrets:    map[string]map[string][]byte{"a/b": {"key": secretValue}},
				Metadata:   map[string]map[string]string{"a/b": {"team": "x"}},
				Version:    7,
				NextCursor: "next",
				HasMore:    true,
				TotalCount: 9,
				Timestamp:  at,
			}, f, w)
		}},
		{"watch", func(f string, w io.Writer) error {
			return formatSecretsWatchChange(&service.SecretChange{
				Path: "a/b", ChangeType: service.SecretChangeUpdated, Version: 5, Timestamp: at,
				Data: map[string][]byte{"key": secretValue}, Metadata: map[string]string{"team": "x"},
			}, f, w)
		}},
		{"fetch", func(f string, w io.Writer) error {
			return formatFetchResult(&clisecrets.FetchResult{SecretsCount: 1, KeysCount: 2, FilesWritten: []string{"x", "y"}}, f, w)
		}},
	}
	require.Len(t, tests, 11)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var yamlOut, jsonOut bytes.Buffer
			require.NoError(t, tt.format("yaml", &yamlOut))
			require.NoError(t, tt.format("json", &jsonOut))
			assert.False(t, json.Valid(yamlOut.Bytes()), "the YAML output is JSON")

			var fromYAML, fromJSON map[string]interface{}
			require.NoError(t, yaml.Unmarshal(yamlOut.Bytes(), &fromYAML), yamlOut.String())
			require.NoError(t, json.Unmarshal(jsonOut.Bytes(), &fromJSON))
			require.NotEmpty(t, fromJSON)
			require.Len(t, fromYAML, len(fromJSON))
			for key, want := range fromJSON {
				require.Contains(t, fromYAML, key)
				wantJSON, err := json.Marshal(want)
				require.NoError(t, err)
				gotJSON, err := json.Marshal(fromYAML[key])
				require.NoError(t, err)
				assert.JSONEq(t, string(wantJSON), string(gotJSON), key)
			}
		})
	}

	t.Run("get-prefix value is base64", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, formatSecretsGetPrefixResponse(&service.GetSecretsByPrefixResponse{
			Secrets: map[string]map[string][]byte{"a/b": {"key": secretValue}},
		}, "yaml", &out))
		var got struct {
			Secrets map[string]map[string]string `yaml:"secrets"`
		}
		require.NoError(t, yaml.Unmarshal(out.Bytes(), &got))
		assert.Equal(t, "/wB2", got.Secrets["a/b"]["key"])
	})
}

func TestFormatSecretsWatchChange_YAMLDocuments(t *testing.T) {
	var out bytes.Buffer
	for _, path := range []string{"a/one", "a/two"} {
		require.NoError(t, formatSecretsWatchChange(&service.SecretChange{
			Path: path, ChangeType: service.SecretChangeUpdated, Version: 1,
		}, "yaml", &out))
	}

	decoder := yaml.NewDecoder(&out)
	for _, path := range []string{"a/one", "a/two"} {
		var doc map[string]interface{}
		require.NoError(t, decoder.Decode(&doc))
		assert.Equal(t, path, doc["path"])
	}
	var extra interface{}
	assert.ErrorIs(t, decoder.Decode(&extra), io.EOF)
}

func TestWriteSecretsYAML_Values(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, writeSecretsYAML(&out, map[string]interface{}{
		"big":     int64(9007199254740993),
		"nested":  []interface{}{map[string]interface{}{"big": int64(9007199254740993)}},
		"digits":  "123",
		"boolean": "true",
		"mapping": "a: b",
	}))

	var got map[string]interface{}
	require.NoError(t, yaml.Unmarshal(out.Bytes(), &got), out.String())
	assert.Equal(t, map[string]interface{}{
		"big":     9007199254740993,
		"nested":  []interface{}{map[string]interface{}{"big": 9007199254740993}},
		"digits":  "123",
		"boolean": "true",
		"mapping": "a: b",
	}, got)
}
