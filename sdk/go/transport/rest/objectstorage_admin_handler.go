// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package rest

import (
	"context"
	"net/http"
	"net/url"

	osadmin "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorageadmin"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/osadminconv"
)

const (
	objectStorageAdminBackendsPath = "/api/v1/admin/object-backends"
	objectStorageAdminStoragePath  = "/api/v1/admin/storage"
)

// The reply types below carry the JSON names of the API document themselves.
// The types of pkg/service are not decoded into: whether those have tags
// depends on the root module version a program resolves.

type objectStorageAdminCreateBackendReply struct {
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
}

type objectStorageAdminUpdateBackendReply struct {
	Name      string `json:"name"`
	UpdatedAt int64  `json:"updated_at"`
}

type objectStorageAdminDeleteBackendReply struct {
	Name            string `json:"name"`
	Deleted         bool   `json:"deleted"`
	MigratedObjects int64  `json:"migrated_objects"`
}

type objectStorageAdminSetBackendStatusReply struct {
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	UpdatedAt int64  `json:"updated_at"`
}

type objectStorageAdminBackendReply struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Enabled     bool   `json:"enabled"`
	Tier        string `json:"tier"`
	Region      string `json:"region"`
	ObjectCount int64  `json:"object_count"`
	TotalSize   int64  `json:"total_size"`
	Health      *struct {
		Healthy bool `json:"healthy"`
	} `json:"health"`
}

type objectStorageAdminTenantReply struct {
	TenantID     string `json:"tenant_id"`
	TotalBytes   int64  `json:"total_bytes"`
	ObjectCount  int64  `json:"object_count"`
	HotBytes     int64  `json:"hot_bytes"`
	WarmBytes    int64  `json:"warm_bytes"`
	ColdBytes    int64  `json:"cold_bytes"`
	ArchiveBytes int64  `json:"archive_bytes"`
}

type objectStorageAdminGetStorageStatsReply struct {
	TotalBytes      int64                             `json:"total_bytes"`
	TotalObjects    int64                             `json:"total_objects"`
	TotalBackends   int32                             `json:"total_backends"`
	HealthyBackends int32                             `json:"healthy_backends"`
	BackendStats    []*objectStorageAdminBackendReply `json:"backend_stats"`
	TenantStats     []*objectStorageAdminTenantReply  `json:"tenant_stats"`
	CalculatedAt    int64                             `json:"calculated_at"`
}

func (r *objectStorageAdminGetStorageStatsReply) toSDK() *osadmin.GetStorageStatsResponse {
	out := &osadmin.GetStorageStatsResponse{
		TotalBytes:      r.TotalBytes,
		TotalObjects:    r.TotalObjects,
		TotalBackends:   r.TotalBackends,
		HealthyBackends: r.HealthyBackends,
		CalculatedAt:    r.CalculatedAt,
	}
	// An empty array stays an empty array; a field the server left out stays nil.
	if r.BackendStats != nil {
		out.BackendStats = make([]*osadmin.BackendInfo, 0, len(r.BackendStats))
	}
	if r.TenantStats != nil {
		out.TenantStats = make([]*osadmin.TenantUsage, 0, len(r.TenantStats))
	}
	for _, b := range r.BackendStats {
		if b == nil {
			continue
		}
		out.BackendStats = append(out.BackendStats, &osadmin.BackendInfo{
			Name:        b.Name,
			Type:        osadminconv.ParseBackendType(b.Type),
			Enabled:     b.Enabled,
			Tier:        osadminconv.ParseStorageTier(b.Tier),
			Region:      b.Region,
			UsedBytes:   b.TotalSize,
			ObjectCount: b.ObjectCount,
			Healthy:     b.Health != nil && b.Health.Healthy,
		})
	}
	for _, t := range r.TenantStats {
		if t == nil {
			continue
		}
		out.TenantStats = append(out.TenantStats, &osadmin.TenantUsage{
			TenantID:     t.TenantID,
			TotalBytes:   t.TotalBytes,
			ObjectCount:  t.ObjectCount,
			HotBytes:     t.HotBytes,
			WarmBytes:    t.WarmBytes,
			ColdBytes:    t.ColdBytes,
			ArchiveBytes: t.ArchiveBytes,
		})
	}
	return out
}

type objectStorageAdminRunGarbageCollectionReply struct {
	OperationID string `json:"operation_id"`
	StartedAt   int64  `json:"started_at"`
}

type objectStorageAdminGetGarbageCollectionProgressReply struct {
	OperationID     string  `json:"operation_id"`
	Status          string  `json:"status"`
	ObjectsScanned  int64   `json:"objects_scanned"`
	ObjectsDeleted  int64   `json:"objects_deleted"`
	BytesReclaimed  int64   `json:"bytes_reclaimed"`
	PercentComplete float64 `json:"percent_complete"`
	Error           string  `json:"error"`
	CompletedAt     int64   `json:"completed_at"`
}

type objectStorageAdminRepairObjectReply struct {
	Key               string   `json:"key"`
	Success           bool     `json:"success"`
	RepairedLocations []string `json:"repaired_locations"`
	Error             string   `json:"error"`
}

type objectStorageAdminCompactBackendReply struct {
	Name        string `json:"name"`
	OperationID string `json:"operation_id"`
	StartedAt   int64  `json:"started_at"`
}

func isObjectStorageAdminService(service string) bool {
	return trimRESTServicePrefix(service) == "ObjectStorageAdmin"
}

// objectStorageAdminRequestHandlers routes each ObjectStorageAdmin verb to
// the route pkg/api/rest registers for it.
var objectStorageAdminRequestHandlers = map[string]func(*Transport, context.Context, interface{}) (interface{}, error){
	"CreateBackend":                handleObjectStorageAdminCreateBackend,
	"UpdateBackend":                handleObjectStorageAdminUpdateBackend,
	"DeleteBackend":                handleObjectStorageAdminDeleteBackend,
	"SetBackendStatus":             handleObjectStorageAdminSetBackendStatus,
	"GetStorageStats":              handleObjectStorageAdminGetStorageStats,
	"RunGarbageCollection":         handleObjectStorageAdminRunGarbageCollection,
	"GetGarbageCollectionProgress": handleObjectStorageAdminGetGarbageCollectionProgress,
	"RepairObject":                 handleObjectStorageAdminRepairObject,
	"CompactBackend":               handleObjectStorageAdminCompactBackend,
}

func (t *Transport) handleObjectStorageAdminRequest(ctx context.Context, method string, req interface{}) (interface{}, error) {
	handler, ok := objectStorageAdminRequestHandlers[method]
	if !ok {
		return nil, errors.New(errors.CodeUnimplemented, "rest.objectstorageadmin."+method,
			"ObjectStorageAdmin method is not served by the REST API")
	}
	return handler(t, ctx, req)
}

func objectStorageAdminInvalidRequest(method string) error {
	return errors.NewInvalidInput("rest.objectstorageadmin."+method, "request is required")
}

func objectStorageAdminBackendPath(name string) string {
	return objectStorageAdminBackendsPath + "/" + url.PathEscape(name)
}

func handleObjectStorageAdminCreateBackend(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.CreateBackendRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("CreateBackend")
	}
	body := struct {
		Name    string            `json:"name"`
		Type    string            `json:"type"`
		Tier    string            `json:"tier"`
		Config  map[string]string `json:"config,omitempty"`
		Enabled bool              `json:"enabled"`
	}{r.Name, osadminconv.BackendTypeName(r.Type), osadminconv.StorageTierName(r.Tier), r.Config, r.Enabled}
	var resp objectStorageAdminCreateBackendReply
	if err := t.doJSONRequest(ctx, http.MethodPost, objectStorageAdminBackendsPath, body, &resp); err != nil {
		return nil, err
	}
	return &osadmin.CreateBackendResponse{Name: resp.Name, CreatedAt: resp.CreatedAt}, nil
}

func handleObjectStorageAdminUpdateBackend(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.UpdateBackendRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("UpdateBackend")
	}
	body := struct {
		Config map[string]string `json:"config,omitempty"`
		Tier   string            `json:"tier,omitempty"`
	}{r.Config, osadminconv.StorageTierName(r.Tier)}
	var resp objectStorageAdminUpdateBackendReply
	if err := t.doJSONRequest(ctx, http.MethodPut, objectStorageAdminBackendPath(r.Name), body, &resp); err != nil {
		return nil, err
	}
	return &osadmin.UpdateBackendResponse{Name: resp.Name, UpdatedAt: resp.UpdatedAt}, nil
}

func handleObjectStorageAdminDeleteBackend(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.DeleteBackendRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("DeleteBackend")
	}
	endpoint := objectStorageAdminBackendPath(r.Name)
	q := url.Values{}
	if r.MigrateTo != "" {
		q.Set("migrate_to", r.MigrateTo)
	}
	if r.Force {
		q.Set("force", "true")
	}
	if encoded := q.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	var resp objectStorageAdminDeleteBackendReply
	if err := t.doJSONRequest(ctx, http.MethodDelete, endpoint, nil, &resp); err != nil {
		return nil, err
	}
	return &osadmin.DeleteBackendResponse{Name: resp.Name, Deleted: resp.Deleted, MigratedObjects: resp.MigratedObjects}, nil
}

func handleObjectStorageAdminSetBackendStatus(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.SetBackendStatusRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("SetBackendStatus")
	}
	body := struct {
		Enabled bool `json:"enabled"`
	}{r.Enabled}
	var resp objectStorageAdminSetBackendStatusReply
	if err := t.doJSONRequest(ctx, http.MethodPut, objectStorageAdminBackendPath(r.Name)+"/status", body, &resp); err != nil {
		return nil, err
	}
	return &osadmin.SetBackendStatusResponse{Name: resp.Name, Enabled: resp.Enabled, UpdatedAt: resp.UpdatedAt}, nil
}

func handleObjectStorageAdminGetStorageStats(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.GetStorageStatsRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("GetStorageStats")
	}
	endpoint := objectStorageAdminStoragePath + "/stats"
	q := url.Values{}
	if r.IncludeBackends {
		q.Set("backends", "true")
	}
	if r.IncludeTenants {
		q.Set("tenants", "true")
	}
	if encoded := q.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	var resp objectStorageAdminGetStorageStatsReply
	if err := t.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}
	return resp.toSDK(), nil
}

func handleObjectStorageAdminRunGarbageCollection(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.RunGarbageCollectionRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("RunGarbageCollection")
	}
	body := struct {
		Backends   []string `json:"backends,omitempty"`
		DryRun     bool     `json:"dry_run,omitempty"`
		Aggressive bool     `json:"aggressive,omitempty"`
	}{r.Backends, r.DryRun, r.Aggressive}
	var resp objectStorageAdminRunGarbageCollectionReply
	if err := t.doJSONRequest(ctx, http.MethodPost, objectStorageAdminStoragePath+"/gc", body, &resp); err != nil {
		return nil, err
	}
	return &osadmin.RunGarbageCollectionResponse{OperationID: resp.OperationID, StartedAt: resp.StartedAt}, nil
}

func handleObjectStorageAdminGetGarbageCollectionProgress(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.GetGarbageCollectionProgressRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("GetGarbageCollectionProgress")
	}
	endpoint := objectStorageAdminStoragePath + "/gc/progress?" + url.Values{"operation_id": {r.OperationID}}.Encode()
	var resp objectStorageAdminGetGarbageCollectionProgressReply
	if err := t.doJSONRequest(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
		return nil, err
	}
	return &osadmin.GetGarbageCollectionProgressResponse{
		OperationID:     resp.OperationID,
		Status:          osadmin.GarbageCollectionStatus(resp.Status),
		ObjectsScanned:  resp.ObjectsScanned,
		ObjectsDeleted:  resp.ObjectsDeleted,
		BytesReclaimed:  resp.BytesReclaimed,
		PercentComplete: resp.PercentComplete,
		Error:           resp.Error,
		CompletedAt:     resp.CompletedAt,
	}, nil
}

func handleObjectStorageAdminRepairObject(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.RepairObjectRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("RepairObject")
	}
	body := struct {
		Key            string `json:"key"`
		SourceLocation string `json:"source_location,omitempty"`
		TimeoutMs      int64  `json:"timeout_ms,omitempty"`
	}{r.Key, r.SourceLocation, r.TimeoutMs}
	var resp objectStorageAdminRepairObjectReply
	if err := t.doJSONRequest(ctx, http.MethodPost, "/api/v1/admin/objects/repair", body, &resp); err != nil {
		return nil, err
	}
	return &osadmin.RepairObjectResponse{Key: resp.Key, Success: resp.Success, RepairedLocations: resp.RepairedLocations, Error: resp.Error}, nil
}

func handleObjectStorageAdminCompactBackend(t *Transport, ctx context.Context, req interface{}) (interface{}, error) {
	r, ok := req.(*osadmin.CompactBackendRequest)
	if !ok || r == nil {
		return nil, objectStorageAdminInvalidRequest("CompactBackend")
	}
	body := struct {
		Aggressive bool `json:"aggressive,omitempty"`
	}{r.Aggressive}
	var resp objectStorageAdminCompactBackendReply
	if err := t.doJSONRequest(ctx, http.MethodPost, objectStorageAdminBackendPath(r.Name)+"/compact", body, &resp); err != nil {
		return nil, err
	}
	return &osadmin.CompactBackendResponse{Name: resp.Name, OperationID: resp.OperationID, StartedAt: resp.StartedAt}, nil
}
