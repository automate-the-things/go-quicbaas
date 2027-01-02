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

package adminlimits

import (
	stderrors "errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

type object = map[string]interface{}
type list = []interface{}

func assertNotStored(t *testing.T, err error, want ...string) {
	t.Helper()
	var refused *FieldNotStoredError
	if !stderrors.As(err, &refused) || !reflect.DeepEqual(refused.Fields, want) {
		t.Fatalf("err = %v, want FieldNotStoredError%v", err, want)
	}
	if !stderrors.Is(err, ErrFieldNotStored) || !errors.IsInvalidInput(err) {
		t.Fatalf("err = %v, want ErrFieldNotStored and an invalid-input error", err)
	}
}

func assertInvalid(t *testing.T, err error, names string) {
	t.Helper()
	if !errors.IsInvalidInput(err) || !strings.Contains(err.Error(), names) {
		t.Fatalf("err = %v, want an invalid-input error naming %s", err, names)
	}
	if stderrors.Is(err, ErrFieldNotStored) {
		t.Fatalf("err = %v matches ErrFieldNotStored, want it not to", err)
	}
}

func TestDecode(t *testing.T) {
	filter := object{"type": "user", "pattern": "user:eng-*"}
	for _, tc := range []struct {
		name string
		in   interface{}
		want *Limits
	}{
		{"none", nil, &Limits{}},
		{"empty", object{}, &Limits{}},
		{"both", object{
			"denied_operations": list{"user:delete", ""},
			"resource_filters":  list{filter},
		}, &Limits{
			DeniedPermissions: []string{"user:delete"},
			ResourceScopes:    []ResourceScope{{ResourceType: "user", ResourcePattern: "user:eng-*"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Decode("op", tc.in)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Decode() = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
	t.Run("not an object", func(t *testing.T) {
		if _, err := Decode("op", "text"); err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("not encodable", func(t *testing.T) {
		if _, err := Decode("op", make(chan int)); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestDecode_Unstored(t *testing.T) {
	_, err := Decode("op", object{
		"zone":                 "a",
		"allowed_operations":   list{"user:read"},
		"require_ticket":       true,
		"max_daily_operations": 5,
		"ip_allowlist":         list{"192.0.2.0/24"},
		"time_windows":         list{object{"start": "09:00", "end": "17:00"}},
		"denied_operations":    list{"user:delete"},
		"resource_filters":     list{object{"type": "user", "patern": "x", "tags": object{"k": "v"}}, object{"patern": "y"}},
		"Denied_operations":    nil,
	})
	assertNotStored(t, err,
		"constraints.time_windows", "constraints.ip_allowlist", "constraints.max_daily_operations",
		"constraints.require_ticket", "constraints.allowed_operations",
		"constraints.resource_filters.tags", "constraints.resource_filters.patern",
		"constraints.Denied_operations", "constraints.zone")
}

// TestDecode_ZeroValues: a known constraint that is present and empty asks for
// nothing, so it is not refused.
func TestDecode_ZeroValues(t *testing.T) {
	limits, err := Decode("op", object{
		"time_windows": list{}, "ip_allowlist": nil, "max_daily_operations": 0, "require_ticket": false,
		"allowed_operations": []string{},
		"resource_filters":   list{object{"type": "user", "pattern": "*", "tags": object{}}},
	})
	want := &Limits{ResourceScopes: []ResourceScope{{ResourceType: "user", ResourcePattern: "*"}}}
	if err != nil || !reflect.DeepEqual(limits, want) {
		t.Fatalf("Decode() = %+v, %v; want %+v", limits, err, want)
	}
}

func TestFromRequest_Malformed(t *testing.T) {
	for names, request := range map[string]object{
		"constraints is not an object":            {"constraints": list{}},
		"constraints.denied_operations":           {"constraints": object{"denied_operations": "user:read"}},
		"constraints.denied_operations has":       {"constraints": object{"denied_operations": list{1}}},
		"constraints.resource_filters is not":     {"constraints": object{"resource_filters": object{}}},
		"constraints.resource_filters has":        {"constraints": object{"resource_filters": list{"user"}}},
		"constraints.resource_filters.type is":    {"constraints": object{"resource_filters": list{object{"type": 1}}}},
		"denied_permissions is not a list":        {"denied_permissions": "user:read"},
		"resource_scopes is not a list":           {"resource_scopes": object{}},
		"resource_scopes.resource_pattern is not": {"resource_scopes": list{object{"resource_pattern": true}}},
	} {
		_, err := FromRequest("op", request)
		assertInvalid(t, err, names)
	}
}

func TestFromRequest_RequestFields(t *testing.T) {
	_, err := FromRequest("op", object{"requires_mfa": true, "requires_approval": true, "approver_ids": []string{"2"}})
	assertNotStored(t, err, "requires_mfa", "requires_approval", "approver_ids")
	if _, err := FromRequest("op", object{"requires_mfa": false, "approver_ids": list{}}); err != nil {
		t.Fatalf("FromRequest() = %v, want fields that ask for nothing accepted", err)
	}
}

// TestFromRequest_BothForms: the two forms of a limit may say the same in
// another order; anything else is refused.
func TestFromRequest_BothForms(t *testing.T) {
	filters := list{object{"type": "user", "pattern": "a"}, object{"type": "role", "pattern": "b"}}
	scopes := list{object{"resource_type": "role", "resource_pattern": "b"}, object{"resource_type": "user", "resource_pattern": "a"}}
	limits, err := FromRequest("op", object{
		"constraints":        object{"denied_operations": list{"x", "y"}, "resource_filters": filters},
		"denied_permissions": list{"y", "x"}, "resource_scopes": scopes,
	})
	if err != nil || len(limits.DeniedPermissions) != 2 || len(limits.ResourceScopes) != 2 {
		t.Fatalf("FromRequest() = %+v, %v; want both limits once", limits, err)
	}

	_, err = FromRequest("op", object{
		"constraints": object{"denied_operations": list{"x", "y"}}, "denied_permissions": list{"x"},
	})
	assertInvalid(t, err, "denied_permissions and constraints.denied_operations")
	_, err = FromRequest("op", object{
		"constraints": object{"resource_filters": filters}, "resource_scopes": scopes[:1],
	})
	assertInvalid(t, err, "resource_scopes and constraints.resource_filters")
}

func TestApply(t *testing.T) {
	request := object{
		"name":        "n",
		"constraints": object{"denied_operations": list{"x"}, "resource_filters": list{object{"type": "user", "pattern": "a"}}},
	}
	if err := Apply("op", request); err != nil {
		t.Fatalf("Apply() = %v", err)
	}
	want := object{
		"name": "n", "denied_permissions": list{"x"},
		"resource_scopes": list{object{"resource_type": "user", "resource_pattern": "a"}},
	}
	if !reflect.DeepEqual(request, want) {
		t.Errorf("request = %v, want %v", request, want)
	}

	refused := object{"constraints": object{"zone": "a"}}
	assertNotStored(t, Apply("op", refused), "constraints.zone")
}

func TestRestore(t *testing.T) {
	limited := object{"denied_permissions": list{"x"}, "resource_scopes": list{object{"resource_type": "user", "resource_pattern": "a"}}}
	unlimited := object{"id": "a2", "denied_permissions": nil}
	if err := Restore("op", object{"assignments": list{limited, unlimited}}); err != nil {
		t.Fatalf("Restore() = %v", err)
	}
	want := object{"denied_operations": []string{"x"}, "resource_filters": list{object{"type": "user", "pattern": "a"}}}
	if !reflect.DeepEqual(limited["constraints"], want) {
		t.Errorf("constraints = %v, want %v", limited["constraints"], want)
	}
	if v, ok := unlimited["constraints"]; ok {
		t.Errorf("constraints = %v, want absent", v)
	}

	if err := Restore("op", "text"); err != nil {
		t.Errorf("Restore() of another shape = %v, want nil", err)
	}
	assertInvalid(t, Restore("op", object{"assignments": list{object{"denied_permissions": 1}}}), "denied_permissions")
	assertInvalid(t, Restore("op", object{"resource_scopes": list{1}}), "resource_scopes")
}
