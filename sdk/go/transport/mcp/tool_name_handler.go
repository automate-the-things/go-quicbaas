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

// tool_name_handler.go adapts the Crypto, ObjectTransfer and Secrets verbs
// whose MCP tool is registered under a name the generic derivation does not
// produce. Binary arguments travel as standard base64, and the results decode
// into the types the SDK clients type-assert on. The other Crypto and Secrets
// verbs keep the generic path.

package mcp

import (
	"encoding/base64"
	"encoding/hex"
	"reflect"

	kctypes "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	otclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objecttransfer"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// isMCPCryptoService reports whether the service name targets Crypto.
func isMCPCryptoService(service string) bool {
	return trimServiceName(service) == "Crypto"
}

// isMCPObjectTransferService reports whether the service name targets
// ObjectTransfer.
func isMCPObjectTransferService(service string) bool {
	return trimServiceName(service) == "ObjectTransfer"
}

// cryptoVerbs are the Crypto methods whose tool is named after the result,
// not the method. Keep in sync with pkg/api/mcp/tools_crypto.go.
var cryptoVerbs = map[string]toolVerb{
	"GenerateDataKey": {
		tool:   "quicbaas_crypto_datakey",
		args:   generateDataKeyArgs,
		check:  requireResultFields("plaintext", "ciphertext_blob"),
		decode: decodeCryptoResult[service.GenerateDataKeyResponse]("GenerateDataKey"),
	},
	"GenerateWrappedDataKey": {
		tool:   "quicbaas_crypto_datakey_wrapped",
		args:   generateWrappedDataKeyArgs,
		check:  requireResultFields("ciphertext_blob"),
		decode: decodeCryptoResult[service.GenerateWrappedDataKeyResponse]("GenerateWrappedDataKey"),
	},
	"GenerateHMAC": {
		tool:   "quicbaas_crypto_hmac",
		args:   generateHMACArgs,
		check:  requireResultFields("hmac"),
		decode: decodeCryptoResult[service.HMACResponse]("GenerateHMAC"),
	},
	"GenerateRandom": {
		tool:   "quicbaas_crypto_random",
		args:   generateRandomArgs,
		check:  requireResultFields("random_bytes"),
		decode: decodeCryptoResult[service.GenerateRandomResponse]("GenerateRandom"),
	},
}

// objectTransferVerbs are the ObjectTransfer methods served over MCP. Keep in
// sync with pkg/api/mcp/object_transfer_tools.go.
var objectTransferVerbs = map[string]toolVerb{
	"FetchObject": {
		tool:   "quicbaas_object_transfer_fetch",
		args:   fetchObjectArgs,
		check:  checkFetchObjectResult,
		decode: decodeFetchObject,
	},
}

// secretVersionsTool serves Secrets ListVersions. The verb is not a toolVerb:
// its arguments take the secrets path, which adds the named tenant.
const secretVersionsTool = "quicbaas_secrets_versions"

// decodeSecretVersions decodes the version list. The client response has no
// cursor, so a partial list is an error rather than a list that looks whole.
func decodeSecretVersions(result interface{}) (interface{}, error) {
	const op = "mcp.secrets.ListVersions"
	resp := &service.ListSecretVersionsResponse{}
	if err := decodeToolResult(op, result, resp); err != nil {
		return nil, err
	}
	if resp.HasMore {
		return nil, errors.NewInternal(op, "the secret has more versions than the tool returned")
	}
	for _, version := range resp.Versions {
		if version == nil {
			return nil, errors.NewInternal(op, "tool result has a null version")
		}
	}
	return resp, nil
}

// typedVerbRequest asserts the SDK request type of the verb op names.
func typedVerbRequest[T any](op string, req interface{}) (*T, error) {
	r, ok := req.(*T)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput(op, "invalid request type")
	}
	return r, nil
}

func generateDataKeyArgs(req interface{}) (map[string]interface{}, error) {
	const op = "mcp.crypto.GenerateDataKey"
	r, err := typedVerbRequest[service.GenerateDataKeyRequest](op, req)
	if err != nil {
		return nil, err
	}
	return dataKeyArgs(op, r.KeyID, r.KeyAttributes, r.Context)
}

func generateWrappedDataKeyArgs(req interface{}) (map[string]interface{}, error) {
	const op = "mcp.crypto.GenerateWrappedDataKey"
	r, err := typedVerbRequest[service.GenerateWrappedDataKeyRequest](op, req)
	if err != nil {
		return nil, err
	}
	return dataKeyArgs(op, r.KeyID, r.KeyAttributes, r.Context)
}

// dataKeyArgs builds the arguments both data key tools take. Without key
// attributes no algorithm is sent and the server applies its default.
func dataKeyArgs(op, keyID string, attrs *kctypes.KeyAttributes, aad []byte) (map[string]interface{}, error) {
	args := map[string]interface{}{"key_id": keyID}
	if attrs != nil {
		algorithm, err := dataKeyAlgorithm(op, attrs)
		if err != nil {
			return nil, err
		}
		args["algorithm"] = algorithm
	}
	if len(aad) > 0 {
		args["context"] = base64.StdEncoding.EncodeToString(aad)
	}
	return args, nil
}

// dataKeyAlgorithm returns the tool's name for the data key algorithm. The
// server silently issues an AES-256-GCM key for a name it does not know, so
// any other algorithm is refused here, as is any attribute the tool has no
// argument for.
func dataKeyAlgorithm(op string, attrs *kctypes.KeyAttributes) (string, error) {
	rest := *attrs
	rest.SymmetricAlgorithm = ""
	if !reflect.ValueOf(rest).IsZero() {
		return "", errors.NewInvalidInput(op,
			"the MCP data key tools carry only the symmetric algorithm of the key attributes")
	}
	switch attrs.SymmetricAlgorithm {
	case kctypes.SymmetricAES256GCM:
		return "AES-256-GCM", nil
	case kctypes.SymmetricAES192GCM:
		return "AES-192-GCM", nil
	case kctypes.SymmetricAES128GCM:
		return "AES-128-GCM", nil
	case kctypes.SymmetricChaCha20Poly1305:
		return "CHACHA20-POLY1305", nil
	case kctypes.SymmetricXChaCha20Poly1305:
		return "XCHACHA20-POLY1305", nil
	default:
		return "", errors.NewInvalidInput(op,
			"unsupported data key algorithm "+string(attrs.SymmetricAlgorithm))
	}
}

func generateHMACArgs(req interface{}) (map[string]interface{}, error) {
	r, err := typedVerbRequest[service.HMACRequest]("mcp.crypto.GenerateHMAC", req)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{
		"key_id":  r.KeyID,
		"message": base64.StdEncoding.EncodeToString(r.Message),
	}
	if r.HashAlgorithm != "" {
		args["hash_algorithm"] = string(r.HashAlgorithm)
	}
	return args, nil
}

func generateRandomArgs(req interface{}) (map[string]interface{}, error) {
	r, err := typedVerbRequest[service.GenerateRandomRequest]("mcp.crypto.GenerateRandom", req)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"num_bytes": r.NumBytes}, nil
}

// decodeCryptoResult decodes a tool result into the service response T, whose
// JSON tags are the tool's result fields.
func decodeCryptoResult[T any](method string) func(m map[string]interface{}) interface{} {
	return func(m map[string]interface{}) interface{} {
		resp := new(T)
		if err := decodeToolResult("mcp.crypto."+method, m, resp); err != nil {
			return err
		}
		return resp
	}
}

func fetchObjectArgs(req interface{}) (map[string]interface{}, error) {
	r, err := typedVerbRequest[otclient.FetchObjectRequest]("mcp.objecttransfer.FetchObject", req)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{
		"shard_id":   r.ShardID,
		"object_ref": r.ObjectRef,
	}
	if len(r.Checksum) > 0 {
		args["checksum"] = base64.StdEncoding.EncodeToString(r.Checksum)
	}
	if r.RequestID != "" {
		args["request_id"] = r.RequestID
	}
	return args, nil
}

// checkFetchObjectResult requires found, and for a found object the fields
// the server always sends with it. An empty object has empty data, so only
// the presence of a field is checked.
func checkFetchObjectResult(op string, m map[string]interface{}) error {
	found, ok := m["found"].(bool)
	if !ok {
		return errors.NewInternal(op, "tool result has no found")
	}
	if !found {
		return nil
	}
	for _, name := range []string{"data", "checksum"} {
		if _, ok := m[name].(string); !ok {
			return errors.NewInternal(op, "tool result has no "+name)
		}
	}
	if _, ok := m["size"].(float64); !ok {
		return errors.NewInternal(op, "tool result has no size")
	}
	if _, ok := m["compressed"].(bool); !ok {
		return errors.NewInternal(op, "tool result has no compressed")
	}
	return nil
}

// decodeFetchObject decodes the fetch result: data is base64, but the server
// sends the checksum in hexadecimal.
func decodeFetchObject(m map[string]interface{}) interface{} {
	const op = "mcp.objecttransfer.FetchObject"
	resp := &otclient.FetchObjectResponse{
		ObjectRef:    getResultString(m, "object_ref"),
		Found:        getResultBool(m, "found"),
		ErrorMessage: getResultString(m, "error_message"),
	}
	if !resp.Found {
		return resp
	}
	data, err := base64.StdEncoding.DecodeString(getResultString(m, "data"))
	if err != nil {
		return errors.Wrap(err, errors.CodeInternal, op, "failed to decode data")
	}
	checksum, err := hex.DecodeString(getResultString(m, "checksum"))
	if err != nil {
		return errors.Wrap(err, errors.CodeInternal, op, "failed to decode checksum")
	}
	resp.Data = data
	resp.Checksum = checksum
	resp.Size = getResultInt64(m, "size")
	resp.Compressed = getResultBool(m, "compressed")
	resp.CompressionAlgo = otclient.CompressionAlgo(getResultString(m, "compression_algo"))
	return resp
}
