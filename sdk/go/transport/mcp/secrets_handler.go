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
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	secretsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// secretsToolVerb binds one Secrets client method to the tool that serves it.
type secretsToolVerb struct {
	tool  string
	serve func(c secretsToolCall, req interface{}) (interface{}, error)
}

// secretsToolVerbs are the Secrets methods whose requests are converted to the
// arguments the quicbaas_secrets_* tools read and whose replies are decoded
// into the types the client accepts. Any other method keeps the generic path.
var secretsToolVerbs = map[string]secretsToolVerb{
	"Store":  {"quicbaas_secrets_store", serveSecretsStore},
	"Ensure": {"quicbaas_secrets_ensure", serveSecretsEnsure},
	"Get":    {"quicbaas_secrets_get", serveSecretsGet},
	"List":   {"quicbaas_secrets_list", serveSecretsList},
	"Delete": {"quicbaas_secrets_delete", serveSecretsDelete},

	"Rotate":            {"quicbaas_secrets_rotate", serveSecretsRotate},
	"Rollback":          {"quicbaas_secrets_rollback", serveSecretsRollback},
	"UpdateStatus":      {"quicbaas_secrets_update_status", serveSecretsUpdateStatus},
	"SetRotationPolicy": {"quicbaas_secrets_set_rotation_policy", serveSecretsSetRotationPolicy},
	"GetRotationPolicy": {"quicbaas_secrets_get_rotation_policy", serveSecretsGetRotationPolicy},
}

// secretsToolCall is one Secrets request on its way to its tool.
type secretsToolCall struct {
	ctx  context.Context
	t    *Transport
	op   string
	tool string
}

// requestSecrets serves one method of secretsToolVerbs.
func (t *Transport) requestSecrets(ctx context.Context, method string, verb secretsToolVerb, req interface{}) (interface{}, error) {
	return verb.serve(secretsToolCall{ctx: ctx, t: t, op: "mcp.secrets." + method, tool: verb.tool}, req)
}

// send calls the tool with the caller's tenant added to args.
func (c secretsToolCall) send(args map[string]interface{}) (interface{}, error) {
	return c.t.callToolExact(c.ctx, c.tool, applyTenantFromContext(c.ctx, args))
}

// decode calls the tool, refuses a reply that lacks one of the required keys,
// and decodes the reply into out.
func (c secretsToolCall) decode(args map[string]interface{}, out interface{}, required ...string) error {
	result, err := c.send(args)
	if err != nil {
		return err
	}
	reply, err := asResultMap(result, c.op)
	if err != nil {
		return err
	}
	if err := requireResultFields(required...)(c.op, reply); err != nil {
		return err
	}
	return decodeToolResult(c.op, reply, out)
}

// missingField is the refusal of a request that has no usable field name.
func (c secretsToolCall) missingField(name string) error {
	return errors.NewInvalidInput(c.op, "invalid request type, expected struct with "+name+" field")
}

// isStructRequest reports whether req is a struct or a non-nil pointer to one.
func isStructRequest(req interface{}) bool {
	return structValue(req).IsValid()
}

// structValue returns the struct req is or points to, and the zero Value when
// it is neither.
func structValue(req interface{}) reflect.Value {
	v := reflect.ValueOf(req)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return reflect.Value{}
	}
	return v
}

// requestField returns the field of a request struct as a T. The client's Get,
// List, Delete and GetRotationPolicy requests are unexported types, so their
// fields are read by name.
func requestField[T string | int](req interface{}, name string) (T, bool) {
	var zero T
	v := structValue(req)
	if !v.IsValid() {
		return zero, false
	}
	f := v.FieldByName(name)
	if !f.IsValid() || f.Type() != reflect.TypeOf(zero) || !f.CanInterface() {
		return zero, false
	}
	value, ok := f.Interface().(T)
	return value, ok
}

// requestAs returns req, a T or a pointer to one, as a pointer.
func requestAs[T any](c secretsToolCall, req interface{}) (*T, error) {
	switch r := req.(type) {
	case *T:
		if r != nil {
			return r, nil
		}
	case T:
		return &r, nil
	}
	return nil, errors.NewInvalidInput(c.op, "invalid request type, expected "+reflect.TypeOf((*T)(nil)).String())
}

func serveSecretsStore(c secretsToolCall, req interface{}) (interface{}, error) {
	r, err := requestAs[secretsclient.StoreSecretRequest](c, req)
	if err != nil {
		return nil, err
	}
	payload, err := r.Payload()
	if err != nil {
		return nil, errors.Wrap(err, errors.CodeInvalidInput, c.op, "failed to encode secret data")
	}
	args := map[string]interface{}{
		"secret_id": r.Path,
		"name":      r.Path,
		"data":      base64.StdEncoding.EncodeToString(payload),
	}
	if len(r.Metadata) > 0 {
		args["metadata"] = r.Metadata
	}
	var resp service.StoreSecretResponse
	if err := c.decode(args, &resp, "secret_id", "version"); err != nil {
		return nil, err
	}
	return &secretsclient.StoreSecretResponse{Version: int(resp.Version)}, nil
}

func serveSecretsEnsure(c secretsToolCall, req interface{}) (interface{}, error) {
	r, err := requestAs[secretsclient.EnsureSecretRequest](c, req)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{}
	if r.Path != "" {
		args["path"] = r.Path
	}
	if r.Length != 0 {
		args["length"] = r.Length
	}
	if r.Encoding != "" {
		args["encoding"] = r.Encoding
	}
	if r.TenantID != "" {
		args["tenant_id"] = r.TenantID
	}
	var resp service.EnsureSecretResponse
	if err := c.decode(args, &resp, "secret_id", "data"); err != nil {
		return nil, err
	}
	return &secretsclient.EnsureSecretResponse{
		Path:      resp.SecretID,
		Data:      resp.Data,
		Generated: resp.Generated,
		Version:   int(resp.Version),
	}, nil
}

func serveSecretsGet(c secretsToolCall, req interface{}) (interface{}, error) {
	path, ok := requestField[string](req, "Path")
	if !ok {
		return nil, c.missingField("Path")
	}
	version, ok := requestField[int](req, "Version")
	if !ok {
		return nil, c.missingField("Version")
	}
	// The tool reads a negative version as absent and would answer with the
	// latest one.
	if version < 0 {
		return nil, errors.NewInvalidInput(c.op, "version must not be negative")
	}
	args := map[string]interface{}{"secret_id": path}
	if version != 0 {
		args["version"] = version
	}
	var resp service.GetSecretResponse
	if err := c.decode(args, &resp, "secret_id", "version"); err != nil {
		return nil, err
	}
	return &secretsclient.Secret{
		Path:      resp.SecretID,
		Data:      secretDataMap(resp.Data),
		Metadata:  resp.Metadata,
		Version:   int(resp.Version),
		CreatedAt: resp.CreatedAt,
	}, nil
}

// secretDataMap reads the stored bytes as a JSON object. Bytes that are not
// one are returned under the key "data", as the other transports do. The map
// is never nil; a secret with no bytes is an empty one.
func secretDataMap(data []byte) map[string]interface{} {
	if len(data) == 0 {
		return map[string]interface{}{}
	}
	var m map[string]interface{}
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return map[string]interface{}{"data": string(data)}
	}
	return m
}

// serveSecretsList reads every page of the list. It fails rather than return a
// short list as a whole one.
func serveSecretsList(c secretsToolCall, req interface{}) (interface{}, error) {
	prefix, ok := requestField[string](req, "Prefix")
	if !ok {
		return nil, c.missingField("Prefix")
	}
	paths := []string{}
	seen := map[string]bool{}
	for cursor := ""; ; {
		page, err := c.listPage(prefix, cursor)
		if err != nil {
			return nil, err
		}
		for _, secret := range page.Secrets {
			if secret == nil || secret.SecretID == "" {
				return nil, errors.NewInternal(c.op, "listed secret has no secret_id")
			}
			// A server may ignore the prefix filter.
			if strings.HasPrefix(secret.SecretID, prefix) {
				paths = append(paths, secret.SecretID)
			}
		}
		cursor = page.NextCursor
		if cursor == "" {
			if page.HasMore {
				return nil, errors.NewInternal(c.op, "tool result has more secrets but no next_cursor")
			}
			return &secretsclient.ListSecretsResponse{Paths: paths}, nil
		}
		if seen[cursor] {
			return nil, errors.NewInternal(c.op, "tool result repeats a next_cursor")
		}
		seen[cursor] = true
		if err := c.ctx.Err(); err != nil {
			return nil, c.t.convertHTTPError(err, c.op)
		}
	}
}

// listPage reads the page of the list that starts at cursor.
func (c secretsToolCall) listPage(prefix, cursor string) (*service.ListSecretsResponse, error) {
	args := map[string]interface{}{}
	if prefix != "" {
		args["filter"] = map[string]interface{}{"prefix": prefix}
	}
	if cursor != "" {
		args["cursor"] = cursor
	}
	result, err := c.send(args)
	if err != nil {
		return nil, err
	}
	reply, err := asResultMap(result, c.op)
	if err != nil {
		return nil, err
	}
	// A null list is an empty one; only a reply without the key is refused.
	if _, ok := reply["secrets"]; !ok {
		return nil, errors.NewInternal(c.op, "tool result has no secrets")
	}
	var page service.ListSecretsResponse
	if err := decodeToolResult(c.op, reply, &page); err != nil {
		return nil, err
	}
	return &page, nil
}

func serveSecretsDelete(c secretsToolCall, req interface{}) (interface{}, error) {
	path, ok := requestField[string](req, "Path")
	if !ok {
		return nil, c.missingField("Path")
	}
	if _, err := c.send(map[string]interface{}{"secret_id": path}); err != nil {
		return nil, err
	}
	return nil, nil
}

func serveSecretsRotate(c secretsToolCall, req interface{}) (interface{}, error) {
	r, err := requestAs[secretsclient.RotateSecretRequest](c, req)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{
		"secret_id": r.SecretID,
		"new_data":  base64.StdEncoding.EncodeToString(r.NewData),
	}
	if len(r.Metadata) > 0 {
		args["metadata"] = r.Metadata
	}
	var resp service.RotateSecretResponse
	if err := c.decode(args, &resp, "secret_id", "new_version"); err != nil {
		return nil, err
	}
	return &resp, nil
}

func serveSecretsRollback(c secretsToolCall, req interface{}) (interface{}, error) {
	r, err := requestAs[secretsclient.RollbackSecretRequest](c, req)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{"secret_id": r.SecretID, "target_version": r.TargetVersion}
	var resp service.RollbackSecretResponse
	if err := c.decode(args, &resp, "secret_id", "new_version"); err != nil {
		return nil, err
	}
	return &resp, nil
}

func serveSecretsUpdateStatus(c secretsToolCall, req interface{}) (interface{}, error) {
	r, err := requestAs[secretsclient.UpdateSecretStatusRequest](c, req)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{"secret_id": r.SecretID, "status": string(r.Status)}
	var resp service.UpdateSecretStatusResponse
	if err := c.decode(args, &resp, "secret_id"); err != nil {
		return nil, err
	}
	return &resp, nil
}

func serveSecretsSetRotationPolicy(c secretsToolCall, req interface{}) (interface{}, error) {
	r, err := requestAs[secretsclient.SetRotationPolicyRequest](c, req)
	if err != nil {
		return nil, err
	}
	if r.Policy == nil {
		return nil, errors.NewInvalidInput(c.op, "policy is required")
	}
	// The tool has no argument for it: the service schedules the next rotation.
	if !r.Policy.NextRotation.IsZero() {
		return nil, errors.NewInvalidInput(c.op, "NextRotation cannot be set over MCP; the service schedules it")
	}
	policy := map[string]interface{}{
		"enabled":         r.Policy.Enabled,
		"interval":        r.Policy.Interval.String(),
		"retain_versions": r.Policy.RetainVersions,
	}
	if r.Policy.RotationLambda != "" {
		policy["rotation_lambda"] = r.Policy.RotationLambda
	}
	var resp service.SetRotationPolicyResponse
	if err := c.decode(map[string]interface{}{"secret_id": r.SecretID, "policy": policy}, &resp, "secret_id"); err != nil {
		return nil, err
	}
	return nil, nil
}

func serveSecretsGetRotationPolicy(c secretsToolCall, req interface{}) (interface{}, error) {
	id, ok := requestField[string](req, "SecretID")
	if !ok {
		return nil, c.missingField("SecretID")
	}
	var resp service.GetRotationPolicyResponse
	if err := c.decode(map[string]interface{}{"secret_id": id}, &resp, "secret_id"); err != nil {
		return nil, err
	}
	return &resp, nil
}
