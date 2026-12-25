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
	"context"
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// kmsToolCall is one tool call the fake MCP transport received.
type kmsToolCall struct {
	method string
	args   map[string]interface{}
}

// newRecordingKMSClient returns an MCP KMS client whose transport records the
// last call and answers every call with reply.
func newRecordingKMSClient(reply map[string]interface{}) (*mcpKMSClient, *kmsToolCall) {
	call := &kmsToolCall{}
	tr := &mockMCPTransport{
		requestFunc: func(_ context.Context, _, method string, req interface{}) (interface{}, error) {
			args, ok := req.(map[string]interface{})
			if !ok {
				return nil, fmt.Errorf("unexpected request type %T", req)
			}
			call.method, call.args = method, args
			return toolResp(reply), nil
		},
	}
	return &mcpKMSClient{sdk: &mockSDKClientForMCP{mockTransport: tr}}, call
}

// requireBase64Arg requires that the recorded call sent field as the base64
// form of want.
func requireBase64Arg(t *testing.T, call *kmsToolCall, method, field string, want []byte) {
	t.Helper()
	require.Equal(t, method, call.method)
	sent, ok := call.args[field].(string)
	require.True(t, ok, "%s is sent as %T, not as a string", field, call.args[field])
	got, err := base64.StdEncoding.Strict().DecodeString(sent)
	require.NoError(t, err, "%s is not base64", field)
	require.Equal(t, want, got)
}

// The MCP tools take and return binary fields as base64, so every byte value
// must survive the way to the server and back.
func TestMCPKMSClient_BinaryFieldsAreBase64(t *testing.T) {
	ctx := context.Background()

	for _, payload := range [][]byte{[]byte("test"), {0x00, 0xff, 0xfe}} {
		encoded := base64.StdEncoding.EncodeToString(payload)

		t.Run(fmt.Sprintf("%x", payload), func(t *testing.T) {
			t.Run("import sends key_material", func(t *testing.T) {
				client, call := newRecordingKMSClient(map[string]interface{}{"key_id": "k1"})
				_, err := client.KMSImportKey(ctx, &service.ImportKeyRequest{Name: "k1", KeyMaterial: payload})
				require.NoError(t, err)
				requireBase64Arg(t, call, "quicbaas_kms_import_key", "key_material", payload)
			})

			t.Run("unwrap sends wrapped_key", func(t *testing.T) {
				client, call := newRecordingKMSClient(map[string]interface{}{"key_id": "k1"})
				_, err := client.KMSUnwrapKey(ctx, &service.UnwrapKeyRequest{KeyID: "k1", WrappedKey: payload})
				require.NoError(t, err)
				requireBase64Arg(t, call, "quicbaas_kms_unwrap_key", "wrapped_key", payload)
			})

			t.Run("encrypt sends plaintext and returns ciphertext", func(t *testing.T) {
				client, call := newRecordingKMSClient(map[string]interface{}{"key_id": "k1", "ciphertext": encoded})
				resp, err := client.KMSEncrypt(ctx, &service.EncryptRequest{KeyID: "k1", Plaintext: payload})
				require.NoError(t, err)
				requireBase64Arg(t, call, "quicbaas_kms_encrypt", "plaintext", payload)
				require.Equal(t, payload, resp.Ciphertext)
			})

			t.Run("decrypt sends ciphertext and returns plaintext", func(t *testing.T) {
				client, call := newRecordingKMSClient(map[string]interface{}{"key_id": "k1", "plaintext": encoded})
				resp, err := client.KMSDecrypt(ctx, &service.DecryptRequest{KeyID: "k1", Ciphertext: payload})
				require.NoError(t, err)
				requireBase64Arg(t, call, "quicbaas_kms_decrypt", "ciphertext", payload)
				require.Equal(t, payload, resp.Plaintext)
			})

			t.Run("export returns wrapped_key", func(t *testing.T) {
				client, call := newRecordingKMSClient(map[string]interface{}{"key_id": "k1", "wrapped_key": encoded})
				resp, err := client.KMSExportKey(ctx, &service.ExportKeyRequest{KeyID: "k1"})
				require.NoError(t, err)
				require.Equal(t, "quicbaas_kms_export_key", call.method)
				require.Equal(t, payload, resp.WrappedKey)
			})
		})
	}
}

// A reply whose binary field is not base64 is an error, never raw bytes.
func TestMCPKMSClient_BadBase64ReplyIsAnError(t *testing.T) {
	ctx := context.Background()
	const bad = "not base64!"

	t.Run("encrypt", func(t *testing.T) {
		client, _ := newRecordingKMSClient(map[string]interface{}{"ciphertext": bad})
		resp, err := client.KMSEncrypt(ctx, &service.EncryptRequest{KeyID: "k1", Plaintext: []byte("test")})
		require.Error(t, err)
		require.Nil(t, resp)
	})

	t.Run("decrypt", func(t *testing.T) {
		client, _ := newRecordingKMSClient(map[string]interface{}{"plaintext": bad})
		resp, err := client.KMSDecrypt(ctx, &service.DecryptRequest{KeyID: "k1", Ciphertext: []byte("test")})
		require.Error(t, err)
		require.Nil(t, resp)
	})

	t.Run("export", func(t *testing.T) {
		client, _ := newRecordingKMSClient(map[string]interface{}{"wrapped_key": bad})
		resp, err := client.KMSExportKey(ctx, &service.ExportKeyRequest{KeyID: "k1"})
		require.Error(t, err)
		require.Nil(t, resp)
	})
}
