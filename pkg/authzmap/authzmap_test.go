package authzmap

import (
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/permission"
)

// qrdbResources are the qrdb vocabulary resources the table may name without
// a QuicBaaS registration.
var qrdbResources = map[string]bool{"users": true, "roles": true, "authfactor": true}

func TestEveryRouteAndMethodResolves(t *testing.T) {
	for key, op := range restRoutes {
		if _, ok := operations[op]; !ok {
			t.Errorf("REST route %s names operation %s with no permission", key, op)
		}
		if !strings.Contains(key, " "+tenantPrefix+"/") {
			t.Errorf("REST route %s is not an in-tenant route", key)
		}
	}
	for key, op := range grpcMethods {
		if _, ok := operations[op]; !ok {
			t.Errorf("gRPC method %s names operation %s with no permission", key, op)
		}
	}
}

func TestEveryOperationHasARESTRoute(t *testing.T) {
	used := map[Operation]bool{}
	for _, op := range restRoutes {
		used[op] = true
	}
	for _, op := range Operations() {
		if !used[op] {
			t.Errorf("operation %s has no REST route", op)
		}
	}
}

func TestNoTenantLevelPermission(t *testing.T) {
	for _, p := range Permissions() {
		if p.Resource == "tenants" || p.Resource == "tenant_barrier" {
			t.Errorf("in-tenant IAM table names tenant-level permission %s", p)
		}
	}
}

func TestEveryPermissionIsRegistered(t *testing.T) {
	registered := map[string]bool{}
	for _, p := range permission.All() {
		registered[string(p)] = true
	}
	for _, p := range Permissions() {
		if qrdbResources[p.Resource] {
			continue
		}
		if !registered[p.String()] {
			t.Errorf("permission %s is neither a qrdb resource nor registered in pkg/permission", p)
		}
	}
}

func TestCopiesAreIndependent(t *testing.T) {
	m := RESTRoutes()
	for k := range m {
		delete(m, k)
	}
	if len(RESTRoutes()) != len(restRoutes) {
		t.Fatal("RESTRoutes returned the table itself, not a copy")
	}
}
