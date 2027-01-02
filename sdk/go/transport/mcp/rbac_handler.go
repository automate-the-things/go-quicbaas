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
	"encoding/json"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/rbac"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// rbacServiceName is the service name the role client sends.
const rbacServiceName = "quicbaas.RBAC"

// isMCPRBACService reports whether the service name targets the roles. It
// is false for quicbaas.IAM.Role, whose tools are different ones.
func isMCPRBACService(service string) bool {
	return service == rbacServiceName || service == "RBAC"
}

// roleVerb converts one role verb between the client's types and its tool.
type roleVerb struct {
	args   func(req interface{}) (map[string]interface{}, error)
	check  func(op string, m map[string]interface{}) error
	decode func(m map[string]interface{}) interface{}
}

// roleVerbs are the methods of the role client. The tools read camelCase
// arguments and answer with Go field names, because the server's response
// types have no JSON tags. Keep in sync with pkg/api/mcp/tools.go
// (executeRoleCreate and the four after it).
var roleVerbs = map[string]roleVerb{
	"CreateRole": {
		args:   createRoleArgs,
		check:  requireCreatedRole,
		decode: decodeCreateRole,
	},
	"DeleteRole": {
		args:   deleteRoleArgs,
		check:  requireRoleOutcome,
		decode: decodeDeleteRole,
	},
	"ListRoles": {
		args:   listRolesArgs,
		check:  requireRoleList,
		decode: decodeListRoles,
	},
	"AssignRole": {
		args:   assignRoleArgs,
		check:  requireRoleOutcome,
		decode: decodeAssignRole,
	},
	"RevokeRole": {
		args:   revokeRoleArgs,
		check:  requireRoleOutcome,
		decode: decodeRevokeRole,
	},
}

// rbacToolArguments converts a request of the role client into the
// arguments of the tool that serves method.
func rbacToolArguments(method string, req interface{}) (map[string]interface{}, error) {
	verb, ok := roleVerbs[method]
	if !ok {
		return nil, errors.NewUnimplemented("mcp.rbac."+method, "unknown role method")
	}
	return verb.args(req)
}

// rbacToolResponse decodes a tool result into the response type the role
// client expects from method. A result without the verb's fields is an error.
func rbacToolResponse(method string, resp interface{}) (interface{}, error) {
	op := "mcp.rbac." + method
	verb, ok := roleVerbs[method]
	if !ok {
		return nil, errors.NewUnimplemented(op, "unknown role method")
	}
	m, err := asResultMap(resp, op)
	if err != nil {
		return nil, err
	}
	if err := verb.check(op, m); err != nil {
		return nil, err
	}
	return verb.decode(m), nil
}

func createRoleArgs(req interface{}) (map[string]interface{}, error) {
	r, err := typedVerbRequest[rbac.CreateRoleRequest]("mcp.rbac.CreateRole", req)
	if err != nil {
		return nil, err
	}
	args := map[string]interface{}{"roleName": r.RoleName}
	// The tool declares permissions as an array, which null is not.
	if len(r.Permissions) > 0 {
		args["permissions"] = r.Permissions
	}
	return args, nil
}

func deleteRoleArgs(req interface{}) (map[string]interface{}, error) {
	r, err := typedVerbRequest[rbac.DeleteRoleRequest]("mcp.rbac.DeleteRole", req)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"roleName": r.RoleName}, nil
}

// listRolesArgs refuses a limit or an offset: the tool takes no arguments
// and always answers with every role, so a window would be dropped without a
// word.
func listRolesArgs(req interface{}) (map[string]interface{}, error) {
	const op = "mcp.rbac.ListRoles"
	r, err := typedVerbRequest[rbac.ListRolesRequest](op, req)
	if err != nil {
		return nil, err
	}
	if r.Limit != 0 || r.Offset != 0 {
		return nil, errors.NewUnimplemented(op, "the role list tool has no limit or offset")
	}
	return map[string]interface{}{}, nil
}

func assignRoleArgs(req interface{}) (map[string]interface{}, error) {
	r, err := typedVerbRequest[rbac.AssignRoleRequest]("mcp.rbac.AssignRole", req)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"username": r.Username, "roleName": r.RoleName}, nil
}

func revokeRoleArgs(req interface{}) (map[string]interface{}, error) {
	r, err := typedVerbRequest[rbac.RevokeRoleRequest]("mcp.rbac.RevokeRole", req)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"username": r.Username, "roleName": r.RoleName}, nil
}

// requireRoleOutcome refuses a result that does not say whether the verb
// succeeded. False is a valid outcome, so requireResultFields, which refuses
// a zero value, does not fit.
func requireRoleOutcome(op string, m map[string]interface{}) error {
	if _, ok := m["Success"].(bool); !ok {
		return errors.New(errors.CodeInternal, op, "tool result has no Success")
	}
	return nil
}

// requireCreatedRole refuses a result without a role ID or without the time
// of the creation as an integer that fits int64.
func requireCreatedRole(op string, m map[string]interface{}) error {
	if id, ok := m["RoleID"].(string); !ok || id == "" {
		return errors.New(errors.CodeInternal, op, "tool result has no RoleID")
	}
	if at, ok := roleInteger(m["Timestamp"]); !ok || at == 0 {
		return errors.New(errors.CodeInternal, op, "tool result has no Timestamp")
	}
	return nil
}

// roleInteger returns an integer of a role result. The role tools are called
// with exact numbers, so a fraction or a value beyond int64 is not one.
func roleInteger(value interface{}) (int64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	integer, err := number.Int64()
	return integer, err == nil
}

// requireRoleList refuses a result without a count or whose roles are not a
// list of whole roles. The server sends null for a list without roles.
func requireRoleList(op string, m map[string]interface{}) error {
	if count, ok := roleInteger(m["TotalCount"]); !ok || count < 0 {
		return errors.New(errors.CodeInternal, op, "tool result has no TotalCount")
	}
	roles, present := m["Roles"]
	if !present {
		return errors.New(errors.CodeInternal, op, "tool result has no Roles")
	}
	if roles == nil {
		return nil
	}
	rows, ok := roles.([]interface{})
	if !ok {
		return errors.New(errors.CodeInternal, op, "tool result Roles is not a list")
	}
	for _, row := range rows {
		role, ok := row.(map[string]interface{})
		if !ok || getResultString(role, "RoleName") == "" {
			return errors.New(errors.CodeInternal, op, "tool result has a role without a RoleName")
		}
		if err := requireListedRole(op, role); err != nil {
			return err
		}
	}
	return nil
}

// requireListedRole refuses a listed role whose fields the decoding would
// have to leave out. The server sends null for a role without permissions.
func requireListedRole(op string, role map[string]interface{}) error {
	if id, ok := role["RoleID"].(string); !ok || id == "" {
		return errors.New(errors.CodeInternal, op, "tool result has a role without a RoleID")
	}
	if _, ok := roleInteger(role["CreatedAt"]); !ok {
		return errors.New(errors.CodeInternal, op, "tool result has a role without a CreatedAt")
	}
	permissions, ok := role["Permissions"].([]interface{})
	if !ok && role["Permissions"] != nil {
		return errors.New(errors.CodeInternal, op, "tool result has a role whose Permissions are not a list")
	}
	for _, permission := range permissions {
		if _, ok := permission.(string); !ok {
			return errors.New(errors.CodeInternal, op, "tool result has a role with a permission that is not a string")
		}
	}
	return nil
}

func decodeCreateRole(m map[string]interface{}) interface{} {
	return &rbac.CreateRoleResponse{
		RoleID:    getResultString(m, "RoleID"),
		Timestamp: getResultInt64(m, "Timestamp"),
	}
}

func decodeDeleteRole(m map[string]interface{}) interface{} {
	return &rbac.DeleteRoleResponse{
		Success: getResultBool(m, "Success"),
		Message: getResultString(m, "Message"),
	}
}

func decodeListRoles(m map[string]interface{}) interface{} {
	rows, _ := m["Roles"].([]interface{})
	roles := make([]*rbac.RoleInfo, 0, len(rows))
	for _, row := range rows {
		role, _ := row.(map[string]interface{})
		roles = append(roles, &rbac.RoleInfo{
			RoleID:      getResultString(role, "RoleID"),
			RoleName:    getResultString(role, "RoleName"),
			Permissions: rolePermissions(role),
			CreatedAt:   getResultInt64(role, "CreatedAt"),
		})
	}
	return &rbac.ListRolesResponse{Roles: roles, TotalCount: getResultUint64(m, "TotalCount")}
}

// rolePermissions returns the permissions of one listed role, nil when the
// role has none.
func rolePermissions(role map[string]interface{}) []string {
	values, _ := role["Permissions"].([]interface{})
	var permissions []string
	for _, value := range values {
		if permission, ok := value.(string); ok {
			permissions = append(permissions, permission)
		}
	}
	return permissions
}

func decodeAssignRole(m map[string]interface{}) interface{} {
	return &rbac.AssignRoleResponse{
		Success: getResultBool(m, "Success"),
		Message: getResultString(m, "Message"),
	}
}

func decodeRevokeRole(m map[string]interface{}) interface{} {
	return &rbac.RevokeRoleResponse{
		Success: getResultBool(m, "Success"),
		Message: getResultString(m, "Message"),
	}
}
