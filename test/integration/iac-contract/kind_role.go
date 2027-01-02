//go:build integration

package iaccontract

import (
	"context"
	"reflect"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// roleNotStored is why the table does not write a role field: go-qrdb's role
// record holds the ID, the name and the permissions.
const roleNotStored = "the role record does not store it"

var roleKind = Kind{
	Name:          "role",
	Request:       reflect.TypeOf(iam.CreateRoleRequest{}),
	UpdateRequest: reflect.TypeOf(iam.UpdateRoleRequest{}),
	Read:          reflect.TypeOf(iam.Role{}),
	Noun:          "iam role",
	Scope:         "TenantID",
	IDPath:        "ID",
	Fields: []Field{
		{Name: "ID", Value: Name},
		// The CLI creates a role whose name is its ID; the rename then tells
		// a lookup by name from a lookup by ID.
		{Name: "Name", Value: Name, Update: Renamed},
		// The store refuses a permission it does not know, so both are real.
		{Name: "Permissions", Value: []string{"users:read"}, Update: []string{"roles:read"}},
		{Name: "DisplayName", Skip: roleNotStored},
		{Name: "Description", Skip: roleNotStored},
		{Name: "Metadata", Skip: roleNotStored},
	},
	ReadOnly:    []string{"RetiredPermissions", "IsSystem", "CreatedAt", "UpdatedAt"},
	ReplaceOnly: []string{"ID"},
	CLI: CLIOps{
		Create: func(_ *testing.T, tenant string, req any) []string {
			r := req.(*iam.CreateRoleRequest)
			return []string{"iam", "role", "create", r.ID, "--tenant", tenant, "--name", r.Name,
				"--permissions", strings.Join(r.Permissions, ","), "--output", "json"}
		},
		Update: func(_ *testing.T, tenant, id string, req any) []string {
			r := req.(*iam.CreateRoleRequest)
			return []string{"iam", "role", "update", id, "--tenant", tenant, "--name", r.Name,
				"--permissions", strings.Join(r.Permissions, ",")}
		},
		Get: func(tenant, id string) []string {
			return []string{"iam", "role", "get", id, "--tenant", tenant, "--output", "json"}
		},
		GetByName: func(tenant, name string) []string {
			return []string{"iam", "role", "get", "--name", name, "--tenant", tenant, "--output", "json"}
		},
		Delete: func(tenant, id string) []string {
			return []string{"iam", "role", "delete", id, "--tenant", tenant, "--yes"}
		},
		Skip:       []cli.Transport{cli.TransportQUIC},
		SkipReason: "the IAM CLI verbs do not run on QUIC (cli.iamTransportsToSkip)",
		// A role write needs tenants:create, which only the system admin
		// holds, so the runner writes roles as the system admin. gRPC and
		// Unix also refuse every role verb: no gRPC grant is defined for
		// role administration.
		SystemAdminWrites: true,
		// Every tenant is seeded with the built-in roles. The lookup needs
		// roles:read, which the tenant admin holds, so MCP answers it. gRPC
		// and Unix refuse it like every other role verb.
		ExistingName:        qrdbsdk.RoleNameAdmin,
		ExistingNameRefused: []cli.Transport{cli.TransportGRPC, cli.TransportUnix},
	},
	SDK: SDKOps{
		Create: func(ctx context.Context, c quicbaas.Client, tenant string, req any) (any, error) {
			return c.Identity().IAM().Role().Create(ctx, tenant, req.(*iam.CreateRoleRequest))
		},
		Get: func(ctx context.Context, c quicbaas.Client, tenant, id string) (any, error) {
			return c.Identity().IAM().Role().Get(ctx, tenant, id)
		},
		GetByName: func(ctx context.Context, c quicbaas.Client, tenant, name string) (any, error) {
			// The embedded server answers a lookup in the caller's tenant
			// only, and a host that names no tenant acts for the system
			// tenant: the host names the tenant it acts for.
			return c.Identity().IAM().Role().GetByName(transport.ContextWithTenant(ctx, tenant), tenant, name)
		},
		Update: func(ctx context.Context, c quicbaas.Client, tenant, id string, req any) (any, error) {
			return c.Identity().IAM().Role().Update(ctx, tenant, id, req.(*iam.UpdateRoleRequest))
		},
		Delete: func(ctx context.Context, c quicbaas.Client, tenant, id string) error {
			return c.Identity().IAM().Role().Delete(ctx, tenant, id)
		},
	},
}
