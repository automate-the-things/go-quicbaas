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

package mcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	kctypes "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	cryptoclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/crypto"
	otclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objecttransfer"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

const (
	cryptoServiceName         = "quicbaas.Crypto"
	objectTransferServiceName = "quicbaas.ObjectTransfer"

	toolNameTimestamp = "2026-12-24T10:00:00Z"
)

// wantToolArgs asserts the decoded tool arguments are exactly want.
func wantToolArgs(want map[string]interface{}) func(*testing.T, map[string]interface{}) {
	return func(t *testing.T, args map[string]interface{}) {
		if !reflect.DeepEqual(args, want) {
			t.Errorf("tool arguments = %v, want %v", args, want)
		}
	}
}

// refuseToolCall fails the test when the request reaches the tool.
func refuseToolCall(t *testing.T, _ map[string]interface{}) {
	t.Error("a refused request must not reach the tool")
}

// toolNameVerbCase drives one verb through its SDK client.
type toolNameVerbCase struct {
	name    string
	service string
	method  string
	tool    string
	args    map[string]interface{}
	result  map[string]interface{}
	call    func(ctx context.Context, tr *Transport) (interface{}, error)
	want    interface{}
}

func toolNameVerbCases() []toolNameVerbCase {
	return []toolNameVerbCase{
		{
			name: "GenerateDataKey", service: cryptoServiceName, method: "GenerateDataKey",
			tool: "quicbaas_crypto_datakey",
			args: map[string]interface{}{"key_id": "master", "context": "Y3R4"},
			result: map[string]interface{}{
				"key_id": "master", "plaintext": "cGxhaW4=", "ciphertext_blob": "d3JhcHBlZA==",
				"timestamp": toolNameTimestamp,
			},
			call: func(ctx context.Context, tr *Transport) (interface{}, error) {
				return cryptoclient.NewClient(tr).GenerateDataKey(ctx,
					&cryptoclient.GenerateDataKeyRequest{KeyID: "master", Context: []byte("ctx")})
			},
			want: &cryptoclient.GenerateDataKeyResponse{
				KeyID: "master", Plaintext: []byte("plain"), CiphertextBlob: []byte("wrapped"),
			},
		},
		{
			name: "GenerateWrappedDataKey", service: cryptoServiceName, method: "GenerateWrappedDataKey",
			tool: "quicbaas_crypto_datakey_wrapped",
			args: map[string]interface{}{"key_id": "master"},
			result: map[string]interface{}{
				"key_id": "master", "ciphertext_blob": "d3JhcHBlZA==", "timestamp": toolNameTimestamp,
			},
			call: func(ctx context.Context, tr *Transport) (interface{}, error) {
				return cryptoclient.NewClient(tr).GenerateWrappedDataKey(ctx,
					&cryptoclient.GenerateWrappedDataKeyRequest{KeyID: "master"})
			},
			want: &cryptoclient.GenerateWrappedDataKeyResponse{
				KeyID: "master", CiphertextBlob: []byte("wrapped"),
			},
		},
		{
			name: "GenerateHMAC", service: cryptoServiceName, method: "GenerateHMAC",
			tool: "quicbaas_crypto_hmac",
			args: map[string]interface{}{"key_id": "mac", "message": "aGVsbG8=", "hash_algorithm": "SHA384"},
			result: map[string]interface{}{
				"key_id": "mac", "key_version": 3, "hmac": "bWFj", "hash_algorithm": "SHA384",
				"timestamp": toolNameTimestamp,
			},
			call: func(ctx context.Context, tr *Transport) (interface{}, error) {
				return cryptoclient.NewClient(tr).GenerateHMAC(ctx, &cryptoclient.GenerateHMACRequest{
					KeyID: "mac", Message: []byte("hello"), HashAlg: cryptoclient.HashSHA384,
				})
			},
			want: &cryptoclient.GenerateHMACResponse{
				KeyID: "mac", KeyVersion: 3, HMAC: []byte("mac"), HashAlg: cryptoclient.HashSHA384,
			},
		},
		{
			name: "GenerateRandom", service: cryptoServiceName, method: "GenerateRandom",
			tool: "quicbaas_crypto_random",
			args: map[string]interface{}{"num_bytes": float64(6)},
			result: map[string]interface{}{
				"random_bytes": "cmFuZG9t", "timestamp": toolNameTimestamp,
			},
			call: func(ctx context.Context, tr *Transport) (interface{}, error) {
				return cryptoclient.NewClient(tr).GenerateRandom(ctx,
					&cryptoclient.GenerateRandomRequest{NumBytes: 6})
			},
			want: &cryptoclient.GenerateRandomResponse{RandomBytes: []byte("random")},
		},
		{
			name: "FetchObject", service: objectTransferServiceName, method: "FetchObject",
			tool: "quicbaas_object_transfer_fetch",
			args: map[string]interface{}{
				"shard_id": float64(7), "object_ref": "bucket:key", "checksum": "3q0=", "request_id": "req-1",
			},
			result: map[string]interface{}{
				"object_ref": "bucket:key", "found": true, "timestamp": 1798106400,
				"data": "b2JqZWN0", "checksum": "dead", "size": 42,
				"compressed": true, "compression_algo": "zstd",
			},
			call: func(ctx context.Context, tr *Transport) (interface{}, error) {
				return otclient.NewClient(tr).FetchObject(ctx, &otclient.FetchObjectRequest{
					ShardID: 7, ObjectRef: "bucket:key", Checksum: []byte{0xde, 0xad}, RequestID: "req-1",
				})
			},
			want: &otclient.FetchObjectResponse{
				ObjectRef: "bucket:key", Data: []byte("object"), Checksum: []byte{0xde, 0xad}, Size: 42,
				Compressed: true, CompressionAlgo: otclient.CompressionZstd, Found: true,
			},
		},
	}
}

// TestToolNameMCP_Verbs drives each verb through its SDK client to the tool
// the server registers and asserts the arguments and the typed response.
func TestToolNameMCP_Verbs(t *testing.T) {
	for _, tc := range toolNameVerbCases() {
		t.Run(tc.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tc.tool, assertArgs: wantToolArgs(tc.args), result: tc.result,
			})
			defer cleanup()

			if got := ToolName(tc.service, tc.method); got != tc.tool {
				t.Errorf("ToolName = %q, want %q", got, tc.tool)
			}
			got, err := tc.call(context.Background(), tr)
			if err != nil {
				t.Fatalf("%s: %v", tc.method, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("response = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestToolNameMCP_ToolError checks a failing tool surfaces as an error.
func TestToolNameMCP_ToolError(t *testing.T) {
	for _, tc := range toolNameVerbCases() {
		t.Run(tc.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tc.tool, toolError: true,
				result: map[string]interface{}{"error": "backend refused the call"},
			})
			defer cleanup()

			_, err := tc.call(context.Background(), tr)
			if err == nil || !strings.Contains(err.Error(), "backend refused the call") {
				t.Errorf("err = %v, want the tool's error", err)
			}
		})
	}
}

// TestToolNameMCP_BadRequest checks a request of the wrong type, and a nil
// one, is refused before it reaches the tool.
func TestToolNameMCP_BadRequest(t *testing.T) {
	typedNil := map[string]interface{}{
		"GenerateDataKey":        (*service.GenerateDataKeyRequest)(nil),
		"GenerateWrappedDataKey": (*service.GenerateWrappedDataKeyRequest)(nil),
		"GenerateHMAC":           (*service.HMACRequest)(nil),
		"GenerateRandom":         (*service.GenerateRandomRequest)(nil),
		"FetchObject":            (*otclient.FetchObjectRequest)(nil),
	}
	for _, tc := range toolNameVerbCases() {
		requests := map[string]interface{}{
			"wrong type": &service.VerifyHMACRequest{},
			"nil":        nil,
			"typed nil":  typedNil[tc.method],
		}
		for name, req := range requests {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
					wantTool: tc.tool, assertArgs: refuseToolCall,
				})
				defer cleanup()

				_, err := tr.Request(context.Background(), tc.service, tc.method, req)
				if !sdkerrors.IsInvalidInput(err) {
					t.Errorf("err = %v, want InvalidInput", err)
				}
			})
		}
	}
}

// TestToolNameMCP_BadReply checks a reply that lacks a required field, or
// carries a badly encoded one, is an Internal error that does not repeat the
// field's value.
func TestToolNameMCP_BadReply(t *testing.T) {
	const badValue = "c2Vj!!cmV0"
	fields := map[string][]string{
		"GenerateDataKey":        {"plaintext", "ciphertext_blob"},
		"GenerateWrappedDataKey": {"ciphertext_blob"},
		"GenerateHMAC":           {"hmac"},
		"GenerateRandom":         {"random_bytes"},
		"FetchObject":            {"data", "checksum"},
	}
	// FetchObject requires these too; an empty object has empty data.
	missingOnly := map[string][]string{"FetchObject": {"found", "size", "compressed"}}

	run := func(t *testing.T, tc toolNameVerbCase, field string, value interface{}) {
		t.Helper()
		result := make(map[string]interface{}, len(tc.result))
		for k, v := range tc.result {
			result[k] = v
		}
		if value == nil {
			delete(result, field)
		} else {
			result[field] = value
		}
		tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: tc.tool, result: result})
		defer cleanup()

		got, err := tc.call(context.Background(), tr)
		if sdkerrors.Code(err) != sdkerrors.CodeInternal {
			t.Fatalf("response = %+v, err = %v, want an Internal error", got, err)
		}
		if strings.Contains(err.Error(), badValue) {
			t.Errorf("error repeats the reply's value: %v", err)
		}
		if strings.Contains(err.Error(), "not found") {
			t.Errorf("the reply was never read: %v", err)
		}
	}

	for _, tc := range toolNameVerbCases() {
		for _, field := range fields[tc.method] {
			t.Run(tc.name+"/missing "+field, func(t *testing.T) { run(t, tc, field, nil) })
			t.Run(tc.name+"/bad "+field, func(t *testing.T) { run(t, tc, field, badValue) })
			if tc.service == cryptoServiceName {
				t.Run(tc.name+"/empty "+field, func(t *testing.T) { run(t, tc, field, "") })
			}
		}
		for _, field := range missingOnly[tc.method] {
			t.Run(tc.name+"/missing "+field, func(t *testing.T) { run(t, tc, field, nil) })
		}
	}
}

// dataKeyRequests builds the request of both data key verbs with attrs.
func dataKeyRequests(attrs *kctypes.KeyAttributes) map[string]interface{} {
	return map[string]interface{}{
		"GenerateDataKey":        &service.GenerateDataKeyRequest{KeyID: "master", KeyAttributes: attrs},
		"GenerateWrappedDataKey": &service.GenerateWrappedDataKeyRequest{KeyID: "master", KeyAttributes: attrs},
	}
}

// TestToolNameMCP_DataKeyAlgorithms checks each algorithm the tool knows
// travels under the tool's own name for it.
func TestToolNameMCP_DataKeyAlgorithms(t *testing.T) {
	algorithms := map[kctypes.SymmetricAlgorithm]string{
		kctypes.SymmetricAES256GCM:         "AES-256-GCM",
		kctypes.SymmetricAES192GCM:         "AES-192-GCM",
		kctypes.SymmetricAES128GCM:         "AES-128-GCM",
		kctypes.SymmetricChaCha20Poly1305:  "CHACHA20-POLY1305",
		kctypes.SymmetricXChaCha20Poly1305: "XCHACHA20-POLY1305",
	}
	for algorithm, want := range algorithms {
		for method, req := range dataKeyRequests(&kctypes.KeyAttributes{SymmetricAlgorithm: algorithm}) {
			t.Run(method+"/"+want, func(t *testing.T) {
				tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
					wantTool:   ToolName(cryptoServiceName, method),
					assertArgs: wantToolArgs(map[string]interface{}{"key_id": "master", "algorithm": want}),
					result: map[string]interface{}{
						"key_id": "master", "plaintext": "cGxhaW4=", "ciphertext_blob": "d3JhcHBlZA==",
						"timestamp": toolNameTimestamp,
					},
				})
				defer cleanup()

				if _, err := tr.Request(context.Background(), cryptoServiceName, method, req); err != nil {
					t.Errorf("%s: %v", method, err)
				}
			})
		}
	}
}

// TestToolNameMCP_DataKeyAttributesRefused checks key attributes the tool
// cannot carry are refused: the server would silently issue an AES-256-GCM
// key for them.
func TestToolNameMCP_DataKeyAttributesRefused(t *testing.T) {
	refused := map[string]*kctypes.KeyAttributes{
		"unknown algorithm": {SymmetricAlgorithm: "aes512-gcm"},
		"no algorithm":      {},
		"other attribute":   {SymmetricAlgorithm: kctypes.SymmetricAES256GCM, Exportable: true},
	}
	for name, attrs := range refused {
		for method, req := range dataKeyRequests(attrs) {
			t.Run(method+"/"+name, func(t *testing.T) {
				tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
					wantTool: ToolName(cryptoServiceName, method), assertArgs: refuseToolCall,
				})
				defer cleanup()

				_, err := tr.Request(context.Background(), cryptoServiceName, method, req)
				if !sdkerrors.IsInvalidInput(err) {
					t.Errorf("err = %v, want InvalidInput", err)
				}
			})
		}
	}
}

// TestToolNameMCP_FetchObjectNotFound checks the reply for an absent object,
// which carries no data, checksum or size, is a response and not an error.
func TestToolNameMCP_FetchObjectNotFound(t *testing.T) {
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
		wantTool:   "quicbaas_object_transfer_fetch",
		assertArgs: wantToolArgs(map[string]interface{}{"shard_id": float64(7), "object_ref": "bucket:gone"}),
		result: map[string]interface{}{
			"object_ref": "bucket:gone", "found": false, "timestamp": 1798106400,
			"error_message": "object not present",
		},
	})
	defer cleanup()

	got, err := otclient.NewClient(tr).FetchObject(context.Background(),
		&otclient.FetchObjectRequest{ShardID: 7, ObjectRef: "bucket:gone"})
	if err != nil {
		t.Fatalf("FetchObject: %v", err)
	}
	want := &otclient.FetchObjectResponse{ObjectRef: "bucket:gone", ErrorMessage: "object not present"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("response = %+v, want %+v", got, want)
	}
}

// TestToolNameMCP_FetchObjectShardUnrounded checks a shard number above 2^53
// is encoded exactly.
func TestToolNameMCP_FetchObjectShardUnrounded(t *testing.T) {
	args, err := fetchObjectArgs(&otclient.FetchObjectRequest{ShardID: 1<<53 + 1, ObjectRef: "bucket:key"})
	if err != nil {
		t.Fatalf("fetchObjectArgs: %v", err)
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	const want = `{"object_ref":"bucket:key","shard_id":9007199254740993}`
	if string(encoded) != want {
		t.Errorf("encoded arguments = %s, want %s", encoded, want)
	}
}

// TestToolNameMCP_SecretListVersions drives ListVersions through the secrets
// client to the tool the server registers.
func TestToolNameMCP_SecretListVersions(t *testing.T) {
	const tool = "quicbaas_secrets_versions"
	created := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	ownTenant := map[string]interface{}{"secret_id": "app/db"}

	cases := []struct {
		name     string
		tenant   string
		args     map[string]interface{}
		result   map[string]interface{}
		want     []secrets.SecretVersionInfo
		wantCode sdkerrors.ErrorCode
	}{
		{
			name: "two versions", args: ownTenant,
			result: map[string]interface{}{
				"versions": []interface{}{
					map[string]interface{}{
						"secret_id": "app/db", "version": 1, "data": "b25l",
						"metadata":   map[string]interface{}{"env": "dev"},
						"created_at": "2026-12-24T10:00:00Z", "created_by": "alice",
					},
					map[string]interface{}{
						"secret_id": "app/db", "version": 2, "data": "dHdv",
						"metadata":   map[string]interface{}{"env": "prod"},
						"created_at": "2026-12-24T11:00:00Z", "created_by": "bob",
					},
				},
				"has_more": false, "timestamp": toolNameTimestamp,
			},
			want: []secrets.SecretVersionInfo{
				{
					SecretID: "app/db", Version: 1, Data: []byte("one"),
					Metadata: map[string]string{"env": "dev"}, CreatedAt: created, CreatedBy: "alice",
				},
				{
					SecretID: "app/db", Version: 2, Data: []byte("two"),
					Metadata:  map[string]string{"env": "prod"},
					CreatedAt: created.Add(time.Hour), CreatedBy: "bob",
				},
			},
		},
		{
			name: "no versions", args: ownTenant,
			result: map[string]interface{}{
				"versions": []interface{}{}, "has_more": false, "timestamp": toolNameTimestamp,
			},
			want: []secrets.SecretVersionInfo{},
		},
		{
			name: "named tenant", tenant: "tenant-a",
			args: map[string]interface{}{"secret_id": "app/db", "tenant_id": "tenant-a"},
			result: map[string]interface{}{
				"versions": []interface{}{}, "has_more": false, "timestamp": toolNameTimestamp,
			},
			want: []secrets.SecretVersionInfo{},
		},
		{
			// The client response has no cursor, so a partial list must not
			// pass for the whole one.
			name: "more versions than returned", args: ownTenant,
			result: map[string]interface{}{
				"versions": []interface{}{}, "has_more": true, "next_cursor": "c1",
				"timestamp": toolNameTimestamp,
			},
			wantCode: sdkerrors.CodeInternal,
		},
		{
			name: "null version", args: ownTenant,
			result: map[string]interface{}{
				"versions": []interface{}{nil}, "has_more": false, "timestamp": toolNameTimestamp,
			},
			wantCode: sdkerrors.CodeInternal,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tool, assertArgs: wantToolArgs(tc.args), result: tc.result,
			})
			defer cleanup()

			ctx := context.Background()
			if tc.tenant != "" {
				ctx = transport.ContextWithTenant(ctx, tc.tenant)
			}
			got, err := secrets.NewClient(tr).ListVersions(ctx, "app/db")
			if tc.wantCode != sdkerrors.CodeUnknown {
				if sdkerrors.Code(err) != tc.wantCode || strings.Contains(err.Error(), "not found") {
					t.Fatalf("response = %+v, err = %v, want %s from the reply", got, err, tc.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("ListVersions: %v", err)
			}
			if !reflect.DeepEqual(got.Versions, tc.want) {
				t.Errorf("versions = %+v, want %+v", got.Versions, tc.want)
			}
		})
	}
}
