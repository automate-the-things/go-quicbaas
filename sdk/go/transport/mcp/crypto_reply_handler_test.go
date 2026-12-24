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

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/crypto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

var cryptoReplyTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// cryptoReplyCase is one Crypto verb: the client call, the tool and arguments
// it must reach, the server's reply and the result the client must return.
type cryptoReplyCase struct {
	method   string
	tool     string
	call     func(c crypto.Client) (interface{}, error)
	wantArgs map[string]interface{}
	reply    interface{}
	want     interface{}
}

func cryptoReplyCases() []cryptoReplyCase {
	ctx := context.Background()
	return []cryptoReplyCase{
		{
			method: "Encrypt",
			tool:   "quicbaas_crypto_encrypt",
			call: func(c crypto.Client) (interface{}, error) {
				return c.Encrypt(ctx, &crypto.EncryptRequest{KeyID: "k1", Plaintext: []byte("plain"), Context: []byte("aad")})
			},
			wantArgs: map[string]interface{}{"key_id": "k1", "plaintext": b64("plain"), "context": b64("aad")},
			reply: &service.EncryptResponse{
				KeyID: "k1", KeyVersion: 3, Ciphertext: []byte("sealed"), Nonce: []byte("nonce"), Timestamp: cryptoReplyTime,
			},
			want: &crypto.EncryptResponse{Ciphertext: []byte("sealed"), KeyVersion: 3},
		},
		{
			method: "Decrypt",
			tool:   "quicbaas_crypto_decrypt",
			call: func(c crypto.Client) (interface{}, error) {
				return c.Decrypt(ctx, &crypto.DecryptRequest{KeyID: "k1", Ciphertext: []byte("sealed"), Context: []byte("aad"), KeyVersion: 3})
			},
			wantArgs: map[string]interface{}{
				"key_id": "k1", "ciphertext": b64("sealed"), "context": b64("aad"), "key_version": float64(3),
			},
			reply: &service.DecryptResponse{KeyID: "k1", KeyVersion: 3, Plaintext: []byte("plain"), Timestamp: cryptoReplyTime},
			want:  &crypto.DecryptResponse{Plaintext: []byte("plain")},
		},
		{
			method: "Verify",
			tool:   "quicbaas_crypto_verify",
			call: func(c crypto.Client) (interface{}, error) {
				return c.Verify(ctx, &crypto.VerifyRequest{
					KeyID: "k1", Data: []byte("msg"), Signature: []byte("sig"), HashAlg: crypto.HashSHA384,
				})
			},
			wantArgs: map[string]interface{}{
				"key_id": "k1", "message": b64("msg"), "signature": b64("sig"), "hash_algorithm": string(service.HashAlgSHA384),
			},
			reply: &service.VerifyResponse{KeyID: "k1", KeyVersion: 3, Valid: true, Timestamp: cryptoReplyTime},
			want:  &crypto.VerifyResponse{Valid: true},
		},
		{
			method: "Rewrap",
			tool:   "quicbaas_crypto_rewrap",
			call: func(c crypto.Client) (interface{}, error) {
				return c.Rewrap(ctx, &crypto.RewrapRequest{
					KeyID: "k1", Ciphertext: []byte("sealed"), Context: []byte("aad"), Nonce: []byte("nonce"),
				})
			},
			wantArgs: map[string]interface{}{
				"key_id": "k1", "ciphertext": b64("sealed"), "context": b64("aad"), "nonce": b64("nonce"),
			},
			reply: &service.RewrapResponse{
				KeyID: "k1", OldKeyVersion: 3, NewKeyVersion: 4, Ciphertext: []byte("resealed"), Nonce: []byte("nonce2"),
				Timestamp: cryptoReplyTime,
			},
			want: &crypto.RewrapResponse{
				KeyID: "k1", OldKeyVersion: 3, NewKeyVersion: 4, Ciphertext: []byte("resealed"), Nonce: []byte("nonce2"),
			},
		},
		{
			method: "EncryptBatch",
			tool:   "quicbaas_crypto_encrypt_batch",
			call: func(c crypto.Client) (interface{}, error) {
				return c.EncryptBatch(ctx, &crypto.EncryptBatchRequest{KeyID: "k1", Items: []crypto.BatchEncryptItem{
					{Plaintext: []byte("one"), Context: []byte("aad")}, {Plaintext: []byte("two")},
				}})
			},
			wantArgs: map[string]interface{}{"key_id": "k1", "items": []interface{}{
				map[string]interface{}{"plaintext": b64("one"), "context": b64("aad")},
				map[string]interface{}{"plaintext": b64("two")},
			}},
			reply: &service.EncryptBatchResponse{
				KeyID: "k1", KeyVersion: 3, Timestamp: cryptoReplyTime,
				Results: []service.BatchEncryptResult{
					{Ciphertext: []byte("sealed"), Nonce: []byte("nonce")}, {Error: "item refused"},
				},
			},
			want: &crypto.EncryptBatchResponse{KeyID: "k1", KeyVersion: 3, Results: []crypto.BatchEncryptResult{
				{Ciphertext: []byte("sealed"), Nonce: []byte("nonce")}, {Error: "item refused"},
			}},
		},
		{
			method: "DecryptBatch",
			tool:   "quicbaas_crypto_decrypt_batch",
			call: func(c crypto.Client) (interface{}, error) {
				return c.DecryptBatch(ctx, &crypto.DecryptBatchRequest{KeyID: "k1", Items: []crypto.BatchDecryptItem{
					{Ciphertext: []byte("one"), Context: []byte("aad"), Nonce: []byte("nonce")}, {Ciphertext: []byte("two")},
				}})
			},
			wantArgs: map[string]interface{}{"key_id": "k1", "items": []interface{}{
				map[string]interface{}{"ciphertext": b64("one"), "context": b64("aad"), "nonce": b64("nonce")},
				map[string]interface{}{"ciphertext": b64("two")},
			}},
			reply: &service.DecryptBatchResponse{
				KeyID: "k1", Timestamp: cryptoReplyTime,
				Results: []service.BatchDecryptResult{{Plaintext: []byte("plain")}, {Error: "item refused"}},
			},
			want: &crypto.DecryptBatchResponse{KeyID: "k1", Results: []crypto.BatchDecryptResult{
				{Plaintext: []byte("plain")}, {Error: "item refused"},
			}},
		},
		{
			method: "VerifyHMAC",
			tool:   "quicbaas_crypto_verify_hmac",
			call: func(c crypto.Client) (interface{}, error) {
				return c.VerifyHMAC(ctx, &crypto.VerifyHMACRequest{
					KeyID: "k1", Message: []byte("msg"), HMAC: []byte("mac"), HashAlg: crypto.HashSHA512, KeyVersion: 3,
				})
			},
			wantArgs: map[string]interface{}{
				"key_id": "k1", "message": b64("msg"), "hmac": b64("mac"),
				"hash_algorithm": string(service.HashAlgSHA512), "key_version": float64(3),
			},
			reply: &service.VerifyHMACResponse{KeyID: "k1", KeyVersion: 3, Valid: true, Timestamp: cryptoReplyTime},
			want:  &crypto.VerifyHMACResponse{Valid: true},
		},
		{
			method: "Hash",
			tool:   "quicbaas_crypto_hash",
			call: func(c crypto.Client) (interface{}, error) {
				return c.Hash(ctx, &crypto.HashRequest{Data: []byte("data"), HashAlg: crypto.HashSHA512})
			},
			wantArgs: map[string]interface{}{"data": b64("data"), "algorithm": string(service.HashAlgSHA512)},
			reply:    &service.HashResponse{Algorithm: service.HashAlgSHA512, Hash: []byte("digest"), Timestamp: cryptoReplyTime},
			want:     &crypto.HashResponse{HashAlg: crypto.HashSHA512, Hash: []byte("digest")},
		},
	}
}

func cryptoReplyCaseFor(t *testing.T, method string) cryptoReplyCase {
	t.Helper()
	for _, tc := range cryptoReplyCases() {
		if tc.method == method {
			return tc
		}
	}
	t.Fatalf("no case for %s", method)
	return cryptoReplyCase{}
}

// cryptoReplyMap is the reply as the server's JSON object, for a test to edit.
func cryptoReplyMap(t *testing.T, reply interface{}) map[string]interface{} {
	t.Helper()
	var m map[string]interface{}
	if err := json.Unmarshal(mustMarshalJSON(reply), &m); err != nil {
		t.Fatalf("reply is not a JSON object: %v", err)
	}
	return m
}

// callCryptoReply runs the case's client call against a server that answers
// with reply.
func callCryptoReply(t *testing.T, tc cryptoReplyCase, reply interface{}) (interface{}, error) {
	t.Helper()
	tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: tc.tool, rawText: string(mustMarshalJSON(reply))})
	defer cleanup()
	return tc.call(crypto.NewClient(tr))
}

// assertCryptoReplyRefused checks for an Internal error that names field and
// comes from the transport, not from the client's type switch.
func assertCryptoReplyRefused(t *testing.T, resp interface{}, err error, field string) {
	t.Helper()
	if err == nil {
		t.Fatalf("got %+v and no error, want an error naming %s", resp, field)
	}
	if errors.Code(err) != errors.CodeInternal {
		t.Errorf("code = %v, want CodeInternal: %v", errors.Code(err), err)
	}
	if !strings.Contains(err.Error(), field) {
		t.Errorf("error %q does not name %s", err, field)
	}
	if strings.Contains(err.Error(), "invalid response type") {
		t.Errorf("the client refused the reply type: %v", err)
	}
}

func TestCryptoReply_VerbsReturnTypedResults(t *testing.T) {
	for _, tc := range cryptoReplyCases() {
		t.Run(tc.method, func(t *testing.T) {
			called := false
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tc.tool,
				assertArgs: func(t *testing.T, args map[string]interface{}) {
					called = true
					if !reflect.DeepEqual(args, tc.wantArgs) {
						t.Errorf("arguments = %v, want %v", args, tc.wantArgs)
					}
				},
				rawText: string(mustMarshalJSON(tc.reply)),
			})
			defer cleanup()

			got, err := tc.call(crypto.NewClient(tr))
			if !called {
				t.Errorf("tool %s was not called", tc.tool)
			}
			if err != nil {
				t.Fatalf("%s: %v", tc.method, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("result = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCryptoReply_VerifyNeedsBooleanValid(t *testing.T) {
	falseResults := map[string]interface{}{
		"Verify":     &crypto.VerifyResponse{Valid: false},
		"VerifyHMAC": &crypto.VerifyHMACResponse{Valid: false},
	}
	for method, wantFalse := range falseResults {
		tc := cryptoReplyCaseFor(t, method)
		t.Run(method+"/false", func(t *testing.T) {
			reply := cryptoReplyMap(t, tc.reply)
			reply["valid"] = false
			got, err := callCryptoReply(t, tc, reply)
			if err != nil {
				t.Fatalf("%s: %v", method, err)
			}
			if !reflect.DeepEqual(got, wantFalse) {
				t.Errorf("result = %+v, want %+v", got, wantFalse)
			}
		})
		t.Run(method+"/missing", func(t *testing.T) {
			reply := cryptoReplyMap(t, tc.reply)
			delete(reply, "valid")
			got, err := callCryptoReply(t, tc, reply)
			assertCryptoReplyRefused(t, got, err, "valid")
		})
		t.Run(method+"/null", func(t *testing.T) {
			reply := cryptoReplyMap(t, tc.reply)
			reply["valid"] = nil
			got, err := callCryptoReply(t, tc, reply)
			assertCryptoReplyRefused(t, got, err, "valid")
		})
		t.Run(method+"/string", func(t *testing.T) {
			reply := cryptoReplyMap(t, tc.reply)
			reply["valid"] = "yes-it-is"
			got, err := callCryptoReply(t, tc, reply)
			assertCryptoReplyRefused(t, got, err, "valid")
			if err != nil && strings.Contains(err.Error(), "yes-it-is") {
				t.Errorf("error carries the field's value: %v", err)
			}
		})
	}
}

func TestCryptoReply_DecryptPlaintextMayBeEmptyNotMissing(t *testing.T) {
	tc := cryptoReplyCaseFor(t, "Decrypt")
	for name, plaintext := range map[string]interface{}{"empty": "", "null": nil} {
		t.Run(name, func(t *testing.T) {
			reply := cryptoReplyMap(t, tc.reply)
			reply["plaintext"] = plaintext
			got, err := callCryptoReply(t, tc, reply)
			if err != nil {
				t.Fatalf("Decrypt: %v", err)
			}
			if resp := got.(*crypto.DecryptResponse); len(resp.Plaintext) != 0 {
				t.Errorf("plaintext has %d bytes, want 0", len(resp.Plaintext))
			}
		})
	}
	t.Run("missing", func(t *testing.T) {
		reply := cryptoReplyMap(t, tc.reply)
		delete(reply, "plaintext")
		got, err := callCryptoReply(t, tc, reply)
		assertCryptoReplyRefused(t, got, err, "plaintext")
	})
}

func TestCryptoReply_MissingOutputIsAnError(t *testing.T) {
	for method, field := range map[string]string{"Encrypt": "ciphertext", "Rewrap": "ciphertext", "Hash": "hash"} {
		tc := cryptoReplyCaseFor(t, method)
		t.Run(method+"/missing", func(t *testing.T) {
			reply := cryptoReplyMap(t, tc.reply)
			delete(reply, field)
			got, err := callCryptoReply(t, tc, reply)
			assertCryptoReplyRefused(t, got, err, field)
		})
		t.Run(method+"/empty", func(t *testing.T) {
			reply := cryptoReplyMap(t, tc.reply)
			reply[field] = ""
			got, err := callCryptoReply(t, tc, reply)
			assertCryptoReplyRefused(t, got, err, field)
		})
	}
}

func TestCryptoReply_BatchResultCountMustMatch(t *testing.T) {
	for _, method := range []string{"EncryptBatch", "DecryptBatch"} {
		tc := cryptoReplyCaseFor(t, method)
		results := cryptoReplyMap(t, tc.reply)["results"].([]interface{})
		for name, entries := range map[string][]interface{}{
			"one too few":  results[:1],
			"one too many": append(append([]interface{}{}, results...), results[0]),
			"none":         nil,
		} {
			t.Run(method+"/"+name, func(t *testing.T) {
				reply := cryptoReplyMap(t, tc.reply)
				reply["results"] = entries
				got, err := callCryptoReply(t, tc, reply)
				assertCryptoReplyRefused(t, got, err, "results")
			})
		}
	}
}

func TestCryptoReply_NonObjectReplyIsAnError(t *testing.T) {
	for _, tc := range cryptoReplyCases() {
		for _, text := range []string{"null", "not json", "[]"} {
			t.Run(tc.method+"/"+text, func(t *testing.T) {
				tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{wantTool: tc.tool, rawText: text})
				defer cleanup()
				got, err := tc.call(crypto.NewClient(tr))
				assertCryptoReplyRefused(t, got, err, "")
			})
		}
	}
}

func TestCryptoReply_KeyVersionAbove2To53IsExact(t *testing.T) {
	const version uint64 = 1<<53 + 1
	want := &service.EncryptResponse{
		KeyID: "k1", KeyVersion: version, Ciphertext: []byte("sealed"), Timestamp: cryptoReplyTime,
	}
	for _, svc := range []string{"quicbaas.Crypto", "Crypto"} {
		t.Run(svc, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: "quicbaas_crypto_encrypt", rawText: string(mustMarshalJSON(want)),
			})
			defer cleanup()
			// A struct value is served like a pointer to one.
			got, err := tr.Request(context.Background(), svc, "Encrypt",
				service.EncryptRequest{KeyID: "k1", Plaintext: []byte("plain")})
			if err != nil {
				t.Fatalf("Encrypt: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("reply = %T %+v, want %+v", got, got, want)
			}
		})
	}
}

func TestCryptoReply_ToolErrorIsReturned(t *testing.T) {
	for _, tc := range cryptoReplyCases() {
		t.Run(tc.method, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tc.tool, toolError: true, rawText: "key is disabled",
			})
			defer cleanup()
			got, err := tc.call(crypto.NewClient(tr))
			if err == nil {
				t.Fatalf("got %+v and no error", got)
			}
			if !strings.Contains(err.Error(), "key is disabled") {
				t.Errorf("error %q does not carry the tool's message", err)
			}
		})
	}
}

// TestCryptoReply_OtherRequestsKeepTheMap covers the requests outside the
// typed path: a map body, a nil body and a verb that is not in the table.
func TestCryptoReply_OtherRequestsKeepTheMap(t *testing.T) {
	cases := []struct {
		name, method, tool string
		body               interface{}
	}{
		{"map body", "Encrypt", "quicbaas_crypto_encrypt", map[string]interface{}{"key_id": "k1"}},
		{"nil body", "Encrypt", "quicbaas_crypto_encrypt", nil},
		{"nil pointer", "Encrypt", "quicbaas_crypto_encrypt", (*service.EncryptRequest)(nil)},
		{"Sign", "Sign", "quicbaas_crypto_sign", &service.SignRequest{KeyID: "k1", Message: []byte("msg")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr, cleanup := newFakeMCPServer(t, mcpToolExpectation{
				wantTool: tc.tool, result: map[string]interface{}{"key_version": 3},
			})
			defer cleanup()
			got, err := tr.Request(context.Background(), "quicbaas.Crypto", tc.method, tc.body)
			if err != nil {
				t.Fatalf("%s: %v", tc.method, err)
			}
			if want := map[string]interface{}{"key_version": float64(3)}; !reflect.DeepEqual(got, want) {
				t.Errorf("reply = %T %v, want %v", got, got, want)
			}
		})
	}
}
