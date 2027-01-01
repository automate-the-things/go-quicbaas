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

// kms_handler.go provides typed REST routing for the quicbaas.KMS service.
//
// The generic REST dispatch path maps KMS methods to endpoint templates that
// still contain literal "{name}" placeholders (e.g. /api/v1/kms/keys/{name})
// and returns an opaque map[string]interface{} that the SDK KMS client cannot
// type-assert. This handler substitutes the concrete path parameters from the
// strongly-typed SDK request, marshals the correct wire request body, decodes
// the server's REST response wire types, and converts them into the
// service.*Response types the SDK KMS client expects.
//
// Every KMS verb the SDK client exposes has a typed route here; methods
// missing from the switch fall through to the generic dispatch path.

package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	kmsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/kms"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
)

// kmsServicePrefix is the gRPC-style service identifier the SDK uses to route
// KMS requests to this handler.
const kmsServicePrefix = "quicbaas.KMS"

// isKMSService reports whether the supplied service name resolves to the KMS
// service.
func isKMSService(service string) bool {
	return trimRESTServicePrefix(service) == "KMS"
}

// kmsRESTHandler delegates KMS service calls to the quicbaasd REST endpoints
// with proper path-parameter substitution and typed response conversion.
type kmsRESTHandler struct {
	transport *Transport
}

// newKMSRESTHandler constructs a handler bound to t.
func newKMSRESTHandler(t *Transport) *kmsRESTHandler {
	return &kmsRESTHandler{transport: t}
}

// handleRequest dispatches the KMS service method to the matching REST
// endpoint. Methods without a server route fall through to the default request
// path which returns the raw interface{} body.
func (h *kmsRESTHandler) handleRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	switch method {
	case "GenerateKey":
		return h.handleGenerateKey(ctx, req)
	case "ImportKey":
		return h.handleImportKey(ctx, req)
	case "GetKey":
		return h.handleGetKey(ctx, req)
	case "ListKeys":
		return h.handleListKeys(ctx, req)
	case "RotateKey":
		return h.handleRotateKey(ctx, req)
	case "DeleteKey":
		return h.handleDeleteKey(ctx, req)
	case "ExportKey":
		return h.handleExportKey(ctx, req)
	case "UnwrapKey":
		return h.handleUnwrapKey(ctx, req)
	case "UpdateKeyStatus":
		return h.handleUpdateKeyStatus(ctx, req)
	case "ListKeyVersions":
		return h.handleListKeyVersions(ctx, req)
	case "SetKeyPolicy":
		return h.handleSetKeyPolicy(ctx, req)
	case "GetKeyPolicy":
		return h.handleGetKeyPolicy(ctx, req)
	case "RevokeKey":
		return h.handleRevokeKey(ctx, req)
	case "GetPublicKey":
		return h.handleGetPublicKey(ctx, req)
	case "GetKeyMetadata":
		return h.handleGetKeyMetadata(ctx, req)
	case "UpdateKeyMetadata":
		return h.handleUpdateKeyMetadata(ctx, req)
	case "GetSupportedAlgorithms":
		return h.handleGetSupportedAlgorithms(ctx, req)
	case "SetKeyRotationPolicy":
		return h.handleSetKeyRotationPolicy(ctx, req)
	case "GetKeyRotationPolicy":
		return h.handleGetKeyRotationPolicy(ctx, req)
	case "DeleteKeyRotationPolicy":
		return h.handleDeleteKeyRotationPolicy(ctx, req)
	case "BackendStatus":
		return h.handleBackendStatus(ctx, req)
	case "SetKeySafety":
		return h.handleSetKeySafety(ctx, req)
	case "ClearKeySafety":
		return h.handleClearKeySafety(ctx, req)
	case "Encrypt":
		return h.handleEncrypt(ctx, req)
	case "Decrypt":
		return h.handleDecrypt(ctx, req)
	default:
		return h.transport.requestWithRetry(ctx, kmsServicePrefix, method, req)
	}
}

// =============================================================================
// REST wire types (mirror pkg/api/rest server response shapes)
// =============================================================================

type kmsKeyHandleWire struct {
	KeyID     string `json:"key_id"`
	Version   int    `json:"version"`
	Algorithm string `json:"algorithm"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"created_at"`
}

type kmsKeyMetadataWire struct {
	KeyID              string            `json:"key_id"`
	Name               string            `json:"name,omitempty"`
	Description        string            `json:"description,omitempty"`
	Algorithm          string            `json:"algorithm"`
	Status             string            `json:"status"`
	Usage              []string          `json:"usage,omitempty"`
	Version            int               `json:"version"`
	Exportable         bool              `json:"exportable"`
	DeletionProtection bool              `json:"deletion_protection"`
	CreatedAt          int64             `json:"created_at"`
	UpdatedAt          int64             `json:"updated_at"`
	LastUsedAt         int64             `json:"last_used_at,omitempty"`
	Tags               map[string]string `json:"tags,omitempty"`
	Owner              string            `json:"owner,omitempty"`
}

type kmsGenerateKeyWire struct {
	Key       *kmsKeyHandleWire   `json:"key"`
	Metadata  *kmsKeyMetadataWire `json:"metadata,omitempty"`
	Timestamp int64               `json:"timestamp"`
}

type kmsListKeysWire struct {
	Keys       []*kmsKeyHandleWire `json:"keys"`
	NextCursor string              `json:"next_cursor,omitempty"`
	HasMore    bool                `json:"has_more"`
	TotalCount int                 `json:"total_count"`
	Timestamp  int64               `json:"timestamp"`
}

type kmsRotateKeyWire struct {
	KeyID      string `json:"key_id"`
	OldVersion int    `json:"old_version"`
	NewVersion int    `json:"new_version"`
	Timestamp  int64  `json:"timestamp"`
}

type kmsDeleteKeyWire struct {
	KeyID        string `json:"key_id"`
	Status       string `json:"status"`
	DeletionDate int64  `json:"deletion_date,omitempty"`
	Timestamp    int64  `json:"timestamp"`
}

type kmsKeyVersionWire struct {
	Version   int    `json:"version"`
	Status    string `json:"status"`
	Algorithm string `json:"algorithm"`
	CreatedAt int64  `json:"created_at"`
}

type kmsListKeyVersionsWire struct {
	KeyID      string               `json:"key_id"`
	Versions   []*kmsKeyVersionWire `json:"versions"`
	NextCursor string               `json:"next_cursor,omitempty"`
	HasMore    bool                 `json:"has_more"`
	Timestamp  int64                `json:"timestamp"`
}

type kmsUpdateKeyStatusWire struct {
	KeyID     string `json:"key_id"`
	Status    string `json:"status"`
	Timestamp int64  `json:"timestamp"`
}

type kmsExportKeyWire struct {
	KeyID             string `json:"key_id"`
	Version           uint64 `json:"version,omitempty"`
	WrappedKey        []byte `json:"wrapped_key"`
	WrappingKeyID     string `json:"wrapping_key_id"`
	WrappingAlgorithm string `json:"wrapping_algorithm"`
	Format            string `json:"format"`
	Timestamp         int64  `json:"timestamp"`
}

type kmsUnwrapKeyWire struct {
	KeyID     string            `json:"key_id"`
	Version   uint64            `json:"version"`
	Algorithm string            `json:"algorithm"`
	Status    string            `json:"status"`
	Key       *kmsKeyHandleWire `json:"key,omitempty"`
	Timestamp int64             `json:"timestamp"`
}

// kmsKeyPolicyWire is the REST policy shape. The principal lists, expiry and
// usage limit are pointers or raw values so the decoder can tell a field the
// server omitted from one it sent as [] or null.
type kmsKeyPolicyWire struct {
	KeyID             string          `json:"key_id"`
	Version           uint64          `json:"version"`
	AllowedOperations []string        `json:"allowed_operations"`
	AllowedPrincipals *[]string       `json:"allowed_principals"`
	DeniedPrincipals  *[]string       `json:"denied_principals"`
	ExpiresAt         json.RawMessage `json:"expires_at"`
	RotationRequired  bool            `json:"rotation_required"`
	MaxUsageCount     json.RawMessage `json:"max_usage_count"`
	RequireMFA        bool            `json:"require_mfa"`
	UpdatedAt         int64           `json:"updated_at"`
}

type kmsSetKeyPolicyWire struct {
	KeyID         string `json:"key_id"`
	PolicyVersion uint64 `json:"policy_version"`
	Timestamp     int64  `json:"timestamp"`
}

type kmsGetKeyPolicyWire struct {
	Policy    *kmsKeyPolicyWire `json:"policy"`
	Timestamp int64             `json:"timestamp"`
}

type kmsBackendStatusWire struct {
	BackendType  string          `json:"backend_type"`
	Status       string          `json:"status"`
	Capabilities map[string]bool `json:"capabilities"`
	Timestamp    int64           `json:"timestamp"`
}

type kmsRevokeKeyWire struct {
	KeyID     string `json:"key_id"`
	Status    string `json:"status"`
	Timestamp int64  `json:"timestamp"`
}

type kmsKeyMetadataEnvelopeWire struct {
	Metadata  *kmsKeyMetadataWire `json:"metadata"`
	Timestamp int64               `json:"timestamp"`
}

type kmsGetPublicKeyWire struct {
	KeyID     string `json:"key_id"`
	PublicKey []byte `json:"public_key"`
	Algorithm string `json:"algorithm"`
	Version   uint64 `json:"version"`
	Timestamp int64  `json:"timestamp"`
}

type kmsSupportedAlgorithmsWire struct {
	Algorithms []string `json:"algorithms"`
	Timestamp  int64    `json:"timestamp"`
}

type kmsRotationPolicyWire struct {
	Enabled          bool  `json:"enabled"`
	IntervalSeconds  int64 `json:"interval_seconds"`
	NextRotationUnix int64 `json:"next_rotation_unix,omitempty"`
	RetainVersions   int   `json:"retain_versions,omitempty"`
	AutoRotate       bool  `json:"auto_rotate"`
}

type kmsSetKeyRotationPolicyWire struct {
	KeyID     string                 `json:"key_id"`
	Policy    *kmsRotationPolicyWire `json:"policy"`
	Timestamp int64                  `json:"timestamp"`
}

type kmsGetKeyRotationPolicyWire struct {
	KeyID     string                 `json:"key_id"`
	Policy    *kmsRotationPolicyWire `json:"policy,omitempty"`
	Timestamp int64                  `json:"timestamp"`
}

type kmsDeleteKeyRotationPolicyWire struct {
	KeyID     string `json:"key_id"`
	Timestamp int64  `json:"timestamp"`
}

// =============================================================================
// REST wire request types
// =============================================================================

type kmsKeyAttributesRequest struct {
	Algorithm          string   `json:"algorithm"`
	KeyUsage           []string `json:"key_usage"`
	Exportable         bool     `json:"exportable,omitempty"`
	DeletionProtection bool     `json:"deletion_protection,omitempty"`
}

type kmsGenerateKeyRequest struct {
	Name          string                   `json:"name,omitempty"`
	Description   string                   `json:"description,omitempty"`
	KeyAttributes *kmsKeyAttributesRequest `json:"key_attributes"`
	Tags          map[string]string        `json:"tags,omitempty"`
	Owner         string                   `json:"owner,omitempty"`
}

type kmsImportKeyRequest struct {
	KeyMaterial   []byte                   `json:"key_material"`
	WrappingKeyID string                   `json:"wrapping_key_id,omitempty"`
	KeyAttributes *kmsKeyAttributesRequest `json:"key_attributes,omitempty"`
	Name          string                   `json:"name,omitempty"`
	Description   string                   `json:"description,omitempty"`
	Tags          map[string]string        `json:"tags,omitempty"`
}

type kmsUpdateKeyStatusRequest struct {
	Status string `json:"status"`
}

type kmsRevokeKeyRequest struct {
	Reason string `json:"reason,omitempty"`
}

type kmsUpdateKeyMetadataRequest struct {
	Name        *string           `json:"name,omitempty"`
	Description *string           `json:"description,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	RemoveTags  []string          `json:"remove_tags,omitempty"`
}

type kmsSetRotationPolicyRequest struct {
	Enabled         bool  `json:"enabled"`
	IntervalSeconds int64 `json:"interval_seconds"`
	RetainVersions  int   `json:"retain_versions,omitempty"`
	AutoRotate      bool  `json:"auto_rotate"`
}

// =============================================================================
// Handlers
// =============================================================================

func (h *kmsRESTHandler) handleGenerateKey(ctx context.Context, req interface{}) (interface{}, error) {
	if r, ok := req.(*service.GenerateKeyRequest); ok && r != nil {
		body := &kmsGenerateKeyRequest{
			Name:        r.Name,
			Description: r.Description,
			KeyAttributes: &kmsKeyAttributesRequest{
				Algorithm:          string(service.KeyAlgorithmFromAttributes(r.KeyAttributes)),
				KeyUsage:           kmsServiceUsagesToStrings(r.Usage),
				Exportable:         r.Exportable || (r.KeyAttributes != nil && r.KeyAttributes.Exportable),
				DeletionProtection: r.DeletionProtection,
			},
			Tags:  r.Tags,
			Owner: r.Owner,
		}
		return h.postGenerateKey(ctx, body)
	}
	r, ok := req.(*kmsclient.GenerateKeyRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("rest.kms.GenerateKey", "request is required")
	}
	body := &kmsGenerateKeyRequest{
		Name:        r.Name,
		Description: r.Description,
		KeyAttributes: &kmsKeyAttributesRequest{
			Algorithm:          r.Algorithm.String(),
			KeyUsage:           kmsUsagesToStrings(r.Usage),
			Exportable:         r.Exportable,
			DeletionProtection: r.DeletionProtection,
		},
		Tags:  r.Tags,
		Owner: r.Owner,
	}
	return h.postGenerateKey(ctx, body)
}

// postGenerateKey sends a GenerateKey body to the REST server and maps the
// reply to the service response.
func (h *kmsRESTHandler) postGenerateKey(ctx context.Context, body *kmsGenerateKeyRequest) (*service.GenerateKeyResponse, error) {
	var wire kmsGenerateKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, "/api/v1/kms/keys", body, &wire); err != nil {
		return nil, err
	}
	return kmsWireToGenerateKeyResponse(&wire), nil
}

func (h *kmsRESTHandler) handleImportKey(ctx context.Context, req interface{}) (interface{}, error) {
	if r, ok := req.(*service.ImportKeyRequest); ok && r != nil {
		body := &kmsImportKeyRequest{
			KeyMaterial:   r.KeyMaterial,
			WrappingKeyID: r.WrappingKeyID,
			Name:          r.Name,
			Description:   r.Description,
			Tags:          r.Tags,
			KeyAttributes: &kmsKeyAttributesRequest{
				Algorithm:          string(service.KeyAlgorithmFromAttributes(r.KeyAttributes)),
				KeyUsage:           kmsServiceUsagesToStrings(r.Usage),
				Exportable:         r.KeyAttributes != nil && r.KeyAttributes.Exportable,
				DeletionProtection: r.DeletionProtection,
			},
		}
		return h.postImportKey(ctx, body)
	}
	r, ok := req.(*kmsclient.ImportKeyRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("rest.kms.ImportKey", "request is required")
	}
	body := &kmsImportKeyRequest{
		KeyMaterial:   r.KeyMaterial,
		WrappingKeyID: r.WrappingKeyID,
		Name:          r.Name,
		Description:   r.Description,
		Tags:          r.Tags,
		KeyAttributes: &kmsKeyAttributesRequest{
			Algorithm:  r.Algorithm.String(),
			KeyUsage:   kmsUsagesToStrings(r.Usage),
			Exportable: r.Exportable,
		},
	}
	return h.postImportKey(ctx, body)
}

// postImportKey sends an ImportKey body to the REST server and maps the reply
// to the service response.
func (h *kmsRESTHandler) postImportKey(ctx context.Context, body *kmsImportKeyRequest) (*service.ImportKeyResponse, error) {
	var wire kmsGenerateKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, "/api/v1/kms/keys/import", body, &wire); err != nil {
		return nil, err
	}
	resp := kmsWireToGenerateKeyResponse(&wire)
	return &service.ImportKeyResponse{
		Key:       resp.Key,
		Metadata:  resp.Metadata,
		Timestamp: resp.Timestamp,
	}, nil
}

func (h *kmsRESTHandler) handleGetKey(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.GetKey")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID)
	var wire kmsGenerateKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.GetKeyResponse{
		Key:       kmsWireToKeyHandle(wire.Key),
		Metadata:  kmsWireToKeyMetadata(wire.Metadata),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// kmsListKeysMaxLimit is the largest page the server's key listing serves; it
// ignores a larger limit and answers its default page instead.
const kmsListKeysMaxLimit = 1000

// handleListKeys lists one page of keys through GET /api/v1/kms/keys. Only the
// request fields that are set are sent, so the server applies its defaults.
func (h *kmsRESTHandler) handleListKeys(ctx context.Context, req interface{}) (interface{}, error) {
	endpoint := "/api/v1/kms/keys"
	if r, ok := req.(*service.ListKeysRequest); ok && r != nil {
		q := url.Values{}
		if r.Limit > 0 {
			q.Set("limit", strconv.Itoa(min(r.Limit, kmsListKeysMaxLimit)))
		}
		if r.Cursor != "" {
			q.Set("cursor", r.Cursor)
		}
		if prefix := r.Filter["prefix"]; prefix != "" {
			q.Set("prefix", prefix)
		}
		if len(q) > 0 {
			endpoint += "?" + q.Encode()
		}
	}
	var wire kmsListKeysWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	out := &service.ListKeysResponse{
		Keys:       make([]*service.KeyHandle, 0, len(wire.Keys)),
		NextCursor: wire.NextCursor,
		HasMore:    wire.HasMore,
		TotalCount: wire.TotalCount,
		Timestamp:  time.Unix(wire.Timestamp, 0).UTC(),
	}
	for _, k := range wire.Keys {
		out.Keys = append(out.Keys, kmsWireToKeyHandle(k))
	}
	return out, nil
}

func (h *kmsRESTHandler) handleRotateKey(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.RotateKey")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/rotate"
	var wire kmsRotateKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.RotateKeyResponse{
		KeyID:      wire.KeyID,
		OldVersion: uint64(wire.OldVersion),
		NewVersion: uint64(wire.NewVersion),
		Timestamp:  time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleDeleteKey(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.DeleteKey")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID)
	var wire kmsDeleteKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodDelete, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.DeleteKeyResponse{
		KeyID:        wire.KeyID,
		Status:       service.KeyStatus(wire.Status),
		DeletionDate: time.Unix(wire.DeletionDate, 0).UTC(),
		Timestamp:    time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleExportKey(ctx context.Context, req interface{}) (interface{}, error) {
	if r, ok := req.(*service.ExportKeyRequest); ok && r != nil {
		if r.KeyID == "" {
			return nil, errors.NewInvalidInput("rest.kms.ExportKey", "key ID is required")
		}
		return h.postExportKey(ctx, r)
	}
	r, ok := req.(*kmsclient.ExportKeyRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("rest.kms.ExportKey", "request is required")
	}
	if r.KeyID == "" {
		return nil, errors.NewInvalidInput("rest.kms.ExportKey", "key ID is required")
	}
	body := &service.ExportKeyRequest{
		KeyID:             r.KeyID,
		WrappingKeyID:     r.WrappingKeyID,
		WrappingAlgorithm: kmsWrappingAlgToString(r.WrappingAlgorithm),
		Format:            r.Format.String(),
		Version:           uint64(r.Version),
	}
	return h.postExportKey(ctx, body)
}

// postExportKey sends an ExportKey body to the REST server and maps the reply
// to the service response.
func (h *kmsRESTHandler) postExportKey(ctx context.Context, body *service.ExportKeyRequest) (*service.ExportKeyResponse, error) {
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(body.KeyID) + "/export"
	var wire kmsExportKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, endpoint, body, &wire); err != nil {
		return nil, err
	}
	return &service.ExportKeyResponse{
		KeyID:             wire.KeyID,
		Version:           wire.Version,
		WrappedKey:        wire.WrappedKey,
		WrappingKeyID:     wire.WrappingKeyID,
		WrappingAlgorithm: wire.WrappingAlgorithm,
		Format:            wire.Format,
		Timestamp:         time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleUnwrapKey(ctx context.Context, req interface{}) (interface{}, error) {
	if r, ok := req.(*service.UnwrapKeyRequest); ok && r != nil {
		if len(r.WrappedKey) == 0 {
			return nil, errors.NewInvalidInput("rest.kms.UnwrapKey", "wrapped material is required")
		}
		return h.postUnwrapKey(ctx, r)
	}
	r, ok := req.(*kmsclient.UnwrapKeyRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("rest.kms.UnwrapKey", "request is required")
	}
	if len(r.WrappedMaterial) == 0 {
		return nil, errors.NewInvalidInput("rest.kms.UnwrapKey", "wrapped material is required")
	}
	body := &service.UnwrapKeyRequest{
		KeyID:             r.KeyID,
		WrappedKey:        r.WrappedMaterial,
		WrappingKeyID:     r.WrappingKeyID,
		WrappingAlgorithm: kmsWrappingAlgToString(r.WrappingAlgorithm),
		Algorithm:         r.Algorithm.String(),
		SourceKeyID:       r.SourceKeyID,
		SourceVersion:     uint64(r.SourceVersion),
		Name:              r.Name,
	}
	if r.Exportable {
		body.KeyAttributes = &xkmssdk.KeyAttributes{Exportable: true}
	}
	return h.postUnwrapKey(ctx, body)
}

// postUnwrapKey sends an UnwrapKey body to the REST server and maps the reply
// to the service response.
func (h *kmsRESTHandler) postUnwrapKey(ctx context.Context, body *service.UnwrapKeyRequest) (*service.UnwrapKeyResponse, error) {
	var wire kmsUnwrapKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, "/api/v1/kms/keys/unwrap", body, &wire); err != nil {
		return nil, err
	}
	return &service.UnwrapKeyResponse{
		KeyID:     wire.KeyID,
		Version:   wire.Version,
		Algorithm: service.KeyAlgorithm(wire.Algorithm),
		Status:    service.KeyStatus(wire.Status),
		Key:       kmsWireToKeyHandle(wire.Key),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleUpdateKeyStatus(ctx context.Context, req interface{}) (interface{}, error) {
	if r, ok := req.(*service.UpdateKeyStatusRequest); ok && r != nil {
		if r.KeyID == "" {
			return nil, errors.NewInvalidInput("rest.kms.UpdateKeyStatus", "key ID is required")
		}
		return h.putKeyStatus(ctx, r.KeyID, string(r.Status))
	}
	r, ok := req.(*kmsclient.UpdateKeyStatusRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("rest.kms.UpdateKeyStatus", "request is required")
	}
	if r.KeyID == "" {
		return nil, errors.NewInvalidInput("rest.kms.UpdateKeyStatus", "key ID is required")
	}
	return h.putKeyStatus(ctx, r.KeyID, kmsStatusToString(r.Status))
}

// putKeyStatus sends a status change for keyID to the REST server and maps
// the reply to the service response.
func (h *kmsRESTHandler) putKeyStatus(ctx context.Context, keyID, status string) (*service.UpdateKeyStatusResponse, error) {
	body := &kmsUpdateKeyStatusRequest{Status: status}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/status"
	var wire kmsUpdateKeyStatusWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPut, endpoint, body, &wire); err != nil {
		return nil, err
	}
	return &service.UpdateKeyStatusResponse{
		KeyID:     wire.KeyID,
		NewStatus: service.KeyStatus(wire.Status),
		Status:    service.KeyStatus(wire.Status),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleListKeyVersions(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.ListKeyVersions")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/versions"
	var wire kmsListKeyVersionsWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	out := &service.ListKeyVersionsResponse{
		KeyID:      wire.KeyID,
		Versions:   make([]*service.KeyVersionInfo, 0, len(wire.Versions)),
		NextCursor: wire.NextCursor,
		HasMore:    wire.HasMore,
		Timestamp:  time.Unix(wire.Timestamp, 0).UTC(),
	}
	for _, v := range wire.Versions {
		out.Versions = append(out.Versions, &service.KeyVersionInfo{
			Version:   uint64(v.Version),
			Status:    service.KeyStatus(v.Status),
			Algorithm: service.KeyAlgorithm(v.Algorithm),
			CreatedAt: time.Unix(v.CreatedAt, 0).UTC(),
		})
	}
	return out, nil
}

func (h *kmsRESTHandler) handleSetKeyPolicy(ctx context.Context, req interface{}) (interface{}, error) {
	var body *service.SetKeyPolicyRequest
	switch r := req.(type) {
	case *service.SetKeyPolicyRequest:
		// The service request is already the wire body.
		if r == nil {
			return nil, errors.NewInvalidInput("rest.kms.SetKeyPolicy", "request is required")
		}
		if r.KeyID == "" {
			return nil, errors.NewInvalidInput("rest.kms.SetKeyPolicy", "key ID is required")
		}
		if r.Policy == nil {
			return nil, errors.NewInvalidInput("rest.kms.SetKeyPolicy", "policy is required")
		}
		body = r
	case *kmsclient.SetKeyPolicyRequest:
		if r == nil {
			return nil, errors.NewInvalidInput("rest.kms.SetKeyPolicy", "request is required")
		}
		if r.KeyID == "" {
			return nil, errors.NewInvalidInput("rest.kms.SetKeyPolicy", "key ID is required")
		}
		if r.Policy == nil {
			return nil, errors.NewInvalidInput("rest.kms.SetKeyPolicy", "policy is required")
		}
		policy, err := kmsSDKPolicyToService(r.KeyID, r.Policy)
		if err != nil {
			return nil, err
		}
		body = &service.SetKeyPolicyRequest{
			KeyID:  r.KeyID,
			Policy: policy,
		}
	default:
		return nil, errors.NewInvalidInput("rest.kms.SetKeyPolicy", "request is required")
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(body.KeyID) + "/policy"
	var wire kmsSetKeyPolicyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPut, endpoint, body, &wire); err != nil {
		return nil, err
	}
	return &service.SetKeyPolicyResponse{
		KeyID:         wire.KeyID,
		PolicyVersion: wire.PolicyVersion,
		Timestamp:     time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleGetKeyPolicy(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.GetKeyPolicy")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/policy"
	var wire kmsGetKeyPolicyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	policy, err := kmsWireToPolicy(wire.Policy)
	if err != nil {
		return nil, err
	}
	return &service.GetKeyPolicyResponse{
		Policy:    policy,
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleRevokeKey(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.RevokeKey")
	if err != nil {
		return nil, err
	}
	// Reason is optional on the SDK wire request; absent field maps to "".
	reason, _ := extractStringField(req, "Reason")
	body := &kmsRevokeKeyRequest{Reason: reason}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/revoke"
	var wire kmsRevokeKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, endpoint, body, &wire); err != nil {
		return nil, err
	}
	return &service.RevokeKeyResponse{
		KeyID:     wire.KeyID,
		Status:    service.KeyStatus(wire.Status),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleGetPublicKey(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.GetPublicKey")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/public"
	if version, ok := extractIntField(req, "Version"); ok && version > 0 {
		endpoint += "?version=" + strconv.FormatInt(version, 10)
	}
	var wire kmsGetPublicKeyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.GetPublicKeyResponse{
		KeyID:     wire.KeyID,
		PublicKey: wire.PublicKey,
		Algorithm: service.KeyAlgorithm(wire.Algorithm),
		Version:   wire.Version,
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleGetKeyMetadata(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.GetKeyMetadata")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/metadata"
	var wire kmsKeyMetadataEnvelopeWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.GetKeyMetadataResponse{
		Metadata:  kmsWireToKeyMetadata(wire.Metadata),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleUpdateKeyMetadata(ctx context.Context, req interface{}) (interface{}, error) {
	var keyID string
	var body *kmsUpdateKeyMetadataRequest
	switch r := req.(type) {
	case *service.UpdateKeyMetadataRequest:
		if r == nil {
			return nil, errors.NewInvalidInput("rest.kms.UpdateKeyMetadata", "request is required")
		}
		keyID = r.KeyID
		// Name and Description are already pointers: nil leaves the field
		// unchanged, as on the server.
		body = &kmsUpdateKeyMetadataRequest{
			Name:        r.Name,
			Description: r.Description,
			Tags:        r.Tags,
			RemoveTags:  r.RemoveTags,
		}
	case *kmsclient.UpdateKeyMetadataRequest:
		if r == nil {
			return nil, errors.NewInvalidInput("rest.kms.UpdateKeyMetadata", "request is required")
		}
		keyID = r.KeyID
		body = &kmsUpdateKeyMetadataRequest{
			Tags:       r.Tags,
			RemoveTags: r.RemoveTags,
		}
		if r.Name != "" {
			name := r.Name
			body.Name = &name
		}
		if r.Description != "" {
			description := r.Description
			body.Description = &description
		}
	default:
		return nil, errors.NewInvalidInput("rest.kms.UpdateKeyMetadata", "request is required")
	}
	if keyID == "" {
		return nil, errors.NewInvalidInput("rest.kms.UpdateKeyMetadata", "key ID is required")
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/metadata"
	var wire kmsKeyMetadataEnvelopeWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPut, endpoint, body, &wire); err != nil {
		return nil, err
	}
	return &service.UpdateKeyMetadataResponse{
		Metadata:  kmsWireToKeyMetadata(wire.Metadata),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// handleGetSupportedAlgorithms returns the []string the KMS SDK client accepts
// directly, matching the embedded/gRPC/QUIC transports.
func (h *kmsRESTHandler) handleGetSupportedAlgorithms(ctx context.Context, _ interface{}) (interface{}, error) {
	var wire kmsSupportedAlgorithmsWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, "/api/v1/kms/algorithms", nil, &wire); err != nil {
		return nil, err
	}
	if wire.Algorithms == nil {
		wire.Algorithms = []string{}
	}
	return wire.Algorithms, nil
}

func (h *kmsRESTHandler) handleSetKeyRotationPolicy(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.SetKeyRotationPolicy")
	if err != nil {
		return nil, err
	}
	intervalSeconds, _ := extractIntField(req, "IntervalSeconds")
	retainVersions, _ := extractIntField(req, "RetainVersions")
	autoRotate, _ := extractBoolField(req, "AutoRotate")
	enabled, _ := extractBoolField(req, "Enabled")
	body := &kmsSetRotationPolicyRequest{
		Enabled:         enabled,
		IntervalSeconds: intervalSeconds,
		RetainVersions:  int(retainVersions),
		AutoRotate:      autoRotate,
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/rotation-policy"
	var wire kmsSetKeyRotationPolicyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPut, endpoint, body, &wire); err != nil {
		return nil, err
	}
	return &service.SetKeyRotationPolicyResponse{
		KeyID:     wire.KeyID,
		Policy:    kmsWireToRotationPolicy(wire.Policy),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleGetKeyRotationPolicy(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.GetKeyRotationPolicy")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/rotation-policy"
	var wire kmsGetKeyRotationPolicyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.GetKeyRotationPolicyResponse{
		KeyID:     wire.KeyID,
		Policy:    kmsWireToRotationPolicy(wire.Policy),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleDeleteKeyRotationPolicy(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.DeleteKeyRotationPolicy")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/rotation-policy"
	var wire kmsDeleteKeyRotationPolicyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodDelete, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.DeleteKeyRotationPolicyResponse{
		KeyID:     wire.KeyID,
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

func (h *kmsRESTHandler) handleBackendStatus(ctx context.Context, _ interface{}) (interface{}, error) {
	var wire kmsBackendStatusWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, "/api/v1/kms/backend/status", nil, &wire); err != nil {
		return nil, err
	}
	return &service.BackendStatusResponse{
		BackendType:  wire.BackendType,
		Status:       wire.Status,
		Capabilities: wire.Capabilities,
		Timestamp:    time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// kmsSafetyConfigWire is the REST shape of a key's AEAD safety limits.
type kmsSafetyConfigWire struct {
	MaxOperations     uint64 `json:"max_operations,omitempty"`
	MaxBytes          uint64 `json:"max_bytes,omitempty"`
	WarningPercent    int    `json:"warning_percent,omitempty"`
	AutoRotatePercent int    `json:"auto_rotate_percent,omitempty"`
}

// kmsSetKeySafetyWire is the REST reply of PUT /api/v1/kms/keys/{name}/safety.
type kmsSetKeySafetyWire struct {
	KeyID     string               `json:"key_id"`
	Config    *kmsSafetyConfigWire `json:"config"`
	Timestamp int64                `json:"timestamp"`
}

// kmsClearKeySafetyWire is the REST reply of DELETE /api/v1/kms/keys/{name}/safety.
type kmsClearKeySafetyWire struct {
	KeyID     string `json:"key_id"`
	Timestamp int64  `json:"timestamp"`
}

// kmsEncryptWire is the REST reply of POST /api/v1/kms/encrypt/{name}.
type kmsEncryptWire struct {
	KeyID      string `json:"key_id"`
	KeyVersion uint64 `json:"key_version"`
	Ciphertext []byte `json:"ciphertext"`
	Nonce      []byte `json:"nonce,omitempty"`
	Timestamp  int64  `json:"timestamp"`
}

// kmsDecryptWire is the REST reply of POST /api/v1/kms/decrypt/{name}.
type kmsDecryptWire struct {
	KeyID      string `json:"key_id"`
	KeyVersion uint64 `json:"key_version"`
	Plaintext  []byte `json:"plaintext"`
	Timestamp  int64  `json:"timestamp"`
}

// handleSetKeySafety sets a key's safety limits through PUT
// /api/v1/kms/keys/{name}/safety; the key ID travels in the path.
func (h *kmsRESTHandler) handleSetKeySafety(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.SetKeySafetyRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("rest.kms.SetKeySafety", "expected *service.SetKeySafetyRequest")
	}
	if r.KeyID == "" {
		return nil, errors.NewInvalidInput("rest.kms.SetKeySafety", "key ID is required")
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(r.KeyID) + "/safety"
	var wire kmsSetKeySafetyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPut, endpoint, r, &wire); err != nil {
		return nil, err
	}
	resp := &service.SetKeySafetyResponse{
		KeyID:     wire.KeyID,
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}
	if wire.Config != nil {
		resp.Config.MaxOperations = wire.Config.MaxOperations
		resp.Config.MaxBytes = wire.Config.MaxBytes
		resp.Config.WarningPercent = wire.Config.WarningPercent
		resp.Config.AutoRotatePercent = wire.Config.AutoRotatePercent
	}
	return resp, nil
}

// handleClearKeySafety clears a key's safety limits through DELETE
// /api/v1/kms/keys/{name}/safety.
func (h *kmsRESTHandler) handleClearKeySafety(ctx context.Context, req interface{}) (interface{}, error) {
	keyID, err := kmsKeyIDFromRequest(req, "rest.kms.ClearKeySafety")
	if err != nil {
		return nil, err
	}
	endpoint := "/api/v1/kms/keys/" + url.PathEscape(keyID) + "/safety"
	var wire kmsClearKeySafetyWire
	if err := h.transport.doJSONRequest(ctx, http.MethodDelete, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.ClearKeySafetyResponse{
		KeyID:     wire.KeyID,
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// handleEncrypt encrypts through POST /api/v1/kms/encrypt/{name}.
func (h *kmsRESTHandler) handleEncrypt(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.EncryptRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("rest.kms.Encrypt", "expected *service.EncryptRequest")
	}
	if r.KeyID == "" {
		return nil, errors.NewInvalidInput("rest.kms.Encrypt", "key ID is required")
	}
	body := struct {
		Plaintext []byte `json:"plaintext"`
		Context   []byte `json:"context,omitempty"`
	}{Plaintext: r.Plaintext, Context: r.Context}
	endpoint := "/api/v1/kms/encrypt/" + url.PathEscape(r.KeyID)
	var wire kmsEncryptWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, endpoint, body, &wire); err != nil {
		return nil, err
	}
	return &service.EncryptResponse{
		KeyID:      wire.KeyID,
		KeyVersion: wire.KeyVersion,
		Ciphertext: wire.Ciphertext,
		Nonce:      wire.Nonce,
		Timestamp:  time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// handleDecrypt decrypts through POST /api/v1/kms/decrypt/{name}.
func (h *kmsRESTHandler) handleDecrypt(ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*service.DecryptRequest)
	if !ok || r == nil {
		return nil, errors.NewInvalidInput("rest.kms.Decrypt", "expected *service.DecryptRequest")
	}
	if r.KeyID == "" {
		return nil, errors.NewInvalidInput("rest.kms.Decrypt", "key ID is required")
	}
	body := struct {
		Ciphertext []byte `json:"ciphertext"`
		Context    []byte `json:"context,omitempty"`
		KeyVersion uint64 `json:"key_version,omitempty"`
	}{Ciphertext: r.Ciphertext, Context: r.Context, KeyVersion: r.KeyVersion}
	endpoint := "/api/v1/kms/decrypt/" + url.PathEscape(r.KeyID)
	var wire kmsDecryptWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, endpoint, body, &wire); err != nil {
		return nil, err
	}
	return &service.DecryptResponse{
		KeyID:      wire.KeyID,
		KeyVersion: wire.KeyVersion,
		Plaintext:  wire.Plaintext,
		Timestamp:  time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// isKMSBackendService reports whether service names the KMS backend service
// ("quicbaas.Backend") the CLI's kms backend verbs call.
func isKMSBackendService(service string) bool {
	return trimRESTServicePrefix(service) == "Backend"
}

// isKMSSafetyService reports whether service names the KMS AEAD safety
// service ("quicbaas.Safety") the CLI's kms safety verbs call.
func isKMSSafetyService(service string) bool {
	return trimRESTServicePrefix(service) == "Safety"
}

// kmsBackendTestWire is the REST reply of POST /api/v1/kms/backend/test.
type kmsBackendTestWire struct {
	Success    bool   `json:"success"`
	DurationNs int64  `json:"duration_ns"`
	Message    string `json:"message"`
	Timestamp  int64  `json:"timestamp"`
}

// kmsSafetyItemWire is one key or DEK in the safety check and report replies.
type kmsSafetyItemWire struct {
	ID             string  `json:"id"`
	Type           string  `json:"type"`
	OperationCount uint64  `json:"operation_count"`
	BytesProcessed uint64  `json:"bytes_processed"`
	UsagePercent   float64 `json:"usage_percent"`
	MaxOperations  uint64  `json:"max_operations"`
	MaxBytes       uint64  `json:"max_bytes"`
}

// kmsSafetyCheckWire is the REST reply of GET /api/v1/kms/safety/check.
type kmsSafetyCheckWire struct {
	Items            []kmsSafetyItemWire `json:"items"`
	ThresholdPercent float64             `json:"threshold_percent"`
	TotalKeysChecked int                 `json:"total_keys_checked"`
	TotalDEKsChecked int                 `json:"total_deks_checked"`
	Timestamp        int64               `json:"timestamp"`
}

// kmsAEADServerConfigWire is the server-wide AEAD configuration in the
// safety report reply.
type kmsAEADServerConfigWire struct {
	Enforce           bool   `json:"enforce"`
	MaxOperations     uint64 `json:"max_operations"`
	MaxBytes          uint64 `json:"max_bytes"`
	WarningPercent    int    `json:"warning_percent"`
	AutoRotatePercent int    `json:"auto_rotate_percent"`
}

// kmsSafetyReportWire is the REST reply of GET /api/v1/kms/safety/report.
type kmsSafetyReportWire struct {
	Items               []kmsSafetyItemWire     `json:"items"`
	TotalOperations     uint64                  `json:"total_operations"`
	TotalBytesProcessed uint64                  `json:"total_bytes_processed"`
	ServerConfig        kmsAEADServerConfigWire `json:"server_config"`
	Timestamp           int64                   `json:"timestamp"`
}

// handleBackendRequest dispatches the quicbaas.Backend service methods.
func (h *kmsRESTHandler) handleBackendRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	switch method {
	case "Status":
		return h.handleBackendStatus(ctx, req)
	case "Test":
		return h.handleBackendTest(ctx, req)
	default:
		return nil, errors.NewInvalidInput("rest.kms.Backend", "unknown method: "+method)
	}
}

// handleSafetyRequest dispatches the quicbaas.Safety service methods.
func (h *kmsRESTHandler) handleSafetyRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	switch method {
	case "Check":
		return h.handleSafetyCheck(ctx, req)
	case "Report":
		return h.handleSafetyReport(ctx, req)
	default:
		return nil, errors.NewInvalidInput("rest.kms.Safety", "unknown method: "+method)
	}
}

// handleBackendTest runs the backend self-test through POST
// /api/v1/kms/backend/test.
func (h *kmsRESTHandler) handleBackendTest(ctx context.Context, _ interface{}) (interface{}, error) {
	var wire kmsBackendTestWire
	if err := h.transport.doJSONRequest(ctx, http.MethodPost, "/api/v1/kms/backend/test", nil, &wire); err != nil {
		return nil, err
	}
	return &service.BackendTestResponse{
		Success:   wire.Success,
		Duration:  time.Duration(wire.DurationNs),
		Message:   wire.Message,
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// handleSafetyCheck lists the keys and DEKs over a usage threshold through
// GET /api/v1/kms/safety/check. A nil request or a zero threshold sends no
// query, so the server applies its default.
func (h *kmsRESTHandler) handleSafetyCheck(ctx context.Context, req interface{}) (interface{}, error) {
	endpoint := "/api/v1/kms/safety/check"
	switch r := req.(type) {
	case nil:
	case *service.SafetyCheckRequest:
		if r != nil && r.ThresholdPercent != 0 {
			q := url.Values{}
			q.Set("threshold_percent", strconv.FormatFloat(r.ThresholdPercent, 'f', -1, 64))
			endpoint += "?" + q.Encode()
		}
	default:
		return nil, errors.NewInvalidInput("rest.kms.SafetyCheck", "expected *service.SafetyCheckRequest")
	}
	var wire kmsSafetyCheckWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.SafetyCheckResponse{
		Items:            kmsWireToSafetyItems(wire.Items),
		ThresholdPercent: wire.ThresholdPercent,
		TotalKeysChecked: wire.TotalKeysChecked,
		TotalDEKsChecked: wire.TotalDEKsChecked,
		Timestamp:        time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// handleSafetyReport returns the usage of every key and DEK through GET
// /api/v1/kms/safety/report.
func (h *kmsRESTHandler) handleSafetyReport(ctx context.Context, req interface{}) (interface{}, error) {
	endpoint := "/api/v1/kms/safety/report"
	switch r := req.(type) {
	case nil:
	case *service.SafetyReportRequest:
		if r != nil && r.IncludeDetails {
			endpoint += "?include_details=true"
		}
	default:
		return nil, errors.NewInvalidInput("rest.kms.SafetyReport", "expected *service.SafetyReportRequest")
	}
	var wire kmsSafetyReportWire
	if err := h.transport.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &wire); err != nil {
		return nil, err
	}
	return &service.SafetyReportResponse{
		Items:               kmsWireToSafetyItems(wire.Items),
		TotalOperations:     wire.TotalOperations,
		TotalBytesProcessed: wire.TotalBytesProcessed,
		ServerConfig: service.AEADServerConfig{
			Enforce:           wire.ServerConfig.Enforce,
			MaxOperations:     wire.ServerConfig.MaxOperations,
			MaxBytes:          wire.ServerConfig.MaxBytes,
			WarningPercent:    wire.ServerConfig.WarningPercent,
			AutoRotatePercent: wire.ServerConfig.AutoRotatePercent,
		},
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}, nil
}

// kmsWireToSafetyItems converts the safety items of a check or report reply.
func kmsWireToSafetyItems(wire []kmsSafetyItemWire) []service.SafetyCheckItem {
	items := make([]service.SafetyCheckItem, 0, len(wire))
	for _, w := range wire {
		items = append(items, service.SafetyCheckItem{
			ID:             w.ID,
			Type:           w.Type,
			OperationCount: w.OperationCount,
			BytesProcessed: w.BytesProcessed,
			UsagePercent:   w.UsagePercent,
			MaxOperations:  w.MaxOperations,
			MaxBytes:       w.MaxBytes,
		})
	}
	return items
}

// =============================================================================
// Conversion helpers
// =============================================================================

func kmsWireToGenerateKeyResponse(wire *kmsGenerateKeyWire) *service.GenerateKeyResponse {
	return &service.GenerateKeyResponse{
		Key:       kmsWireToKeyHandle(wire.Key),
		Metadata:  kmsWireToKeyMetadata(wire.Metadata),
		Timestamp: time.Unix(wire.Timestamp, 0).UTC(),
	}
}

func kmsWireToKeyHandle(wire *kmsKeyHandleWire) *service.KeyHandle {
	if wire == nil {
		return nil
	}
	return &service.KeyHandle{
		KeyID:     wire.KeyID,
		Version:   uint64(wire.Version),
		Algorithm: service.KeyAlgorithm(wire.Algorithm),
		Status:    service.KeyStatus(wire.Status),
		CreatedAt: time.Unix(wire.CreatedAt, 0).UTC(),
	}
}

func kmsWireToKeyMetadata(wire *kmsKeyMetadataWire) *service.KeyMetadata {
	if wire == nil {
		return nil
	}
	meta := &service.KeyMetadata{
		KeyID:              wire.KeyID,
		Name:               wire.Name,
		Description:        wire.Description,
		Algorithm:          service.KeyAlgorithm(wire.Algorithm),
		Status:             service.KeyStatus(wire.Status),
		Usage:              make([]service.KeyUsage, 0, len(wire.Usage)),
		Version:            uint64(wire.Version),
		Exportable:         wire.Exportable,
		DeletionProtection: wire.DeletionProtection,
		CreatedAt:          time.Unix(wire.CreatedAt, 0).UTC(),
		UpdatedAt:          time.Unix(wire.UpdatedAt, 0).UTC(),
		Tags:               wire.Tags,
		Owner:              wire.Owner,
	}
	for _, u := range wire.Usage {
		meta.Usage = append(meta.Usage, service.KeyUsage(u))
	}
	if wire.LastUsedAt != 0 {
		t := time.Unix(wire.LastUsedAt, 0).UTC()
		meta.LastUsedAt = &t
	}
	return meta
}

// kmsWireToPolicy converts the REST policy wire shape into the service
// KeyPolicy. A restriction the result omits or garbles is refused, never read
// as "unrestricted": a read-modify-write caller would otherwise erase it.
func kmsWireToPolicy(wire *kmsKeyPolicyWire) (*service.KeyPolicy, error) {
	const op = "rest.kms.GetKeyPolicy"
	if wire == nil {
		return nil, nil
	}
	if wire.AllowedPrincipals == nil {
		return nil, errors.NewInternal(op, "policy has no allowed_principals list")
	}
	if wire.DeniedPrincipals == nil {
		return nil, errors.NewInternal(op, "policy has no denied_principals list")
	}
	policy := &service.KeyPolicy{
		KeyID:             wire.KeyID,
		Version:           wire.Version,
		AllowedOperations: make([]service.KeyUsage, 0, len(wire.AllowedOperations)),
		AllowedPrincipals: *wire.AllowedPrincipals,
		DeniedPrincipals:  *wire.DeniedPrincipals,
		RotationRequired:  wire.RotationRequired,
		RequireMFA:        wire.RequireMFA,
		UpdatedAt:         time.Unix(wire.UpdatedAt, 0).UTC(),
	}
	for _, usage := range wire.AllowedOperations {
		policy.AllowedOperations = append(policy.AllowedOperations, service.KeyUsage(usage))
	}
	expiresAt, err := kmsPolicyExpiry(op, wire.ExpiresAt)
	if err != nil {
		return nil, err
	}
	policy.ExpiresAt = expiresAt
	maxUsage, err := kmsPolicyMaxUsage(op, wire.MaxUsageCount)
	if err != nil {
		return nil, err
	}
	policy.MaxUsageCount = maxUsage
	return policy, nil
}

// kmsPolicyExpiry reads the policy expiry, which the result must carry as an
// RFC 3339 string or as null for a policy that never expires.
func kmsPolicyExpiry(op string, raw json.RawMessage) (*time.Time, error) {
	if raw == nil {
		return nil, errors.NewInternal(op, "policy has no expires_at")
	}
	if string(raw) == "null" {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, errors.NewInternal(op, "policy expires_at is not an RFC 3339 string")
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, errors.NewInternal(op, "policy expires_at is not RFC 3339: "+err.Error())
	}
	return &t, nil
}

// kmsPolicyMaxUsage reads the usage limit, which the result must carry as a
// number or as null for a key with no limit.
func kmsPolicyMaxUsage(op string, raw json.RawMessage) (*uint64, error) {
	if raw == nil {
		return nil, errors.NewInternal(op, "policy has no max_usage_count")
	}
	if string(raw) == "null" {
		return nil, nil
	}
	var n uint64
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, errors.NewInternal(op, "policy max_usage_count is not a non-negative integer")
	}
	return &n, nil
}

// kmsWireToRotationPolicy converts the REST rotation-policy wire shape into the
// canonical service RotationPolicy.
func kmsWireToRotationPolicy(wire *kmsRotationPolicyWire) *service.RotationPolicy {
	if wire == nil {
		return nil
	}
	policy := &service.RotationPolicy{
		Enabled:        wire.Enabled,
		Interval:       time.Duration(wire.IntervalSeconds) * time.Second,
		RetainVersions: wire.RetainVersions,
		AutoRotate:     wire.AutoRotate,
	}
	if wire.NextRotationUnix != 0 {
		policy.NextRotation = time.Unix(wire.NextRotationUnix, 0).UTC()
	}
	return policy
}

// kmsSDKPolicyToService converts the exported SDK KeyPolicy into the canonical
// service KeyPolicy the server's SetKeyPolicy handler unmarshals. Zero
// ExpiresAt/MaxUsageCount map to nil (no expiry / no usage limit).
func kmsSDKPolicyToService(keyID string, p *kmsclient.KeyPolicy) (*service.KeyPolicy, error) {
	if p == nil {
		return nil, nil
	}
	if p.Version < 0 {
		return nil, errors.NewInvalidInput("rest.kms.SetKeyPolicy", "policy version must not be negative")
	}
	svcPolicy := &service.KeyPolicy{
		KeyID:             keyID,
		Version:           uint64(p.Version),
		AllowedOperations: make([]service.KeyUsage, 0, len(p.AllowedOperations)),
		AllowedPrincipals: p.AllowedPrincipals,
		DeniedPrincipals:  p.DeniedPrincipals,
		RotationRequired:  p.RotationRequired,
		RequireMFA:        p.RequireMFA,
		UpdatedAt:         p.UpdatedAt,
	}
	for _, op := range p.AllowedOperations {
		svcPolicy.AllowedOperations = append(svcPolicy.AllowedOperations, service.KeyUsage(kmsUsageToString(op)))
	}
	if !p.ExpiresAt.IsZero() {
		expiresAt := p.ExpiresAt
		svcPolicy.ExpiresAt = &expiresAt
	}
	if p.MaxUsageCount > 0 {
		maxUsage := p.MaxUsageCount
		svcPolicy.MaxUsageCount = &maxUsage
	}
	return svcPolicy, nil
}

// kmsKeyIDFromRequest extracts the KeyID field from any KMS request struct that
// carries one. The internal request types (getKeyRequest, rotateKeyRequest,
// etc.) are unexported, so the field is read via a minimal interface match on
// the concrete pointer types the SDK client constructs.
func kmsKeyIDFromRequest(req interface{}, op string) (string, error) {
	keyID, ok := extractKeyIDField(req)
	if !ok || keyID == "" {
		return "", errors.NewInvalidInput(op, "key ID is required")
	}
	return keyID, nil
}

// kmsUsagesToStrings converts SDK key usages into the lowercase service
// convention the server stores (service.KeyUsage values).
func kmsUsagesToStrings(usages []kmsclient.KeyUsage) []string {
	out := make([]string, 0, len(usages))
	for _, u := range usages {
		out = append(out, kmsUsageToString(u))
	}
	return out
}

// kmsServiceUsagesToStrings converts service key usages to their wire strings.
// Service usages already use the server's lowercase convention.
func kmsServiceUsagesToStrings(usages []service.KeyUsage) []string {
	out := make([]string, 0, len(usages))
	for _, u := range usages {
		out = append(out, string(u))
	}
	return out
}

func kmsUsageToString(u kmsclient.KeyUsage) string {
	switch u {
	case kmsclient.KeyUsageEncrypt:
		return string(service.KeyUsageEncrypt)
	case kmsclient.KeyUsageDecrypt:
		return string(service.KeyUsageDecrypt)
	case kmsclient.KeyUsageSign:
		return string(service.KeyUsageSign)
	case kmsclient.KeyUsageVerify:
		return string(service.KeyUsageVerify)
	case kmsclient.KeyUsageWrap:
		return string(service.KeyUsageWrapKey)
	case kmsclient.KeyUsageUnwrap:
		return string(service.KeyUsageWrapKey)
	case kmsclient.KeyUsageGenerateMAC:
		return string(service.KeyUsageGenerateMAC)
	case kmsclient.KeyUsageVerifyMAC:
		return string(service.KeyUsageVerifyMAC)
	default:
		return ""
	}
}

func kmsStatusToString(s kmsclient.KeyStatus) string {
	switch s {
	case kmsclient.KeyStatusEnabled:
		return string(service.KeyStatusEnabled)
	case kmsclient.KeyStatusDisabled:
		return string(service.KeyStatusDisabled)
	case kmsclient.KeyStatusPendingDeletion:
		return string(service.KeyStatusPendingDeletion)
	case kmsclient.KeyStatusDeleted:
		return string(service.KeyStatusDeleted)
	default:
		return ""
	}
}

// kmsWrappingAlgToString maps the SDK wrapping-algorithm enum to the name the
// service's isValidWrappingAlgorithm check (pkg/service/kms_helpers.go)
// accepts. ECDH-ES uses the RFC 7518 §4.6 name ECDH-ES+A256KW, as the gRPC
// transport does. An unknown value maps to "", which the service refuses.
func kmsWrappingAlgToString(a kmsclient.WrappingAlgorithm) string {
	name, known := a.ServiceName()
	if !known {
		return ""
	}
	return name
}
