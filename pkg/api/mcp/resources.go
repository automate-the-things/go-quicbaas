//go:build mcp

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
	"net/url"
	"strings"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

const (
	// resourceScheme is the scheme every platform resource address starts with.
	resourceScheme = "quicbaas://"

	// resourceMIMEType is the media type of every resource: a tool's result
	// is a JSON document.
	resourceMIMEType = "application/json"
)

// resourceEntry is one row of the resource table. It names the tool that
// reads the object and carries no permission: that is the tool's, looked up
// when it is needed.
type resourceEntry struct {
	// address is the resource address. A path segment in braces is a
	// variable, passed to the tool as the argument of that name in arguments.
	address     string
	name        string
	description string
	tool        string
	// arguments maps an address variable to the tool argument it fills.
	arguments map[string]string
	// view makes the resource from the tool's result. When it is nil the
	// resource is the result itself.
	view resourceView
}

// resourceView makes a resource from the result of its entry's tool. It may
// call a further tool on s only when that tool is public, because the caller
// is authorized for the entry's tool alone.
type resourceView func(ctx context.Context, s *Server, result interface{}) (interface{}, error)

// resourceTable holds the addresses a client can read. The tools named here
// scope themselves to the caller's tenant, so no entry names a tenant.
var resourceTable = []resourceEntry{
	{
		address:     "quicbaas://cluster/status",
		name:        "Cluster status",
		description: "The status of the cluster, with its nodes and shards",
		tool:        "quicbaas_cluster_status",
	},
	{
		address:     "quicbaas://cluster/nodes",
		name:        "Cluster nodes",
		description: "The nodes of the cluster status",
		tool:        "quicbaas_cluster_status",
		view:        clusterStatusPart("nodes"),
	},
	{
		address:     "quicbaas://cluster/shards",
		name:        "Cluster shards",
		description: "The shards of the cluster status",
		tool:        "quicbaas_cluster_status",
		view:        clusterStatusPart("shards"),
	},
	{
		address:     "quicbaas://metrics/summary",
		name:        "Metrics summary",
		description: "The counters of the cache and the health of the node",
		tool:        "quicbaas_cache_stats",
		view:        metricsSummary,
	},
	{
		address:     "quicbaas://cache/stats",
		name:        "Cache statistics",
		description: "The hit rate, size and evictions of the cache",
		tool:        "quicbaas_cache_stats",
	},
	{
		address:     "quicbaas://health",
		name:        "Health",
		description: "The health of the node",
		tool:        "qrdb_health",
	},
	{
		address:     "quicbaas://backups",
		name:        "Backups",
		description: "The backups that can be restored",
		tool:        "quicbaas_backup_list",
	},
	{
		address:     "quicbaas://users",
		name:        "Users",
		description: "The users of the caller's tenant",
		tool:        "quicbaas_iam_user_list",
	},
	{
		address:     "quicbaas://roles",
		name:        "Roles",
		description: "The roles of the caller's tenant",
		tool:        "quicbaas_iam_role_list",
	},
	{
		address:     "quicbaas://entities/{type}",
		name:        "Entities of a type",
		description: "The first page of the caller's entities of one type",
		tool:        kvEntityToolPrefix + "list",
		arguments:   map[string]string{"type": "entityType"},
	},
	{
		address:     "quicbaas://entities/{type}/{id}",
		name:        "Entity",
		description: "One entity of the caller, by type and decimal id",
		tool:        kvEntityToolPrefix + "get",
		arguments:   map[string]string{"type": "entityType", "id": "id"},
	},
}

// ResourceSpec describes one readable resource for the server that serves it:
// what a client is shown, and the permission that server must require before
// it calls ReadResource.
type ResourceSpec struct {
	// Address is the resource address, or the address template when Template
	// is set.
	Address string
	// Template reports whether Address has variables, written {name}.
	Template bool
	// Name is the resource's short title.
	Name string
	// Description says what the resource holds.
	Description string
	// MIMEType is the media type of what a read returns.
	MIMEType string
	// Tool is the registry name of the tool that reads the same object.
	Tool string
	// Resource and Action are the tool's permission; both are empty when
	// Public is set.
	Resource string
	Action   string
	// Public marks a resource whose tool needs no authentication.
	Public bool
}

// ResourceContent is what a read of one resource returns.
type ResourceContent struct {
	// Address is the address that was read.
	Address string
	// MIMEType is the media type of Result once it is encoded.
	MIMEType string
	// Result is the tool's result, or the entry's view of it.
	Result interface{}
}

// ResourceNotFoundError reports an address that is not in the resource table.
// It carries no detail, so every such address answers alike and nothing is
// said about whether an object exists. Test for it with
// errors.Is(err, ResourceNotFoundError{}).
type ResourceNotFoundError struct{}

// Error implements the error interface.
func (ResourceNotFoundError) Error() string { return "mcp: resource not found" }

// ErrorCode implements ClassifiedError.
func (ResourceNotFoundError) ErrorCode() qberrors.ErrorCode { return qberrors.ErrNotFound }

// resourcePermissionError reports a table entry whose tool is neither public
// nor in the permission tables. Such a resource must not be served.
type resourcePermissionError struct {
	address string
	tool    string
}

// Error implements the error interface.
func (e *resourcePermissionError) Error() string {
	return "mcp: resource " + e.address + ": tool " + e.tool + " has no permission entry"
}

// resourcePartError reports a tool result without the part a resource shows.
type resourcePartError struct {
	part string
}

// Error implements the error interface.
func (e *resourcePartError) Error() string {
	return "mcp: tool result has no part " + e.part
}

// clusterStatusPart gives the view that keeps one list of the cluster status.
// A list the service left unset is empty, and a result without it is an error.
func clusterStatusPart(part string) resourceView {
	return func(_ context.Context, _ *Server, result interface{}) (interface{}, error) {
		status, ok := result.(map[string]interface{})
		if !ok {
			return nil, &resourcePartError{part: part}
		}
		list, ok := status[part]
		if !ok {
			return nil, &resourcePartError{part: part}
		}
		if list == nil {
			list = []interface{}{}
		}
		return map[string]interface{}{part: list}, nil
	}
}

// metricsSummary adds the health of the node to the cache statistics. The
// health tool is public, so the permission of the statistics is enough.
func metricsSummary(ctx context.Context, s *Server, cacheStats interface{}) (interface{}, error) {
	health, err := s.InvokeTool(ctx, "qrdb_health", nil)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"cache": cacheStats, "health": health}, nil
}

// ModuleResources lists the readable resources in table order, each with the
// permission its tool has now. A tool without a permission entry is an error,
// so a resource is never listed as open by omission.
func ModuleResources() ([]ResourceSpec, error) {
	return resourceSpecs(resourceTable)
}

// resourceSpecs resolves the permission of each entry from its tool.
func resourceSpecs(entries []resourceEntry) ([]ResourceSpec, error) {
	specs := make([]ResourceSpec, 0, len(entries))
	for _, entry := range entries {
		spec := ResourceSpec{
			Address:     entry.address,
			Template:    len(entry.arguments) > 0,
			Name:        entry.name,
			Description: entry.description,
			MIMEType:    resourceMIMEType,
			Tool:        entry.tool,
			Public:      IsPublicTool(entry.tool),
		}
		if !spec.Public {
			resource, action, ok := getToolQRDBPermission(entry.tool)
			if !ok {
				return nil, &resourcePermissionError{address: entry.address, tool: entry.tool}
			}
			spec.Resource, spec.Action = resource, action
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

// ReadResource reads the resource at address by calling the tool that returns
// the same object, with the caller's context: the tenant, the identity and the
// audit record are the tool's. An address outside the table is a
// ResourceNotFoundError; any other error is the tool's own.
//
// It makes no authorization decision. The server that serves the resources
// must authorize the caller for the permission ModuleResources gives before it
// calls this.
func (s *Server) ReadResource(ctx context.Context, address string) (*ResourceContent, error) {
	for _, entry := range resourceTable {
		args, ok := entry.match(address)
		if !ok {
			continue
		}
		result, err := s.InvokeTool(ctx, entry.tool, args)
		if err != nil {
			return nil, err
		}
		if entry.view != nil {
			if result, err = entry.view(ctx, s, result); err != nil {
				return nil, err
			}
		}
		return &ResourceContent{Address: address, MIMEType: resourceMIMEType, Result: result}, nil
	}
	return nil, ResourceNotFoundError{}
}

// match reports whether address is the entry's address, and returns the tool
// arguments its variables fill. The address is split before it is decoded, so
// an encoded slash never makes a further segment.
func (e resourceEntry) match(address string) (map[string]interface{}, bool) {
	path, ok := strings.CutPrefix(address, resourceScheme)
	if !ok || strings.ContainsAny(path, "?#") {
		return nil, false
	}
	want := strings.Split(strings.TrimPrefix(e.address, resourceScheme), "/")
	got := strings.Split(path, "/")
	if len(got) != len(want) {
		return nil, false
	}
	args := make(map[string]interface{}, len(e.arguments))
	for i, segment := range want {
		argument, variable := e.arguments[strings.Trim(segment, "{}")]
		if !variable {
			if got[i] != segment {
				return nil, false
			}
			continue
		}
		value, err := url.PathUnescape(got[i])
		if err != nil || value == "" || strings.Contains(value, "/") {
			return nil, false
		}
		args[argument] = value
	}
	return args, true
}
