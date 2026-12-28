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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// =============================================================================
// Node Management Handlers
// =============================================================================

// HandleReplaceNode checks a node replacement request and passes it to the
// service, which refuses it as not implemented: the answer is 501 and no
// membership changes. Add the new member with POST /membership/add and then
// remove the old one with POST /membership/remove.
// PUT /api/v1/cluster/nodes/{nodeId}/replace.
func (s *Server) HandleReplaceNode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Extract failed node ID from URL
	failedNodeIDParam := chi.URLParam(r, "nodeId")
	failedNodeID, err := strconv.ParseUint(failedNodeIDParam, 10, 64)
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "nodeId",
			Message: "invalid node ID",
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

	// Parse request
	var req ReplaceNodeRequest
	if err := json.Unmarshal(body, &req); err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "invalid JSON body",
		})
		return
	}

	// Validate request
	if req.ReplacementNodeID == 0 {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "replacement_node_id",
			Message: "replacement_node_id is required",
		})
		return
	}

	if req.ReplacementAddress == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "replacement_address",
			Message: "replacement_address is required",
		})
		return
	}

	if req.ReplacementIdentity != "" && !validMemberIdentity(req.ReplacementIdentity) {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "replacement_identity",
			Message: "replacement_identity must be spki:<sha256-hex>",
		})
		return
	}

	// The request names the platform shard, as the gRPC ReplaceNode handler's
	// does; the replacement's member identity goes with it.
	// The service refuses every node replacement, so the handler has no
	// success answer: a reply without an error is refused the same way, and
	// never reads as a replaced node.
	_, err = s.service.ReplaceNode(ctx, &service.ReplaceNodeRequest{
		ShardID:    shards.PlatformShardID,
		OldNodeID:  failedNodeID,
		NewNodeID:  req.ReplacementNodeID,
		NewAddress: req.ReplacementAddress,
		Identity:   req.ReplacementIdentity,
	})
	if err == nil {
		err = service.NewError(errors.ErrNotImplemented, "rest.ReplaceNode",
			"node replacement is not implemented and the membership was not changed")
	}
	s.handleServiceError(w, r, err)
}

// validMemberIdentity reports whether id is a Raft member identity of the
// form spki:<sha256-hex>: the prefix and 64 lowercase hex digits.
func validMemberIdentity(id string) bool {
	const prefix = "spki:"
	if len(id) != len(prefix)+64 || id[:len(prefix)] != prefix {
		return false
	}
	for _, c := range id[len(prefix):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// =============================================================================
// Migration Handlers
// =============================================================================

// HandleStartMigration starts a data migration operation
// POST /api/v1/cluster/migrate.
func (s *Server) HandleStartMigration(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "failed to read request body",
		})
		return
	}
	defer r.Body.Close()

	// Parse request
	var req MigrationRequest
	if err := json.Unmarshal(body, &req); err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "invalid JSON body",
		})
		return
	}

	// Validate request
	if req.SourceShardID == 0 {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "source_shard_id",
			Message: "source_shard_id is required",
		})
		return
	}

	if req.TargetShardID == 0 {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "target_shard_id",
			Message: "target_shard_id is required",
		})
		return
	}

	// For now, return a simple response
	// Real implementation would start an async migration job
	resp := MigrationResponse{
		OperationID:   fmt.Sprintf("migration-%d-%d-%d", req.SourceShardID, req.TargetShardID, time.Now().Unix()),
		Status:        "started",
		SourceShardID: req.SourceShardID,
		TargetShardID: req.TargetShardID,
		EstimatedTime: 0,
		Timestamp:     time.Now(),
	}

	// Suppress unused variable warning
	_ = ctx

	RespondJSON(w, r, http.StatusAccepted, resp)
}

// HandleGetMigrationStatus gets the status of a migration operation
// GET /api/v1/cluster/migrate/status.
func (s *Server) HandleGetMigrationStatus(w http.ResponseWriter, r *http.Request) {
	// Get operation ID from query parameter
	operationID := r.URL.Query().Get("operation_id")
	if operationID == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "operation_id",
			Message: "operation_id query parameter is required",
		})
		return
	}

	// For now, return a not found response
	// Real implementation would look up migration status
	resp := MigrationStatusResponse{
		OperationID:     operationID,
		Status:          "not_found",
		KeysProcessed:   0,
		BytesProcessed:  0,
		PercentComplete: 0,
		ElapsedTime:     0,
		Timestamp:       time.Now(),
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// HandleCancelMigration cancels an ongoing migration operation
// DELETE /api/v1/cluster/migrate.
func (s *Server) HandleCancelMigration(w http.ResponseWriter, r *http.Request) {
	// Get operation ID from query parameter
	operationID := r.URL.Query().Get("operation_id")
	if operationID == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "operation_id",
			Message: "operation_id query parameter is required",
		})
		return
	}

	// For now, return a simple response
	// Real implementation would cancel the migration job
	resp := CancelMigrationResponse{
		OperationID: operationID,
		Cancelled:   true,
		Message:     "migration cancelled",
		Timestamp:   time.Now(),
	}

	RespondJSON(w, r, http.StatusOK, resp)
}

// =============================================================================
// Upgrade Handlers
// =============================================================================

// HandleStartUpgrade starts a rolling upgrade operation
// POST /api/v1/cluster/upgrade.
func (s *Server) HandleStartUpgrade(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "failed to read request body",
		})
		return
	}
	defer r.Body.Close()

	// Parse request
	var req UpgradeRequest
	if err := json.Unmarshal(body, &req); err != nil {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Message: "invalid JSON body",
		})
		return
	}

	// Validate request
	if req.TargetVersion == "" {
		RespondError(w, r, http.StatusBadRequest, &ValidationError{
			Field:   "target_version",
			Message: "target_version is required",
		})
		return
	}

	// For now, return a simple response
	// Real implementation would start an async upgrade job
	resp := UpgradeResponse{
		OperationID:   fmt.Sprintf("upgrade-%s-%d", req.TargetVersion, time.Now().Unix()),
		Status:        "started",
		TargetVersion: req.TargetVersion,
		Timestamp:     time.Now(),
	}

	// Suppress unused variable warning
	_ = ctx

	RespondJSON(w, r, http.StatusAccepted, resp)
}

// HandleGetUpgradeStatus gets the status of an upgrade operation
// GET /api/v1/cluster/upgrade/status.
func (s *Server) HandleGetUpgradeStatus(w http.ResponseWriter, r *http.Request) {
	// Get operation ID from query parameter (optional)
	operationID := r.URL.Query().Get("operation_id")

	// For now, return a not running response
	// Real implementation would track upgrade progress
	resp := UpgradeStatusResponse{
		OperationID:     operationID,
		Status:          "not_running",
		NodesUpgraded:   0,
		TotalNodes:      0,
		PercentComplete: 0,
		CurrentVersion:  "",
		TargetVersion:   "",
		Timestamp:       time.Now(),
	}

	RespondJSON(w, r, http.StatusOK, resp)
}
