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

package apimodule

import (
	"net/http"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"
)

// =============================================================================
// Route precedence between co-hosted ServiceModules
//
// QuicBaaS is the composer: it mounts BOTH its own ServiceModule and go-xkms's
// onto the SAME unified qrdb server (pkg/server/qrdb_node.go
// unifiedModuleServerOptions). Two modules cannot both claim a
// (method, pattern) pair — qrdb's registrar fails construction loudly on a
// duplicate — so where their route tables overlap, the composer must decide
// which module owns the path.
//
// /api/v1/barrier/* is such an overlap, and it is the one that produced
// go-quicbaas#405: the xkms module claimed it, its handler answered
// `503 {"error":"rest: barrier not configured"}` on a node whose barrier was
// configured AND unsealed, and quicbaas's own barrier routes — which delegate
// to the go-qrdb SDK BarrierClient that gRPC/unix/MCP/QUIC/embedded already
// serve — were excluded from the module surface to avoid the collision.
//
// go-xkms itself documents that surface as host-inert: its own
// pkg/api/rest/host.go NewHostServer states "Barrier, custodian, ceremony,
// SSH, and CA surfaces are xkmsd-only and stay disabled". Its route table
// registers them anyway (they use the unconditional `perm` helper rather than
// the enable-gated `permIf`), so the host has to drop them. This wrapper is
// how the composer does that, without reimplementing or forking anything.
// =============================================================================

// XKMSRouteExclusions are the HTTP routes the co-hosted go-xkms
// ServiceModule must NOT claim on a QuicBaaS-composed unified server. An entry
// ending in "/" excludes that whole subtree; any other entry excludes exactly
// that pattern.
//
// /api/v1/barrier/ is no longer excluded: go-xkms stopped registering its
// own barrier routes in a host composition, so quicbaas's canonical
// system-barrier surface (go-qrdb's barrier, go-quicbaas#405) has no
// co-hosted claimant left. TestRouteExcludingModule_XKMSBarrierCollisionIsReal
// pins that, so the exclusion comes back if go-xkms ever registers them again.
//
// /api/v1/cluster/status and /api/v1/backups/ are no longer excluded either:
// go-xkms stopped registering its cluster and node-backup routes in a host
// composition, so quicbaas's handlers there have no co-hosted claimant.
//
// /api/v1/attestation/ is the composed node's attestation surface, quicbaas's
// (pkg/api/rest handlers over the service layer: verify, appraise-quote,
// endorsements and reference values by name), which the quicbaas SDK and UI
// decode. go-xkms registers its own attestation admin table under the same
// prefix in a different wire shape (collection-level endorsements, reference
// values by entry, signing keys); two of its routes collide outright (GET
// /api/v1/attestation/endorsements and /reference-values), and a live qrdb
// registrar panics on them. The whole subtree stays quicbaas's so a client
// never lists through one module and writes through the other.
//
// /api/v1/tenants/ is the tenant control plane, which is quicbaas's over the
// embedded qrdb node (CLAUDE.md: "System admin provisions tenants minimally
// (control plane)"), per-tenant barrier included. go-xkms registers nine
// routes under it, every one enable-gated on tenant handlers that its host
// server never builds (they need a barrier registry, and the barrier surfaces
// are xkmsd-only), so on a composed node each one can only answer 501. Four
// of them name the tenant wildcard {tenantID} where quicbaas's name it
// {tenant_id}; the two spellings are different registrar keys, so neither
// the registrar's duplicate check nor the overlap test below saw a collision,
// and the router served xkms's 501 for GET /api/v1/tenants/{id}/barrier/status
// on a node whose tenant barrier answers normally everywhere else.
var XKMSRouteExclusions = []string{
	"/api/v1/attestation/",
	"/api/v1/tenants/",
}

// ModuleExtensionMissingError reports a co-hosted ServiceModule that does not
// implement an optional extension the wrapper must forward. The wrapper cannot
// forward what the module does not implement, and silently answering the
// extension itself would strip a real declaration (an MCP tool's permission, a
// public gRPC method, an authentication fallback) and fail closed at runtime in
// a way that looks like a policy decision. Construction fails loudly instead.
type ModuleExtensionMissingError struct {
	// Module is the wrapped module's Name().
	Module string

	// Extension names the qrdb SDK optional extension interface.
	Extension string
}

// Error describes the missing extension.
func (e *ModuleExtensionMissingError) Error() string {
	return "apimodule: co-hosted module " + e.Module + " does not implement " + e.Extension +
		"; route-precedence wrapping would drop its declarations"
}

// NilModuleError reports a nil module passed to NewRouteExcludingModule.
type NilModuleError struct{}

// Error describes the nil module.
func (e *NilModuleError) Error() string {
	return "apimodule: route-excluding wrapper requires a non-nil ServiceModule"
}

// EmptyRouteExclusionsError reports a wrapper built with no exclusions. A
// wrapper that excludes nothing is pure indirection that hides the composer's
// intent, so it is rejected rather than accepted as a no-op.
type EmptyRouteExclusionsError struct{}

// Error describes the empty exclusion set.
func (e *EmptyRouteExclusionsError) Error() string {
	return "apimodule: route-excluding wrapper requires at least one route exclusion"
}

// mcpToolPermissioner is the module's MCP tool permission table. go-qrdb
// grants no permission from it: it reads it only to refuse a module tool
// declared public that the table maps to a permission reaching data, so a
// wrapper forwards it to keep that refusal.
type mcpToolPermissioner interface {
	MCPToolPermissions() map[string]qrdbsdk.Permission
}

// routeExcludingModule wraps a co-hosted ServiceModule and drops its HTTP
// registrations matching the configured exclusions. Every other hook —
// gRPC, MCP, Start/Stop — and every optional qrdb SDK extension is forwarded
// verbatim, so the wrapper changes exactly one thing: which module owns the
// excluded HTTP paths.
type routeExcludingModule struct {
	qrdbsdkserver.ServiceModule

	exclusions []string

	toolPermissions mcpToolPermissioner
	authFallback    qrdbsdkserver.ModuleAuthFallback
	publicGRPC      qrdbsdkserver.ModuleGRPCPublicMethodLister
}

// Compile-time proof the wrapper carries the full co-hosted module contract:
// the base ServiceModule plus all three optional extensions the unified server
// type-asserts for.
var (
	_ qrdbsdkserver.ServiceModule                = (*routeExcludingModule)(nil)
	_ mcpToolPermissioner                        = (*routeExcludingModule)(nil)
	_ qrdbsdkserver.ModuleAuthFallback           = (*routeExcludingModule)(nil)
	_ qrdbsdkserver.ModuleGRPCPublicMethodLister = (*routeExcludingModule)(nil)
)

// NewRouteExcludingModule wraps mod so its RegisterHTTP registrations whose
// pattern matches any of exclusions are dropped, and returns the wrapper as a
// ServiceModule ready for qrdbsdkserver.WithModule.
//
// An exclusion ending in "/" is a subtree: it matches every pattern it is a
// literal prefix of, and also the collection path formed by trimming the
// trailing slash (so "/api/v1/barrier/" excludes "/api/v1/barrier" too). Any
// other exclusion matches exactly one pattern, so excluding
// "/api/v1/cluster/status" leaves "/api/v1/cluster/members" mounted.
//
// The wrapped module MUST implement all three optional qrdb SDK extensions
// (MCP tool permissions, authentication fallback, public gRPC methods);
// construction returns a ModuleExtensionMissingError otherwise, because the
// wrapper's static method set would otherwise answer for an extension the
// module never declared.
func NewRouteExcludingModule(mod qrdbsdkserver.ServiceModule, exclusions []string) (qrdbsdkserver.ServiceModule, error) {
	if mod == nil {
		return nil, &NilModuleError{}
	}
	if len(exclusions) == 0 {
		return nil, &EmptyRouteExclusionsError{}
	}

	toolPermissions, ok := mod.(mcpToolPermissioner)
	if !ok {
		return nil, &ModuleExtensionMissingError{Module: mod.Name(), Extension: "ModuleMCPToolPermissioner"}
	}
	authFallback, ok := mod.(qrdbsdkserver.ModuleAuthFallback)
	if !ok {
		return nil, &ModuleExtensionMissingError{Module: mod.Name(), Extension: "ModuleAuthFallback"}
	}
	publicGRPC, ok := mod.(qrdbsdkserver.ModuleGRPCPublicMethodLister)
	if !ok {
		return nil, &ModuleExtensionMissingError{Module: mod.Name(), Extension: "ModuleGRPCPublicMethodLister"}
	}

	return &routeExcludingModule{
		ServiceModule:   mod,
		exclusions:      append([]string(nil), exclusions...),
		toolPermissions: toolPermissions,
		authFallback:    authFallback,
		publicGRPC:      publicGRPC,
	}, nil
}

// RegisterHTTP forwards the wrapped module's registrations through a
// substitute registrar that drops the excluded patterns. The substitute shares
// the host's live chi.Router, so a module registering straight on the router
// (bypassing Handle/HandlePublic/HandleOptional) is unaffected — qrdb's own default-deny
// startup assertion is what catches those.
func (m *routeExcludingModule) RegisterHTTP(r *qrdbsdkserver.ModuleHTTPRegistrar) {
	if r == nil {
		return
	}
	filtered := qrdbsdkserver.NewModuleHTTPRegistrar(
		r.Router,
		func(method, pattern string, perm qrdbsdk.Permission, h http.HandlerFunc) {
			if m.excluded(pattern) {
				return
			}
			r.Handle(method, pattern, perm, h)
		},
		func(method, pattern string, h http.HandlerFunc) {
			if m.excluded(pattern) {
				return
			}
			r.HandlePublic(method, pattern, h)
		},
		func(method, pattern string, h http.HandlerFunc) {
			if m.excluded(pattern) {
				return
			}
			r.HandleOptional(method, pattern, h)
		},
	)
	m.ServiceModule.RegisterHTTP(filtered)
}

// MCPToolPermissions forwards the wrapped module's tool permission
// declarations unchanged.
func (m *routeExcludingModule) MCPToolPermissions() map[string]qrdbsdk.Permission {
	return m.toolPermissions.MCPToolPermissions()
}

// AuthenticateHTTP forwards the wrapped module's authentication fallback
// unchanged.
func (m *routeExcludingModule) AuthenticateHTTP(r *http.Request) (*qrdbsdk.Identity, error) {
	return m.authFallback.AuthenticateHTTP(r)
}

// PublicGRPCMethods forwards the wrapped module's public gRPC method
// declarations unchanged.
func (m *routeExcludingModule) PublicGRPCMethods() []string {
	return m.publicGRPC.PublicGRPCMethods()
}

// excluded reports whether pattern matches one of the wrapper's exclusions:
// a subtree exclusion (trailing "/") by prefix or as its collection path, any
// other exclusion exactly.
func (m *routeExcludingModule) excluded(pattern string) bool {
	for _, exclusion := range m.exclusions {
		if pattern == strings.TrimSuffix(exclusion, "/") {
			return true
		}
		if strings.HasSuffix(exclusion, "/") && strings.HasPrefix(pattern, exclusion) {
			return true
		}
	}
	return false
}
