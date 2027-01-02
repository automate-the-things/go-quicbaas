//go:build integration

package iaccontract

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	coreiam "github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/iam"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
	"github.com/jeremyhahn/go-quicbaas/test/integration/helpers"
)

// TestIaCContractKindsCoverTheirTypes: every entry of Kinds accounts for
// every field of its SDK create request, update request and read type, so a
// field added to one of them fails here until the table declares it.
func TestIaCContractKindsCoverTheirTypes(t *testing.T) {
	for _, k := range Kinds {
		t.Run(k.Name, func(t *testing.T) {
			assert.Empty(t, k.Coverage())
		})
	}
}

// TestIaCContractReadBackEmbedded drives every entry of Kinds through
// sdk/go on the embedded transport of a production server: refusals of what
// cannot be stored, create, read, update, lookup by name, delete, not found.
func TestIaCContractReadBackEmbedded(t *testing.T) {
	client := newEmbeddedClient(t)
	const tenant = "iac-contract"
	for _, k := range Kinds {
		t.Run(k.Name, func(t *testing.T) {
			require.Empty(t, k.Coverage())
			runSDK(t, k, client, tenant)
		})
	}
	t.Run("conditional policy", func(t *testing.T) {
		runConditionalPolicy(t, client, tenant)
	})
}

// conditionalPolicySpec is a policy whose rule holds when and unless
// conditions, written in the document form (SpecYAML): the table covers the
// structured fields, and this test covers the document form.
const conditionalPolicySpec = `rules:
  - name: allow-team-read
    effect: allow
    actions: ["read"]
    resources: ["keys/**"]
    when:
      - expression: "subject.attributes.team == 'a'"
    unless:
      - expression: "resource.attributes.locked == true"
`

// runConditionalPolicy writes a conditional policy as SpecYAML and requires
// the create and the read to return it whole: a conditional policy must
// never read back as an unconditional one.
func runConditionalPolicy(t *testing.T, c quicbaas.Client, tenant string) {
	ctx := context.Background()
	policies := c.Identity().IAM().Policy()
	name := cli.UniqueKey("iac-policy-conditional")

	requireConditions := func(step string, p *iam.Policy) {
		t.Helper()
		require.NotEmpty(t, p.SpecYAML, "%s: SpecYAML is empty", step)
		parsed, err := coreiam.ParsePolicyYAML(p.SpecYAML, coreiam.PolicyMetadata{Tenant: tenant})
		require.NoError(t, err, "%s: SpecYAML does not parse", step)
		assert.Equal(t, name, parsed.Metadata.Name, step)
		require.Len(t, parsed.Spec.Rules, 1, step)
		rule := parsed.Spec.Rules[0]
		require.Len(t, rule.When, 1, "%s: when lost", step)
		assert.Equal(t, "subject.attributes.team == 'a'", rule.When[0].Expression, step)
		require.Len(t, rule.Unless, 1, "%s: unless lost", step)
		assert.Equal(t, "resource.attributes.locked == true", rule.Unless[0].Expression, step)
	}

	created, err := policies.Create(ctx, tenant, &iam.CreatePolicyRequest{Name: name, SpecYAML: []byte(conditionalPolicySpec)})
	require.NoError(t, err)
	requireConditions("create", created)

	read, err := policies.Get(ctx, tenant, name)
	require.NoError(t, err)
	requireConditions("get", read)

	require.NoError(t, policies.Delete(ctx, tenant, name))
	_, err = policies.Get(ctx, tenant, name)
	require.True(t, sdkerrors.IsNotFound(err), "a deleted policy is not found: %v", err)
}

// TestIaCContractCoverageSeesElementFields: Coverage reports a field of a
// slice's element type that no element of the table's values sets and that
// ElementSkip does not name, and accepts it once a value sets it or a skip
// gives a reason; and the policy kind's read leaves reach the fields of a
// rule and of its matchers.
func TestIaCContractCoverageSeesElementFields(t *testing.T) {
	kind := func(items []coverageItem, skip map[string]string) Kind {
		return Kind{
			Name:          "coverage",
			Request:       reflect.TypeOf(coverageRequest{}),
			UpdateRequest: reflect.TypeOf(coverageUpdate{}),
			Read:          reflect.TypeOf(coverageRead{}),
			Scope:         "TenantID",
			IDPath:        "Name",
			Fields: []Field{
				{Name: "Name", Value: Name},
				{Name: "Items", Value: items, Update: items},
			},
			ReplaceOnly: []string{"Name"},
			ElementSkip: skip,
		}
	}

	gaps := kind([]coverageItem{{Name: "a"}}, nil).Coverage()
	require.Len(t, gaps, 2, "%v", gaps)
	assert.Contains(t, gaps[0], "Items[].Undeclared")
	assert.Contains(t, gaps[1], "Items[].Tags[].Key")

	assert.Empty(t, kind([]coverageItem{{Name: "a", Undeclared: "x", Tags: []coverageTag{{Key: "k"}}}}, nil).Coverage())
	assert.Empty(t, kind([]coverageItem{{Name: "a"}}, map[string]string{
		"Items[].Undeclared": "why", "Items[].Tags": "why",
	}).Coverage())

	gaps = kind([]coverageItem{{Name: "a"}}, map[string]string{
		"Items[].Undeclared": "", "Items[].Tags": "why", "Items[].Missing": "why",
	}).Coverage()
	assert.Contains(t, strings.Join(gaps, "\n"), "ElementSkip Items[].Undeclared has no reason")
	assert.Contains(t, strings.Join(gaps, "\n"), "ElementSkip Items[].Missing is not an element field")
	assert.Contains(t, strings.Join(gaps, "\n"), "Items[].Undeclared is set by no element")

	policyLeaves := leaves(policyKind.Read, policyKind.Read, "")
	for _, want := range []string{
		"Rules[].Description", "Rules[].Subjects", "Rules[].Conditions",
		"Rules[].Actions[].Negate", "Rules[].Resources[].Type",
		"Rules[].Resources[].Attributes", "Rules[].Resources[].Negate",
	} {
		found := false
		for _, leaf := range policyLeaves {
			found = found || covers(want, leaf)
		}
		assert.True(t, found, "policy read leaves reach %s: %v", want, policyLeaves)
	}
}

// coverageRequest, coverageUpdate, coverageRead, coverageItem and
// coverageTag are the types of TestIaCContractCoverageSeesElementFields.
type (
	coverageRequest struct {
		Name  string
		Items []coverageItem
	}
	coverageUpdate struct{ Items []coverageItem }
	coverageRead   struct {
		Name, TenantID string
		Items          []coverageItem
	}
	coverageItem struct {
		Name       string
		Undeclared string
		Tags       []coverageTag
	}
	coverageTag struct{ Key string }
)

// runSDK drives k through c in tenant.
func runSDK(t *testing.T, k Kind, c quicbaas.Client, tenant string) {
	ctx := context.Background()
	name := cli.UniqueKey("iac-" + k.Name)

	// What the server cannot store is refused, and nothing is stored.
	for _, f := range k.Fields {
		for i, v := range f.Refuse {
			refused := name + "-refused"
			req, err := k.CreateRequest(refused, tenant)
			require.NoError(t, err)
			require.NoError(t, setField(reflect.ValueOf(req).Elem(), f.Name, v))
			_, err = k.SDK.Create(ctx, c, tenant, req)
			require.Error(t, err, "%s: create with %s value %d must be refused", k.Name, f.Name, i)
			require.NotNil(t, k.SDK.RefusedField, "%s: a kind with a Refuse value sets SDKOps.RefusedField", k.Name)
			require.Equal(t, strings.ToLower(f.Name), k.SDK.RefusedField(err),
				"%s: create with %s value %d must be refused as a field the server cannot store: %v", k.Name, f.Name, i, err)
			_, err = k.SDK.GetByName(ctx, c, tenant, refused)
			require.True(t, sdkerrors.IsNotFound(err), "%s: a refused create must store nothing: %v", k.Name, err)
		}
	}

	req, err := k.CreateRequest(name, tenant)
	require.NoError(t, err)
	created, err := k.SDK.Create(ctx, c, tenant, req)
	require.NoError(t, err)
	k.CheckRead(t, created, name, tenant, false)
	id, err := k.ID(created)
	require.NoError(t, err)

	read, err := k.SDK.Get(ctx, c, tenant, id)
	require.NoError(t, err)
	k.CheckRead(t, read, name, tenant, false)

	// A replace-only field the update request carries is refused.
	for _, field := range k.ReplaceOnly {
		f := k.field(field)
		if _, ok := k.UpdateRequest.FieldByName(field); !ok || f.Update == nil {
			continue
		}
		upd := reflect.New(k.UpdateRequest)
		require.NoError(t, setField(upd.Elem(), field, resolve(f.Update, name, tenant)))
		_, err := k.SDK.Update(ctx, c, tenant, id, upd.Interface())
		require.Error(t, err, "%s: update of replace-only %s must be refused", k.Name, field)
	}

	upd, err := k.UpdateRequestValue(name, tenant)
	require.NoError(t, err)
	_, err = k.SDK.Update(ctx, c, tenant, id, upd)
	require.NoError(t, err)
	read, err = k.SDK.Get(ctx, c, tenant, id)
	require.NoError(t, err)
	k.CheckRead(t, read, name, tenant, true)

	byName, err := k.SDK.GetByName(ctx, c, tenant, k.FinalName(name))
	require.NoError(t, err)
	gotID, err := k.ID(byName)
	require.NoError(t, err)
	assert.Equal(t, id, gotID, "%s: lookup by name finds the object", k.Name)

	require.NoError(t, k.SDK.Delete(ctx, c, tenant, id))
	_, err = k.SDK.Get(ctx, c, tenant, id)
	require.True(t, sdkerrors.IsNotFound(err), "%s: a deleted object is not found: %v", k.Name, err)
}

// newEmbeddedClient starts a production server in process and returns an
// sdk/go client on its embedded transport.
func newEmbeddedClient(t *testing.T) quicbaas.Client {
	t.Helper()
	dataDir := t.TempDir()

	cfg := config.EmbeddedConfig()
	cfg.IAM.SPIFFETrustDomain = helpers.SPIFFETrustDomain
	cfg.Storage.DataDir = filepath.Join(dataDir, "data")
	cfg.Storage.WALDir = filepath.Join(dataDir, "wal")
	cfg.Raft.NodeID = 1
	cfg.Logging.Level = "error"
	cfg.Server.Embedded = true

	srv, err := server.NewServer(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.Start())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		assert.NoError(t, srv.Shutdown(ctx))
	})

	client, err := quicbaas.NewClient("embedded://local", quicbaas.WithEmbedded(srv.Service()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	return client
}
