package server

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qrdbsdkserver "github.com/jeremyhahn/go-qrdb/sdk/go/server"
)

// permutations returns every ordering of mods.
func permutations(mods []qrdbsdkserver.ServiceModule) [][]qrdbsdkserver.ServiceModule {
	if len(mods) <= 1 {
		return [][]qrdbsdkserver.ServiceModule{append([]qrdbsdkserver.ServiceModule(nil), mods...)}
	}
	var out [][]qrdbsdkserver.ServiceModule
	for i := range mods {
		rest := make([]qrdbsdkserver.ServiceModule, 0, len(mods)-1)
		rest = append(rest, mods[:i]...)
		rest = append(rest, mods[i+1:]...)
		for _, p := range permutations(rest) {
			out = append(out, append([]qrdbsdkserver.ServiceModule{mods[i]}, p...))
		}
	}
	return out
}

// guardOutcome runs the route guard over every ordering of mounted and hosts
// and requires one and the same outcome from all of them.
func guardOutcome(t *testing.T, mounted, hosts []qrdbsdkserver.ServiceModule) error {
	t.Helper()
	var first error
	for i, m := range permutations(mounted) {
		for j, h := range permutations(hosts) {
			err := assertNoHostModuleRouteConflicts(m, h)
			if i == 0 && j == 0 {
				first = err
				continue
			}
			require.Equal(t, first, err,
				"the guard's outcome must not depend on registration order (mounted %d, hosts %d)", i, j)
		}
	}
	return first
}

// Two host modules contesting a route: every declaration order names the
// same owner and the same offender, by the stated precedence (the module whose
// name sorts first owns the route).
func TestAssertNoHostModuleRouteConflicts_HostConflictIsOrderIndependent(t *testing.T) {
	err := guardOutcome(t, nil, []qrdbsdkserver.ServiceModule{
		newHostTestModule("platform", "/api/v1/shared"),
		newHostTestModule("fleet", "/api/v1/shared"),
		newHostTestModule("attest", "/api/v1/attest"),
	})

	var conflict *HostModuleRouteConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, "fleet", conflict.Owner)
	assert.Equal(t, "platform", conflict.Module)
}

// Several host faults at once: which one is reported does not depend on the
// order the hosts were declared in.
func TestAssertNoHostModuleRouteConflicts_FirstFaultIsOrderIndependent(t *testing.T) {
	err := guardOutcome(t, nil, []qrdbsdkserver.ServiceModule{
		&hostTestModule{name: "zeta", routes: []hostTestRoute{{method: http.MethodGet, pattern: "/kv/range"}}},
		newHostTestModule("platform", "/api/v1/shared"),
		newHostTestModule("fleet", "/api/v1/shared"),
		&bypassModule{name: "beta", routes: []hostTestRoute{{method: http.MethodGet, pattern: "/api/v1/beta"}}},
	})

	var bypass *HostModuleUnregisteredRouteError
	require.ErrorAs(t, err, &bypass, "the fault of the module first in precedence is reported")
	assert.Equal(t, "beta", bypass.Module)
}

// A host route overlapping a route two mounted modules both hold is reported
// against the same incumbent whichever order the mounted modules came in.
func TestAssertNoHostModuleRouteConflicts_MountedOwnerIsOrderIndependent(t *testing.T) {
	err := guardOutcome(t,
		[]qrdbsdkserver.ServiceModule{
			newHostTestModule("xkms-like", "/api/v1/tenants"),
			newHostTestModule("quicbaas-like", "/api/v1/tenants"),
		},
		[]qrdbsdkserver.ServiceModule{
			newHostTestModule("platform", "/api/v1/tenants"),
			newHostTestModule("fleet", "/api/v1/fleet"),
		})

	var conflict *HostModuleRouteConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, "quicbaas-like", conflict.Owner)
	assert.Equal(t, "platform", conflict.Module)
}

// TestAssertNoHostModuleRouteConflicts_FoldedMountedRouteKeepsFirstOwner:
// chi folds GET /devices/{name} onto GET /devices/{id} and keeps the later
// spelling; the shape still belongs to the module first in claim precedence.
func TestAssertNoHostModuleRouteConflicts_FoldedMountedRouteKeepsFirstOwner(t *testing.T) {
	err := guardOutcome(t,
		[]qrdbsdkserver.ServiceModule{
			&hostTestModule{name: "a", routes: []hostTestRoute{{method: http.MethodGet, pattern: "/devices/{id}"}}},
			&hostTestModule{name: "b", routes: []hostTestRoute{{method: http.MethodGet, pattern: "/devices/{name}"}}},
		},
		[]qrdbsdkserver.ServiceModule{
			&hostTestModule{name: "h", routes: []hostTestRoute{{method: http.MethodGet, pattern: "/devices/{x}"}}},
		})

	var conflict *HostModuleRouteConflictError
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, "a", conflict.Owner)
	assert.Equal(t, "h", conflict.Module)
}

// TestAssertNoHostModuleRouteConflicts_BypassMethodsAreOrderIndependent
// checks that a host module putting two methods directly on one path is
// refused naming the method that sorts first, whatever order chi.Walk
// reports them in.
func TestAssertNoHostModuleRouteConflicts_BypassMethodsAreOrderIndependent(t *testing.T) {
	hosts := []qrdbsdkserver.ServiceModule{
		&bypassModule{name: "h", routes: []hostTestRoute{
			{method: http.MethodPost, pattern: "/api/v1/h/items"},
			{method: http.MethodGet, pattern: "/api/v1/h/items"},
		}},
	}
	for i := 0; i < 50; i++ {
		var bypass *HostModuleUnregisteredRouteError
		require.ErrorAs(t, assertNoHostModuleRouteConflicts(nil, hosts), &bypass)
		require.Equal(t, http.MethodGet, bypass.Method, "run %d", i)
		require.Equal(t, "/api/v1/h/items", bypass.Pattern, "run %d", i)
	}

	var bypass *HostModuleUnregisteredRouteError
	require.ErrorAs(t, guardOutcome(t, nil, hosts), &bypass)
	assert.Equal(t, "h", bypass.Module)
	assert.Equal(t, http.MethodGet, bypass.Method)
}

// Modules that do not overlap compose cleanly in every order.
func TestAssertNoHostModuleRouteConflicts_DisjointIsOrderIndependent(t *testing.T) {
	err := guardOutcome(t,
		[]qrdbsdkserver.ServiceModule{
			newHostTestModule("quicbaas-like", "/api/v1/q"),
			newHostTestModule("xkms-like", "/api/v1/x"),
		},
		[]qrdbsdkserver.ServiceModule{
			newHostTestModule("platform", "/api/v1/platform"),
			newHostTestModule("fleet", "/api/v1/fleet"),
			newHostTestModule("attest", "/api/v1/attest"),
		})
	assert.NoError(t, err)
}
