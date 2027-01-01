//go:build rest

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

package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/conv"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/id"
)

// kvNamedTenant resolves the tenant a KV request names in X-Tenant-ID
// (namedTenantRequest).
func kvNamedTenant(w http.ResponseWriter, r *http.Request) (context.Context, bool) {
	return namedTenantRequest(w, r, "rest.KV")
}

// namedTenantRequest resolves the tenant a request names in X-Tenant-ID as
// tenantctx.ContextForTarget allows: the caller's own tenant runs the request
// in the caller's tenant; any other tenant, for every caller including the
// system tenant, is answered 403 and returns ok=false. A request that names
// no tenant runs on its context unchanged. A request that repeats the
// header with different values is answered 403: it names no single target.
func namedTenantRequest(w http.ResponseWriter, r *http.Request, op string) (context.Context, bool) {
	values := r.Header.Values("X-Tenant-ID")
	if len(values) == 0 {
		return r.Context(), true
	}
	requested := values[0]
	for _, v := range values[1:] {
		if v != requested {
			RespondError(w, r, http.StatusForbidden, fmt.Errorf("%s: X-Tenant-ID names both %q and %q", op, requested, v))
			return nil, false
		}
	}
	if requested == "" {
		return r.Context(), true
	}
	ctx, _, err := tenantctx.ContextForTarget(r.Context(), op, requested)
	if err != nil {
		RespondError(w, r, http.StatusForbidden, err)
		return nil, false
	}
	return ctx, true
}

// withNamedTenant runs h on the request's context resolved by
// namedTenantRequest, so a request naming another tenant is answered 403
// before h reaches the service.
func withNamedTenant(op string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, ok := namedTenantRequest(w, r, op)
		if !ok {
			return
		}
		h(w, r.WithContext(ctx))
	}
}

// HandleKVPut handles PUT/POST requests to store key-value pairs with string keys.
// Endpoint: PUT/POST /api/v1/kv/{type}/{key}
//
// The string key is hashed to a uint64 for internal storage, but the original
// string key is preserved in the data payload for retrieval. The body is JSON:
// a KVPutRequest, or the value itself. A body that is not JSON is answered 400.
func (s *Server) HandleKVPut(w http.ResponseWriter, r *http.Request) {
	ctx, ok := kvNamedTenant(w, r)
	if !ok {
		return
	}

	// Extract entity type and key from URL
	entityType := chi.URLParam(r, "type")
	key := chi.URLParam(r, "key")

	if entityType == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "type",
			Message: "entity type is required",
		})
		return
	}

	if key == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "key",
			Message: "key is required",
		})
		return
	}

	// URL-decode the key
	decodedKey, err := url.PathUnescape(key)
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "key",
			Message: "invalid key encoding",
		})
		return
	}

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "failed to read request body",
		})
		return
	}
	defer r.Body.Close()

	// A put names a value: no body is not a put of null, which a caller sends
	// as the JSON null.
	if len(body) == 0 {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "body is required: send the value as JSON",
		})
		return
	}
	// encoding/json accepts bytes that are not UTF-8 inside a string and the
	// raw value keeps them, so they are refused here.
	if !utf8.Valid(body) {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "body is not valid UTF-8",
		})
		return
	}

	// Parse the body: a KVPutRequest, or the value itself.
	var reqBody KVPutRequest
	var valueData json.RawMessage
	if err := json.Unmarshal(body, &reqBody); err == nil && len(reqBody.Value) > 0 {
		valueData = reqBody.Value
	} else if err := json.Unmarshal(body, &valueData); err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: fmt.Sprintf("body is not valid JSON: %v", err),
		})
		return
	}

	// Validate consistency level if provided
	if reqBody.ConsistencyLevel != "" {
		if err := ConsistencyLevel(reqBody.ConsistencyLevel).Validate(); err != nil {
			RespondError(w, r, http.StatusBadRequest, err)
			return
		}
	}

	// Create a wrapper that includes the original string key for retrieval
	// This allows us to store the string key alongside the value
	kvWrapper := kvDataWrapper{
		Key:   decodedKey,
		Value: valueData,
	}
	wrappedData, err := json.Marshal(kvWrapper)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, &InternalServerError{
			Message: "failed to encode data",
		})
		return
	}

	// Hash the string key to get a consistent uint64 ID
	hashedID := hashStringKey(entityType, decodedKey)

	// Route to shard
	shardID := s.shardRouter.Route(entityType, hashedID)
	if s.config.ExposeShardHeader {
		w.Header().Set("X-QuicBaaS-Shard", fmt.Sprintf("%d", shardID))
	}
	incRestShardRequest(shardID, entityType, "kv_put")

	// Convert to service request
	serviceReq := &service.PutRequest{
		EntityType:  entityType,
		ID:          hashedID,
		Data:        wrappedData,
		Consistency: convertToServiceConsistency(ConsistencyLevel(reqBody.ConsistencyLevel)),
	}

	// Call service
	serviceResp, err := s.service.Put(ctx, serviceReq)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}

	// Build response
	resp := KVPutResponse{
		EntityType: entityType,
		Key:        decodedKey,
		Success:    serviceResp.ID > 0,
		Message:    "stored successfully",
		Timestamp:  time.Unix(0, serviceResp.Timestamp),
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// HandleKVGet handles GET requests to retrieve values by string key.
// Endpoint: GET /api/v1/kv/{type}/{key}.
func (s *Server) HandleKVGet(w http.ResponseWriter, r *http.Request) {
	ctx, ok := kvNamedTenant(w, r)
	if !ok {
		return
	}

	// Extract entity type and key from URL
	entityType := chi.URLParam(r, "type")
	key := chi.URLParam(r, "key")

	if entityType == "" || key == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "entity type and key are required",
		})
		return
	}

	// URL-decode the key
	decodedKey, err := url.PathUnescape(key)
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "key",
			Message: "invalid key encoding",
		})
		return
	}

	// Get consistency level from query params
	consistencyLevelStr := r.URL.Query().Get("consistency")
	if consistencyLevelStr != "" {
		if err := ConsistencyLevel(consistencyLevelStr).Validate(); err != nil {
			RespondError(w, r, http.StatusBadRequest, err)
			return
		}
	}

	// Hash the string key to get the same uint64 ID used during Put
	hashedID := hashStringKey(entityType, decodedKey)

	// Route to shard
	shardID := s.shardRouter.Route(entityType, hashedID)
	if s.config.ExposeShardHeader {
		w.Header().Set("X-QuicBaaS-Shard", fmt.Sprintf("%d", shardID))
	}
	incRestShardRequest(shardID, entityType, "kv_get")

	// Convert to service request
	serviceReq := &service.GetRequest{
		EntityType:  entityType,
		ID:          hashedID,
		Consistency: convertToServiceConsistency(ConsistencyLevel(consistencyLevelStr)),
	}

	// Call service
	serviceResp, err := s.service.Get(ctx, serviceReq)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}

	// Check if key exists
	if !serviceResp.Found {
		RespondError(w, r, http.StatusNotFound, &NotFoundError{
			Resource: fmt.Sprintf("%s/%s", entityType, decodedKey),
		})
		return
	}

	// Unwrap the stored data to get the original value
	var wrapper kvDataWrapper
	if err := json.Unmarshal(serviceResp.Data, &wrapper); err != nil || (wrapper.Key == "" && wrapper.Value == nil) {
		// If we can't unmarshal as wrapper or wrapper fields are empty, return the raw data
		// (for backwards compatibility with non-KV stored data, e.g., transaction PUT)
		resp := KVGetResponse{
			EntityType: entityType,
			Key:        decodedKey,
			Value:      serviceResp.Data,
			Found:      serviceResp.Found,
			Timestamp:  time.Unix(0, serviceResp.Timestamp),
		}
		RespondJSON(w, r, http.StatusOK, resp)
		return
	}

	// Build response with unwrapped value
	resp := KVGetResponse{
		EntityType: entityType,
		Key:        decodedKey,
		Value:      wrapper.Value,
		Found:      serviceResp.Found,
		Timestamp:  time.Unix(0, serviceResp.Timestamp),
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// HandleKVDelete handles DELETE requests to remove key-value pairs.
// Endpoint: DELETE /api/v1/kv/{type}/{key}.
func (s *Server) HandleKVDelete(w http.ResponseWriter, r *http.Request) {
	ctx, ok := kvNamedTenant(w, r)
	if !ok {
		return
	}

	// Extract entity type and key from URL
	entityType := chi.URLParam(r, "type")
	key := chi.URLParam(r, "key")

	if entityType == "" || key == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "entity type and key are required",
		})
		return
	}

	// URL-decode the key
	decodedKey, err := url.PathUnescape(key)
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "key",
			Message: "invalid key encoding",
		})
		return
	}

	// Hash the string key to get the same uint64 ID
	hashedID := hashStringKey(entityType, decodedKey)

	// Route to shard
	shardID := s.shardRouter.Route(entityType, hashedID)
	if s.config.ExposeShardHeader {
		w.Header().Set("X-QuicBaaS-Shard", fmt.Sprintf("%d", shardID))
	}
	incRestShardRequest(shardID, entityType, "kv_delete")

	// Convert to service request
	serviceReq := &service.DeleteRequest{
		EntityType:  entityType,
		ID:          hashedID,
		Consistency: service.ConsistencyLevelLinearizable,
	}

	// Call service
	serviceResp, err := s.service.Delete(ctx, serviceReq)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}

	// Build response
	resp := KVDeleteResponse{
		EntityType: entityType,
		Key:        decodedKey,
		Deleted:    serviceResp.Deleted,
		Message:    "deleted successfully",
		Timestamp:  time.Unix(0, serviceResp.Timestamp),
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// HandleKVList handles GET requests to list key-value pairs for an entity type.
// Endpoint: GET /api/v1/kv/{type}.
func (s *Server) HandleKVList(w http.ResponseWriter, r *http.Request) {
	ctx, ok := kvNamedTenant(w, r)
	if !ok {
		return
	}

	// Extract entity type from URL
	entityType := chi.URLParam(r, "type")
	if entityType == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "type",
			Message: "entity type is required",
		})
		return
	}

	// Parse query parameters
	limitStr := r.URL.Query().Get("limit")
	cursor := r.URL.Query().Get("cursor")
	consistencyLevel := r.URL.Query().Get("consistency")

	limit := uint64(100) // Default limit
	if limitStr != "" {
		parsedLimit, err := strconv.ParseUint(limitStr, 10, 64)
		if err != nil || parsedLimit == 0 || parsedLimit > 1000 {
			RespondError(w, r, http.StatusBadRequest, &ValidationError{
				Field:   "limit",
				Message: "limit must be between 1 and 1000",
			})
			return
		}
		limit = parsedLimit
	}

	// Validate consistency level
	if consistencyLevel != "" {
		if err := ConsistencyLevel(consistencyLevel).Validate(); err != nil {
			RespondError(w, r, http.StatusBadRequest, err)
			return
		}
	}

	// Route to shard (use 0 for ID since we're listing)
	shardID := s.shardRouter.Route(entityType, 0)
	if s.config.ExposeShardHeader {
		w.Header().Set("X-QuicBaaS-Shard", fmt.Sprintf("%d", shardID))
	}
	incRestShardRequest(shardID, entityType, "kv_list")

	// Convert to service request
	serviceReq := &service.ListRequest{
		EntityType:  entityType,
		Consistency: convertToServiceConsistency(ConsistencyLevel(consistencyLevel)),
		PageSize:    limit,
		PageToken:   cursor,
	}

	// Create channel for streaming results
	stream := make(chan *service.ListResponse, 1)
	errChan := make(chan error, 1)

	// Call service in goroutine
	go func() {
		err := s.service.List(ctx, serviceReq, stream)
		if err != nil {
			errChan <- err
		}
		close(errChan)
	}()

	// Wait for first response or error
	listResp, timedOut, err := firstStreamResponse(ctx, stream, errChan)
	switch {
	case timedOut:
		RespondError(w, r, http.StatusRequestTimeout, &RequestTimeoutError{
			Timeout: 30 * time.Second,
		})
		return
	case err != nil:
		s.handleServiceError(w, r, err)
		return
	}

	// Handle nil response
	if listResp == nil {
		listResp = &service.ListResponse{
			Entities:      []*service.Entity{},
			NextPageToken: "",
			TotalCount:    0,
		}
	}

	// Convert to REST response, extracting original keys from wrapper
	items := make([]KVListItem, 0, len(listResp.Entities))
	for _, entity := range listResp.Entities {
		var wrapper kvDataWrapper
		if err := json.Unmarshal(entity.Data, &wrapper); err != nil {
			// Skip entities that don't have the KV wrapper format
			// (they were stored via entity API, not KV API)
			continue
		}
		items = append(items, KVListItem{
			Key:       wrapper.Key,
			Value:     wrapper.Value,
			Timestamp: time.Unix(0, entity.Timestamp),
		})
	}

	total, err := conv.SafeUint64ToInt(listResp.TotalCount)
	if err != nil {
		s.handleServiceError(w, r, api.NewEncodeError("rest.kv.list", "total count", err))
		return
	}

	// Build response
	resp := KVListResponse{
		EntityType: entityType,
		Items:      items,
		Total:      total,
		NextCursor: listResp.NextPageToken,
		HasMore:    listResp.NextPageToken != "",
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// kvDataWrapper wraps KV data to preserve the original string key.
type kvDataWrapper struct {
	Key   string          `json:"_key"`
	Value json.RawMessage `json:"_value"`
}

// hashStringKey converts a string key to a uint64 ID using FNV-1a hash.
// This provides a consistent mapping from string keys to numeric IDs.
func hashStringKey(entityType, key string) uint64 {
	return id.HashString(entityType + ":" + key)
}
