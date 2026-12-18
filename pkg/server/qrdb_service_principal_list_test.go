package server

import (
	"testing"

	qrdbperm "github.com/jeremyhahn/go-qrdb/pkg/permission"
)

// TestServicePrincipalPermissions_ExactList pins the service principal's
// authority. A permission joins this list only with the platform task that
// uses it; anything else is a widening.
func TestServicePrincipalPermissions_ExactList(t *testing.T) {
	want := []qrdbperm.Permission{
		qrdbperm.RolesCreate,
		qrdbperm.RolesRead,
		qrdbperm.RolesUpdate,
		qrdbperm.RolesDelete,
		qrdbperm.RolesList,
		qrdbperm.PermissionsResolve,
		qrdbperm.VectorNamespaceList,
		qrdbperm.VectorNamespaceInfo,
		qrdbperm.VectorList,
		qrdbperm.VectorGet,
		qrdbperm.KVPut,
		qrdbperm.KVGet,
		qrdbperm.KVDelete,
		qrdbperm.KVList,
		qrdbperm.KVExists,
		qrdbperm.KVRange,
		qrdbperm.BatchExecute,
		qrdbperm.TransactionExecute,
	}
	got := quicbaasServicePrincipalPermissions
	if len(got) != len(want) {
		t.Fatalf("service principal holds %d permissions, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("permission %d is %q, want %q", i, got[i], want[i])
		}
	}
}
