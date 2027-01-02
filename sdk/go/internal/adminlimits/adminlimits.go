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

// Package adminlimits maps the constraints of an SDK admin assignment to the
// limits a server stores, denied permissions and resource scopes, and back. It
// is the one mapping the SDK client and every transport use. A limit no server
// stores is refused, never dropped: dropping it would store an assignment that
// grants more than the caller asked for.
package adminlimits

import (
	"encoding/json"
	"slices"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// The names a request and a stored assignment use for the same limits.
const (
	fieldConstraints       = "constraints"
	fieldDeniedOperations  = "denied_operations"
	fieldResourceFilters   = "resource_filters"
	fieldDeniedPermissions = "denied_permissions"
	fieldResourceScopes    = "resource_scopes"
)

// unstoredRequestFields are the fields of a request, in the order a refusal
// names them, that no server stores.
var unstoredRequestFields = []string{"requires_mfa", "requires_approval", "approver_ids"}

// unstoredConstraints are the constraints the SDK knows, in the order a refusal
// names them, that no server stores.
var unstoredConstraints = []string{
	"time_windows", "ip_allowlist", "max_daily_operations", "require_ticket", "allowed_operations",
}

// Limits are the limits a server stores with an admin assignment. A nil field
// was not set.
type Limits struct {
	DeniedPermissions []string
	ResourceScopes    []ResourceScope
}

// ResourceScope limits an admin assignment to the resources of one type that
// match a pattern.
type ResourceScope struct {
	ResourceType    string
	ResourcePattern string
}

// Decode returns the limits constraints asks for. constraints is the SDK's
// constraints value or its decoded JSON object; nil means none. A constraint no
// server stores, or one with an unknown name, is refused with a
// FieldNotStoredError.
func Decode(op string, constraints interface{}) (*Limits, error) {
	object, err := toObject(op, fieldConstraints, constraints)
	if err != nil {
		return nil, err
	}

	filters, err := toObjects(op, fieldConstraints+"."+fieldResourceFilters, object[fieldResourceFilters])
	if err != nil {
		return nil, err
	}
	fields := unstored(fieldConstraints+".", object, unstoredConstraints)
	fields = append(fields, unstoredInAll(fieldConstraints+"."+fieldResourceFilters+".", filters, []string{"tags"}, "type", "pattern")...)
	fields = append(fields, unknown(fieldConstraints+".", object,
		append([]string{fieldDeniedOperations, fieldResourceFilters}, unstoredConstraints...))...)
	if len(fields) > 0 {
		return nil, &FieldNotStoredError{Fields: fields}
	}

	limits := &Limits{}
	if limits.DeniedPermissions, err = toStrings(op, fieldConstraints+"."+fieldDeniedOperations, object[fieldDeniedOperations]); err != nil {
		return nil, err
	}
	limits.ResourceScopes, err = toScopes(op, fieldConstraints+"."+fieldResourceFilters, filters, "type", "pattern")
	if err != nil {
		return nil, err
	}
	return limits, nil
}

// FromRequest returns the limits a create or update request held as a map asks
// for: under constraints, under the server's own denied_permissions and
// resource_scopes, or both when they say the same. It refuses a limit no server
// stores, and two forms that disagree.
func FromRequest(op string, request map[string]interface{}) (*Limits, error) {
	if fields := unstored("", request, unstoredRequestFields); len(fields) > 0 {
		return nil, &FieldNotStoredError{Fields: fields}
	}
	limits, err := Decode(op, request[fieldConstraints])
	if err != nil {
		return nil, err
	}

	denied, err := toStrings(op, fieldDeniedPermissions, request[fieldDeniedPermissions])
	if err != nil {
		return nil, err
	}
	objects, err := toObjects(op, fieldResourceScopes, request[fieldResourceScopes])
	if err != nil {
		return nil, err
	}
	if fields := unstoredInAll(fieldResourceScopes+".", objects, nil, "resource_type", "resource_pattern"); len(fields) > 0 {
		return nil, &FieldNotStoredError{Fields: fields}
	}
	scopes, err := toScopes(op, fieldResourceScopes, objects, "resource_type", "resource_pattern")
	if err != nil {
		return nil, err
	}

	if len(limits.DeniedPermissions) > 0 && len(denied) > 0 && !sameStrings(limits.DeniedPermissions, denied) {
		return nil, disagree(op, fieldDeniedPermissions, fieldDeniedOperations)
	}
	if len(limits.ResourceScopes) > 0 && len(scopes) > 0 && !sameScopes(limits.ResourceScopes, scopes) {
		return nil, disagree(op, fieldResourceScopes, fieldResourceFilters)
	}
	if len(limits.DeniedPermissions) == 0 {
		limits.DeniedPermissions = denied
	}
	if len(limits.ResourceScopes) == 0 {
		limits.ResourceScopes = scopes
	}
	return limits, nil
}

// Apply is FromRequest for a transport that sends the map itself: it replaces
// constraints with the fields a server reads. A limit that is not set leaves
// the map as it is.
func Apply(op string, request map[string]interface{}) error {
	limits, err := FromRequest(op, request)
	if err != nil {
		return err
	}
	delete(request, fieldConstraints)
	if len(limits.DeniedPermissions) > 0 {
		denied := make([]interface{}, len(limits.DeniedPermissions))
		for i, p := range limits.DeniedPermissions {
			denied[i] = p
		}
		request[fieldDeniedPermissions] = denied
	}
	if len(limits.ResourceScopes) > 0 {
		scopes := make([]interface{}, len(limits.ResourceScopes))
		for i, s := range limits.ResourceScopes {
			scopes[i] = map[string]interface{}{
				"resource_type":    s.ResourceType,
				"resource_pattern": s.ResourcePattern,
			}
		}
		request[fieldResourceScopes] = scopes
	}
	return nil
}

// Restore gives an assignment a server returned, or every assignment of a list
// it returned, the constraints the SDK reads its stored limits from. A reply of
// another shape is left as it is.
func Restore(op string, reply interface{}) error {
	object, ok := reply.(map[string]interface{})
	if !ok {
		return nil
	}
	if list, ok := object["assignments"].([]interface{}); ok {
		for _, assignment := range list {
			if err := Restore(op, assignment); err != nil {
				return err
			}
		}
		return nil
	}

	denied, err := toStrings(op, fieldDeniedPermissions, object[fieldDeniedPermissions])
	if err != nil {
		return err
	}
	scopes, err := toObjects(op, fieldResourceScopes, object[fieldResourceScopes])
	if err != nil {
		return err
	}
	constraints := map[string]interface{}{}
	if len(denied) > 0 {
		constraints[fieldDeniedOperations] = denied
	}
	if len(scopes) > 0 {
		filters := make([]interface{}, len(scopes))
		for i, scope := range scopes {
			filters[i] = map[string]interface{}{"type": scope["resource_type"], "pattern": scope["resource_pattern"]}
		}
		constraints[fieldResourceFilters] = filters
	}
	if len(constraints) > 0 {
		object[fieldConstraints] = constraints
	}
	return nil
}

// disagree is the refusal of a request whose two forms of one limit differ.
func disagree(op, serverField, constraint string) error {
	return errors.NewInvalidInput(op, serverField+" and "+fieldConstraints+"."+constraint+" are both set and disagree")
}

// unstored names, with prefix, the fields of object that are set and listed in
// fields.
func unstored(prefix string, object map[string]interface{}, fields []string) []string {
	var set []string
	for _, field := range fields {
		if !isZero(object[field]) {
			set = append(set, prefix+field)
		}
	}
	return set
}

// unknown names, with prefix and sorted, the fields of object not in known.
func unknown(prefix string, object map[string]interface{}, known []string) []string {
	var names []string
	for name := range object {
		if !slices.Contains(known, name) {
			names = append(names, prefix+name)
		}
	}
	slices.Sort(names)
	return names
}

// unstoredInAll names once each field that some object has and no server
// stores: a set one of fields, or any name that is neither one of them nor one
// of stored.
func unstoredInAll(prefix string, objects []map[string]interface{}, fields []string, stored ...string) []string {
	var names []string
	for _, object := range objects {
		found := append(unstored(prefix, object, fields), unknown(prefix, object, append(stored, fields...))...)
		for _, name := range found {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// isZero reports whether a decoded JSON value is what the SDK leaves out of a
// request: null, false, 0, or an empty string, list or object.
func isZero(value interface{}) bool {
	switch v := normalize(value).(type) {
	case nil:
		return true
	case bool:
		return !v
	case float64:
		return v == 0
	case string:
		return v == ""
	case []interface{}:
		return len(v) == 0
	case map[string]interface{}:
		return len(v) == 0
	default:
		return false
	}
}

// normalize returns value as encoding/json decodes it, or value itself when it
// has no JSON form.
func normalize(value interface{}) interface{} {
	raw, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var decoded interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return value
	}
	return decoded
}

// toObject returns value as a JSON object, nil when it is null.
func toObject(op, field string, value interface{}) (map[string]interface{}, error) {
	switch v := normalize(value).(type) {
	case nil:
		return nil, nil
	case map[string]interface{}:
		return v, nil
	default:
		return nil, errors.NewInvalidInput(op, field+" is not an object")
	}
}

// toList returns value as a JSON list, nil when it is null.
func toList(op, field string, value interface{}) ([]interface{}, error) {
	switch v := normalize(value).(type) {
	case nil:
		return nil, nil
	case []interface{}:
		return v, nil
	default:
		return nil, errors.NewInvalidInput(op, field+" is not a list")
	}
}

// toObjects returns value as a list of JSON objects.
func toObjects(op, field string, value interface{}) ([]map[string]interface{}, error) {
	list, err := toList(op, field, value)
	if err != nil {
		return nil, err
	}
	var objects []map[string]interface{}
	for _, item := range list {
		object, ok := item.(map[string]interface{})
		if !ok {
			return nil, errors.NewInvalidInput(op, field+" has an item that is not an object")
		}
		objects = append(objects, object)
	}
	return objects, nil
}

// toStrings returns value as a list of strings, without the empty ones.
func toStrings(op, field string, value interface{}) ([]string, error) {
	list, err := toList(op, field, value)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, errors.NewInvalidInput(op, field+" has an item that is not a string")
		}
		if s != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

// toScopes returns objects as resource scopes, read from the names typeName and
// patternName.
func toScopes(op, field string, objects []map[string]interface{}, typeName, patternName string) ([]ResourceScope, error) {
	var scopes []ResourceScope
	for _, object := range objects {
		scope := ResourceScope{}
		for name, target := range map[string]*string{typeName: &scope.ResourceType, patternName: &scope.ResourcePattern} {
			value, set := object[name]
			if !set || value == nil {
				continue
			}
			s, ok := value.(string)
			if !ok {
				return nil, errors.NewInvalidInput(op, field+"."+name+" is not a string")
			}
			*target = s
		}
		scopes = append(scopes, scope)
	}
	return scopes, nil
}

// sameStrings reports whether a and b hold the same strings in any order.
func sameStrings(a, b []string) bool {
	return slices.Equal(slices.Compact(slices.Sorted(slices.Values(a))), slices.Compact(slices.Sorted(slices.Values(b))))
}

// sameScopes reports whether a and b hold the same scopes in any order.
func sameScopes(a, b []ResourceScope) bool {
	within := func(a, b []ResourceScope) bool {
		return !slices.ContainsFunc(a, func(s ResourceScope) bool { return !slices.Contains(b, s) })
	}
	return within(a, b) && within(b, a)
}
