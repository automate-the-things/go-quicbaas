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

// Package publicsurface is the one table of go-quicbaas's public surfaces and
// extension contracts (SPEC row public-surface-stability, #3527). The gate
// (`make verify-public-surface`, scripts/verifypublicsurface), the discovery
// verb and the docs read this table; there is no second, hand-kept list. A row
// that adds a surface or a contract adds its entry here.
//
// Every surface carries its version and at least one guard: a check that fails
// the build on an incompatible change. Every contract carries its version, its
// level and the guards the plugin rows add. The gate runs each guard and fails the build
// when one fails, is skipped or does not run; a contract with no guard is
// reported until FreezeRelease is set and fails the build from then on.
//
// Until FreezeRelease is set any surface may change with no compatibility or
// migration code: a deliberate change regenerates its golden or snapshot in its
// own commit. From the freeze no removal or incompatible change is made within
// a major version.
//
// Surfaces not listed yet, each listed with the guard that is added for it:
// sdk/go (the exported-API diff, slice 2 of #3527), the native descriptor and
// the iac-contract read-back (slice 4 of #3527, after rows native-descriptor
// and iac-contract, #3524), the OpenAPI document (row openapi-generated,
// #3551), the CRI, which tracks upstream (row kubernetes-cri, #3543), policy
// documents, and the configuration keys, permission names, error codes, audit
// record names and metric names (slice 7 of #3527). A surface is not listed
// without a guard: the gate would have nothing to run for it.
//
// Of the REST payloads only those of the barrier, ceremony and bootstrap routes
// have a guard; every other REST payload has none yet.
package publicsurface

import "slices"

// FreezeRelease is the platform release that froze the public surfaces (the
// production release of version 1). It is empty until the freeze.
const FreezeRelease = ""

// Guard is one check that fails the build on an incompatible change. It is
// either a Makefile target (Make, with Vars) or a set of Go tests (Package,
// Tags, Tests), never both.
type Guard struct {
	// Name is how the gate reports the guard.
	Name string
	// Make is the Makefile target the guard runs; it exits non-zero on an
	// incompatible change and when it cannot check.
	Make string
	// Vars are the make variable assignments the target runs with, as
	// NAME=value.
	Vars []string
	// Package is the Go package, as a ./-relative path, the tests live in.
	Package string
	// Tags are the build tags the tests need, comma-separated.
	Tags string
	// Tests are the top-level test functions that must each pass: one that
	// fails, is skipped or does not run fails the guard.
	Tests []string
}

// Surface is one public surface: a thing a client, operator or plugin builds
// against.
type Surface struct {
	// Name identifies the surface.
	Name string
	// Description says what the surface is.
	Description string
	// Version is the major version the surface is served and promised at:
	// the version a client names (/api/v1, quicbaas.*.v1), or for a surface
	// that names none, the platform major the freeze promises it at.
	Version string
	// Guards fail the build on an incompatible change to the surface.
	Guards []Guard
}

// Level is how far a plugin may rely on an extension contract.
type Level string

// LevelStable is a contract that gets no removal or incompatible change within
// its major version from the freeze on. At version 1 every contract is stable.
const LevelStable Level = "stable"

// Contract is one extension contract: what a plugin is written against.
type Contract struct {
	// Name identifies the contract.
	Name string
	// Description says what the contract covers.
	Description string
	// Version is the major version the contract is promised at.
	Version string
	// Level is how far a plugin may rely on the contract; the gate fails on a
	// contract without one.
	Level Level
	// Guards check the contract; the plugin rows add them.
	Guards []Guard
}

// surfaces is the table Surfaces returns a copy of.
var surfaces = []Surface{
	{
		Name:        "rest-routes",
		Description: "the REST route table, its route permissions and the payloads of the barrier, ceremony and bootstrap routes",
		Version:     "v1",
		Guards: []Guard{
			{
				Name:    "route goldens of the build without RAG (route_surface.golden, route_permissions.golden)",
				Package: "./pkg/api/rest",
				Tags:    "rest",
				Tests:   []string{"TestRouteSurfaceParity", "TestRoutes_FrozenPermissionsGolden"},
			},
			{
				Name:    "route goldens of the build with RAG (the same and route_surface_rag.golden, route_permissions_rag.golden)",
				Package: "./pkg/api/rest",
				Tags:    "rest,rag",
				Tests:   []string{"TestRouteSurfaceParity", "TestRoutes_FrozenPermissionsGolden"},
			},
			{Name: "barrier, ceremony and bootstrap payloads against the TypeScript SDK (scripts/verifyapishapes)", Make: "verify-api-shapes"},
		},
	},
	{
		Name:        "grpc-protos",
		Description: "the gRPC protos under api/proto",
		Version:     "v1",
		Guards: []Guard{
			{Name: "proto breaking-change check (buf)", Make: "proto-breaking"},
		},
	},
	{
		Name:        "cli",
		Description: "the quicbaas CLI's commands, flags and output formats",
		Version:     "v1",
		Guards: []Guard{
			{Name: "init flag set against xkmsctl (scripts/verifycliflags)", Make: "verify-cli-flags", Vars: []string{"STRICT=1"}},
		},
	},
}

// contracts is the table Contracts returns a copy of.
var contracts = []Contract{
	{Name: "plugin-namespace-rules", Description: "the plugin namespace rules", Version: "v1", Level: LevelStable},
	{Name: "unit-runtime", Description: "the unit runtime contract", Version: "v1", Level: LevelStable},
	{Name: "change-feed-semantics", Description: "the change-feed semantics", Version: "v1", Level: LevelStable},
	{Name: "manifest-permission-vocabulary", Description: "the permission vocabulary a manifest requests", Version: "v1", Level: LevelStable},
	{Name: "plugin-host-api", Description: "the host API a plugin calls (sdk/go)", Version: "v1", Level: LevelStable},
	{Name: "plugin-manifest-schema", Description: "the plugin manifest schema", Version: "v1", Level: LevelStable},
	{Name: "extension-host-protocol", Description: "the extension host protocol", Version: "v1", Level: LevelStable},
	{Name: "call-context", Description: "the call context of the extension host protocol", Version: "v1", Level: LevelStable},
	{Name: "kind-registration", Description: "kind registration", Version: "v1", Level: LevelStable},
	{Name: "package-format", Description: "the package format", Version: "v1", Level: LevelStable},
	{Name: "signature-chain", Description: "the package signature chain", Version: "v1", Level: LevelStable},
	{Name: "grant-record", Description: "the record of the permissions a plugin is granted", Version: "v1", Level: LevelStable},
	{Name: "admission-policy-kind", Description: "the admission policy kind", Version: "v1", Level: LevelStable},
	{Name: "grant-policy-kind", Description: "the grant policy kind", Version: "v1", Level: LevelStable},
	{Name: "provider-contracts", Description: "the provider contracts", Version: "v1", Level: LevelStable},
	{Name: "mcp-tool-records", Description: "the MCP tool records", Version: "v1", Level: LevelStable},
	{Name: "command-table-records", Description: "the command-table records", Version: "v1", Level: LevelStable},
	{Name: "catalog-records", Description: "the catalog records", Version: "v1", Level: LevelStable},
}

// Surfaces returns the public surfaces. The slice and its entries are the
// caller's: changing them does not change the table.
func Surfaces() []Surface {
	out := make([]Surface, len(surfaces))
	for i, s := range surfaces {
		s.Guards = cloneGuards(s.Guards)
		out[i] = s
	}
	return out
}

// Contracts returns the extension contracts. The slice and its entries are the
// caller's: changing them does not change the table.
func Contracts() []Contract {
	out := make([]Contract, len(contracts))
	for i, c := range contracts {
		c.Guards = cloneGuards(c.Guards)
		out[i] = c
	}
	return out
}

func cloneGuards(in []Guard) []Guard {
	if in == nil {
		return nil
	}
	out := make([]Guard, len(in))
	for i, g := range in {
		g.Vars = slices.Clone(g.Vars)
		g.Tests = slices.Clone(g.Tests)
		out[i] = g
	}
	return out
}
