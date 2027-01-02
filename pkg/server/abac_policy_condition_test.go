//go:build rest && !integration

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

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	grpcapi "github.com/jeremyhahn/go-quicbaas/pkg/api/grpc"
	restapi "github.com/jeremyhahn/go-quicbaas/pkg/api/rest"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

const (
	conditionTenant      = "acme"
	conditionOtherTenant = "globex"
	conditionPolicy      = "eng-read"

	doubleQuotedCondition = `subject.attributes.department == "engineering"`
	singleQuotedCondition = `subject.attributes.department == 'engineering'`
)

// policyEngineService is a service that exposes a policy engine.
type policyEngineService struct {
	service.QuicBaaS
	engine *iam.PolicyEngine
}

func (s *policyEngineService) GetPolicyEngine(context.Context) (*iam.PolicyEngine, error) {
	return s.engine, nil
}

// conditionFixture is a policy engine over a live-reloading qrdb node, as a
// server composes it, behind the REST and gRPC policy handlers.
type conditionFixture struct {
	storage *iam.MemoryStorage
	engine  *iam.PolicyEngine
	rest    *restapi.IAMHandler
	grpc    *grpcapi.IAMServer
}

func newConditionFixture(t *testing.T) *conditionFixture {
	t.Helper()
	s, _ := newABACTestServer(t, true)
	storage := iam.NewMemoryStorage()
	tenants := &abacTestTenants{tenants: []*iam.Tenant{{ID: conditionTenant}, {ID: conditionOtherTenant}}}
	engine := iam.NewPolicyEngine(iam.PolicyEngineOptions{
		Storage:        storage,
		RBACAuthorizer: newQRDBPEPRBACAuthorizer(s),
		ABACSync:       newQRDBABACSync(s, tenants, storage),
	})

	log, err := logger.New(logger.LogConfig{Level: "fatal", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	srv, err := restapi.NewServer(&policyEngineService{QuicBaaS: testutil.NewMockQuicBaaS(), engine: engine},
		restapi.DefaultConfig(), log)
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })

	return &conditionFixture{
		storage: storage,
		engine:  engine,
		rest:    restapi.NewIAMHandler(restapi.IAMHandlerDependencies{Server: srv}),
		grpc:    grpcapi.NewIAMServer(grpcapi.NewIAMServiceAdapter(nil, nil, engine, nil, nil, nil), log),
	}
}

// conditionedPolicy allows every authenticated subject the action read on
// docs when condition holds.
func conditionedPolicy(tenant, name, condition string) *iam.Policy {
	return &iam.Policy{
		APIVersion: iam.PolicyYAMLAPIVersion,
		Kind:       "Policy",
		Metadata:   iam.PolicyMetadata{Name: name, Tenant: tenant},
		Spec: iam.PolicySpec{
			Subjects: iam.SubjectSelector{Authenticated: true},
			Rules: []iam.Rule{{
				Name:      "read-docs",
				Effect:    iam.EffectAllow,
				Actions:   []string{"read"},
				Resources: []string{"docs/*"},
				When:      []iam.Condition{{Expression: condition}},
			}},
		},
	}
}

// write sends the policy of the test tenant over REST.
func (f *conditionFixture) write(t *testing.T, method, condition string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(conditionedPolicy(conditionTenant, conditionPolicy, condition))
	require.NoError(t, err)

	params := chi.NewRouteContext()
	params.URLParams.Add("tenant_id", conditionTenant)
	params.URLParams.Add("policy_name", conditionPolicy)
	ctx := context.WithValue(tenantctx.WithTenant(context.Background(), conditionTenant), chi.RouteCtxKey, params)
	req := httptest.NewRequest(method, "/policies", strings.NewReader(string(body))).WithContext(ctx)
	rec := httptest.NewRecorder()
	if method == http.MethodPut {
		f.rest.UpdatePolicy(rec, req)
	} else {
		f.rest.CreatePolicy(rec, req)
	}
	return rec
}

// storedCondition returns the condition of the test tenant's stored policy,
// or "" when none is stored.
func (f *conditionFixture) storedCondition(t *testing.T) string {
	t.Helper()
	stored, err := f.storage.ListPolicies(context.Background(), conditionTenant, iam.ListOptions{})
	require.NoError(t, err)
	if len(stored) == 0 {
		return ""
	}
	require.Len(t, stored, 1)
	return stored[0].Spec.Rules[0].When[0].Expression
}

// allowed reports whether a subject of tenant with that department may read
// a document.
func (f *conditionFixture) allowed(t *testing.T, tenant, department string) bool {
	t.Helper()
	ctx := qrdbsdk.WithIdentity(qrdbsdk.ContextWithTenant(context.Background(), tenant),
		&qrdbsdk.Identity{Subject: "resolver", TenantID: tenant})
	resp, err := f.engine.Evaluate(ctx, &iam.CheckRequest{
		Subject: iam.Subject{ID: "alice", TenantID: tenant, Authenticated: true,
			Attributes: map[string]interface{}{"department": department}},
		Resource: "docs/plan",
		Action:   "read",
	})
	require.NoError(t, err)
	return resp.Allowed
}

// assertConditionRefused asserts a 400 that says why and where the condition
// does not parse.
func assertConditionRefused(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), conditionPolicy)
	assert.Contains(t, rec.Body.String(), "at byte 33")
}

func TestPolicyCondition_CreateUnparsableRefused(t *testing.T) {
	f := newConditionFixture(t)

	assertConditionRefused(t, f.write(t, http.MethodPost, singleQuotedCondition))
	assert.Empty(t, f.storedCondition(t), "a refused policy was stored")

	// JSON is YAML, so the encoded spec is a spec_yaml document.
	spec, err := json.Marshal(conditionedPolicy(conditionTenant, conditionPolicy, singleQuotedCondition).Spec)
	require.NoError(t, err)
	_, err = f.grpc.CreatePolicy(tenantctx.WithTenant(context.Background(), conditionTenant),
		&iampb.CreatePolicyRequest{TenantId: conditionTenant, Name: conditionPolicy, SpecYaml: spec})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "err: %v", err)
	assert.Empty(t, f.storedCondition(t), "a refused policy was stored")
}

func TestPolicyCondition_UpdateUnparsableRefused(t *testing.T) {
	f := newConditionFixture(t)
	created := f.write(t, http.MethodPost, doubleQuotedCondition)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

	assertConditionRefused(t, f.write(t, http.MethodPut, singleQuotedCondition))
	assert.Equal(t, doubleQuotedCondition, f.storedCondition(t), "a refused update changed the policy")
	assert.True(t, f.allowed(t, conditionTenant, "engineering"), "a refused update changed the decision")
}

func TestPolicyCondition_DoubleQuotedEvaluated(t *testing.T) {
	f := newConditionFixture(t)
	created := f.write(t, http.MethodPost, doubleQuotedCondition)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	assert.True(t, f.allowed(t, conditionTenant, "engineering"))
	assert.False(t, f.allowed(t, conditionTenant, "sales"))

	updated := f.write(t, http.MethodPut, `subject.attributes.department == "sales"`)
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	assert.False(t, f.allowed(t, conditionTenant, "engineering"))
	assert.True(t, f.allowed(t, conditionTenant, "sales"))
}

// A stored policy of another tenant that does not compile is not the
// caller's error, and the answer shows nothing of it.
func TestPolicyCondition_OtherTenantsPolicyIsNotTheCallersError(t *testing.T) {
	const secret = "undisclosed-project"
	nested := conditionedPolicy(conditionOtherTenant, secret, "")
	nested.Spec.Rules[0].When = []iam.Condition{{Not: &iam.Condition{Expression: `subject.id == "bob"`}}}

	tests := []struct {
		name  string
		other *iam.Policy
	}{
		{name: "unparsable condition", other: conditionedPolicy(conditionOtherTenant, secret,
			`subject.attributes.project == '`+secret+`'`)},
		{name: "nested condition", other: nested},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newConditionFixture(t)
			require.NoError(t, f.storage.CreatePolicy(context.Background(), conditionOtherTenant, tt.other))

			rec := f.write(t, http.MethodPost, doubleQuotedCondition)

			assert.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), secret)

			err := f.engine.CreatePolicy(tenantctx.WithTenant(context.Background(), conditionTenant), conditionTenant,
				conditionedPolicy(conditionTenant, conditionPolicy, doubleQuotedCondition))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), secret)
			var invalid *iam.InvalidPolicyError
			assert.NotErrorAs(t, err, &invalid)
			assert.Contains(t, strings.Join(iam.OperatorDetails(err), " "), conditionOtherTenant+"/"+secret,
				"the operator's log must name the policy to repair")

			// The caller's own unparsable condition is still its own error.
			assertConditionRefused(t, f.write(t, http.MethodPost, singleQuotedCondition))
		})
	}
}
