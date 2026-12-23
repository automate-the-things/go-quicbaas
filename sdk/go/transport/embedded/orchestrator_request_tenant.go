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

package embedded

import (
	"context"
	"reflect"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// requestTenantField is the field an orchestrator SDK request names its
// tenant in.
const requestTenantField = "TenantID"

// orchestratorRequestTenant applies the gRPC orchestrator's target-tenant rule
// (orchestratorTenant in pkg/api/grpc) to an embedded Orchestrator request
// before its handler runs. The handlers forward the request's TenantID to the
// orchestrator next to the tenant bound on ctx, and the orchestrator's tenant
// guard checks only the bound one, so the request field is not trusted: when
// callTenant bound an orchestration tenant, a request naming another tenant
// is refused with a permission error, and a request naming none is answered
// for the bound tenant (never "every tenant"). The request is copied, never
// changed in place. A request of any other service, a call bound to no
// orchestration tenant, or a request without a TenantID field is returned
// unchanged.
func orchestratorRequestTenant(ctx context.Context, svcName, op string, req interface{}) (interface{}, error) {
	if svcName != orchestratorServiceName {
		return req, nil
	}
	bound := orchestration.TenantFromContext(ctx)
	if bound == "" {
		return req, nil
	}
	v := reflect.ValueOf(req)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return req, nil
	}
	field := v.Elem().FieldByName(requestTenantField)
	if !field.IsValid() || field.Kind() != reflect.String {
		return req, nil
	}
	switch requested := field.String(); requested {
	case bound:
		return req, nil
	case "":
		cp := reflect.New(v.Elem().Type())
		cp.Elem().Set(v.Elem())
		cp.Elem().FieldByName(requestTenantField).SetString(bound)
		return cp.Interface(), nil
	default:
		return nil, &qberrors.QBError{Code: qberrors.ErrForbidden, Op: op,
			Err: &tenantctx.CrossTenantError{Operation: op, CallerTenant: bound, TargetTenant: requested}}
	}
}
