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
	"reflect"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// cryptoReplyDecoder checks a Crypto tool's reply and decodes it into the
// pkg/service response the Crypto client accepts. args are the arguments the
// tool was called with.
type cryptoReplyDecoder func(op string, args, reply map[string]interface{}) (interface{}, error)

// cryptoReplyVerbs is the closed set of Crypto methods whose replies are
// typed. Every other method keeps the generic path.
var cryptoReplyVerbs = map[string]cryptoReplyDecoder{
	"Encrypt": func(op string, _, reply map[string]interface{}) (interface{}, error) {
		var resp service.EncryptResponse
		if err := decodeToolResult(op, reply, &resp); err != nil {
			return nil, err
		}
		if len(resp.Ciphertext) == 0 {
			return nil, newCryptoReplyFieldError(op, "ciphertext")
		}
		return &resp, nil
	},
	"Decrypt": func(op string, _, reply map[string]interface{}) (interface{}, error) {
		// An empty plaintext is valid, so only an absent key is refused.
		if _, ok := reply["plaintext"]; !ok {
			return nil, newCryptoReplyFieldError(op, "plaintext")
		}
		var resp service.DecryptResponse
		if err := decodeToolResult(op, reply, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	},
	"Verify": func(op string, _, reply map[string]interface{}) (interface{}, error) {
		if err := checkCryptoReplyValid(op, reply); err != nil {
			return nil, err
		}
		var resp service.VerifyResponse
		if err := decodeToolResult(op, reply, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	},
	"Rewrap": func(op string, _, reply map[string]interface{}) (interface{}, error) {
		var resp service.RewrapResponse
		if err := decodeToolResult(op, reply, &resp); err != nil {
			return nil, err
		}
		if len(resp.Ciphertext) == 0 {
			return nil, newCryptoReplyFieldError(op, "ciphertext")
		}
		return &resp, nil
	},
	"EncryptBatch": func(op string, args, reply map[string]interface{}) (interface{}, error) {
		var resp service.EncryptBatchResponse
		if err := decodeToolResult(op, reply, &resp); err != nil {
			return nil, err
		}
		if err := checkCryptoReplyResults(op, args, len(resp.Results)); err != nil {
			return nil, err
		}
		return &resp, nil
	},
	"DecryptBatch": func(op string, args, reply map[string]interface{}) (interface{}, error) {
		var resp service.DecryptBatchResponse
		if err := decodeToolResult(op, reply, &resp); err != nil {
			return nil, err
		}
		if err := checkCryptoReplyResults(op, args, len(resp.Results)); err != nil {
			return nil, err
		}
		return &resp, nil
	},
	"VerifyHMAC": func(op string, _, reply map[string]interface{}) (interface{}, error) {
		if err := checkCryptoReplyValid(op, reply); err != nil {
			return nil, err
		}
		var resp service.VerifyHMACResponse
		if err := decodeToolResult(op, reply, &resp); err != nil {
			return nil, err
		}
		return &resp, nil
	},
	"Hash": func(op string, _, reply map[string]interface{}) (interface{}, error) {
		var resp service.HashResponse
		if err := decodeToolResult(op, reply, &resp); err != nil {
			return nil, err
		}
		if len(resp.Hash) == 0 {
			return nil, newCryptoReplyFieldError(op, "hash")
		}
		return &resp, nil
	},
}

// isCryptoReplyService reports whether service is the Crypto service.
func isCryptoReplyService(service string) bool {
	return service == "quicbaas.Crypto" || service == "Crypto"
}

// isCryptoReplyRequest reports whether req is a struct or a non-nil pointer
// to one. A map or nil body keeps the generic path and its map reply.
func isCryptoReplyRequest(req interface{}) bool {
	v := reflect.ValueOf(req)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	return v.Kind() == reflect.Struct
}

// requestCryptoReply calls toolName and returns its typed reply. Numbers keep
// their exact tokens, so a key version above 2^53 is not rounded.
func (t *Transport) requestCryptoReply(ctx context.Context, method, toolName string, decode cryptoReplyDecoder, req interface{}) (interface{}, error) {
	op := "mcp.crypto." + method
	args := t.convertToArguments(req)
	result, err := t.callToolExact(ctx, toolName, args)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.NewInternal(op, "tool returned no result")
	}
	reply, err := asResultMap(result, op)
	if err != nil {
		return nil, err
	}
	return decode(op, args, reply)
}

// checkCryptoReplyValid requires a boolean valid field. The struct decode
// would read an absent one as false, a verdict the server never gave.
func checkCryptoReplyValid(op string, reply map[string]interface{}) error {
	if _, ok := reply["valid"].(bool); !ok {
		return errors.NewInternal(op, "tool result has no boolean valid")
	}
	return nil
}

// checkCryptoReplyResults requires one result for each item sent: the client
// pairs them by position.
func checkCryptoReplyResults(op string, args map[string]interface{}, results int) error {
	items, _ := args["items"].([]interface{})
	if results != len(items) {
		return errors.NewInternal(op, "tool result does not have one entry in results for each item")
	}
	return nil
}

func newCryptoReplyFieldError(op, field string) error {
	return errors.NewInternal(op, "tool result has no "+field)
}
