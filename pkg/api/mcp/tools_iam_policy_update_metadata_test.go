//go:build mcp

package mcp

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

const sdkWriteDocsSpec = `rules:
  - name: "write-docs"
    actions: ["write"]
    resources: ["documents"]
    effect: "allow"`

// newStoredPolicyWithMetadata stores p1 in t1 with a description, labels
// and priority through the MCP create tool, and returns it as stored.
func newStoredPolicyWithMetadata(t *testing.T) (*ToolRegistry, iam.PolicyStorage, context.Context, *iam.Policy) {
	t.Helper()
	reg, storage, ctx := newStoredPolicyService(t)
	_, err := reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
		"tenant_id": "t1",
		"name":      "p1",
		"policy": map[string]interface{}{
			"description": "stored description",
			"labels":      map[string]interface{}{"team": "a"},
			"priority":    float64(40),
		},
	})
	require.NoError(t, err)
	stored, err := storage.GetPolicy(ctx, "t1", "p1")
	require.NoError(t, err)
	require.Equal(t, 40, stored.Metadata.Priority)
	return reg, storage, ctx, stored
}

// TestExecuteIAMPolicyUpdate_SpecYAMLKeepsMetadata: a spec_yaml-only update
// replaces the rules and keeps the stored description, labels, priority
// and created time.
func TestExecuteIAMPolicyUpdate_SpecYAMLKeepsMetadata(t *testing.T) {
	reg, storage, ctx, before := newStoredPolicyWithMetadata(t)

	_, err := reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
		"tenant_id": "t1", "name": "p1",
		"policy": map[string]interface{}{"spec_yaml": sdkWriteDocsSpec},
	})
	require.NoError(t, err)

	after, err := storage.GetPolicy(ctx, "t1", "p1")
	require.NoError(t, err)
	require.Len(t, after.Spec.Rules, 1)
	assert.Equal(t, []string{"write"}, after.Spec.Rules[0].Actions)
	assert.Equal(t, "stored description", after.Metadata.Description)
	assert.Equal(t, map[string]string{"team": "a"}, after.Metadata.Labels)
	assert.Equal(t, 40, after.Metadata.Priority)
	assert.True(t, before.Metadata.Created.Equal(after.Metadata.Created),
		"created %v became %v", before.Metadata.Created, after.Metadata.Created)
}

// TestExecuteIAMPolicyUpdate_MetadataOnlyKeepsSpec: a metadata update with
// no spec_yaml keeps the stored spec and created time.
func TestExecuteIAMPolicyUpdate_MetadataOnlyKeepsSpec(t *testing.T) {
	reg, storage, ctx, before := newStoredPolicyWithMetadata(t)

	_, err := reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
		"tenant_id": "t1", "name": "p1",
		"policy": map[string]interface{}{"description": "new description"},
	})
	require.NoError(t, err)

	after, err := storage.GetPolicy(ctx, "t1", "p1")
	require.NoError(t, err)
	assert.Equal(t, before.Spec, after.Spec)
	assert.Equal(t, "new description", after.Metadata.Description)
	assert.Equal(t, map[string]string{"team": "a"}, after.Metadata.Labels)
	assert.Equal(t, 40, after.Metadata.Priority)
	assert.True(t, before.Metadata.Created.Equal(after.Metadata.Created))
}

// TestExecuteIAMPolicyUpdate_ExplicitEmptyClears: an empty description,
// empty labels and priority 0 the request sends are stored as such, also
// over a spec_yaml document that sets them.
func TestExecuteIAMPolicyUpdate_ExplicitEmptyClears(t *testing.T) {
	document := `apiVersion: iam.quicbaas.automatethethings.com/v1
kind: Policy
metadata:
  name: p1
  description: document description
  priority: 9
  labels:
    doc: "yes"
spec:
  rules:
    - name: "write-docs"
      actions: ["write"]
      resources: ["documents"]
      effect: "allow"`
	for name, policy := range map[string]map[string]interface{}{
		"metadata only": {"description": "", "labels": map[string]interface{}{}, "priority": float64(0)},
		"with spec_yaml": {"description": "", "labels": map[string]interface{}{}, "priority": float64(0),
			"spec_yaml": document},
	} {
		t.Run(name, func(t *testing.T) {
			reg, storage, ctx, _ := newStoredPolicyWithMetadata(t)

			_, err := reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
				"tenant_id": "t1", "name": "p1", "policy": policy,
			})
			require.NoError(t, err)

			after, err := storage.GetPolicy(ctx, "t1", "p1")
			require.NoError(t, err)
			assert.Empty(t, after.Metadata.Description)
			assert.Empty(t, after.Metadata.Labels)
			assert.Zero(t, after.Metadata.Priority)
		})
	}
}

// TestExecuteIAMPolicyUpdate_DocumentMetadataBeatsStored: metadata the
// spec_yaml document sets wins over the stored value when the request does
// not send it.
func TestExecuteIAMPolicyUpdate_DocumentMetadataBeatsStored(t *testing.T) {
	reg, storage, ctx, _ := newStoredPolicyWithMetadata(t)
	document := `apiVersion: iam.quicbaas.automatethethings.com/v1
kind: Policy
metadata:
  name: p1
  description: document description
spec:
  rules:
    - name: "write-docs"
      actions: ["write"]
      resources: ["documents"]
      effect: "allow"`

	_, err := reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
		"tenant_id": "t1", "name": "p1",
		"policy": map[string]interface{}{"spec_yaml": document},
	})
	require.NoError(t, err)

	after, err := storage.GetPolicy(ctx, "t1", "p1")
	require.NoError(t, err)
	assert.Equal(t, "document description", after.Metadata.Description)
	assert.Equal(t, 40, after.Metadata.Priority)
}

// TestExecuteIAMPolicyUpdate_FlaggedRecordNeedsSpecYAML: a stored record
// that failed to load is refused a metadata-only update and never reaches
// the service's update; a spec_yaml repairs it.
func TestExecuteIAMPolicyUpdate_FlaggedRecordNeedsSpecYAML(t *testing.T) {
	var updated *iam.Policy
	iamSvc := &mockIAMService{
		getPolicyFunc: func(_ context.Context, req *service.GetPolicyRequest) (*service.GetPolicyResponse, error) {
			return &service.GetPolicyResponse{Policy: &iam.Policy{
				Metadata:  iam.PolicyMetadata{Name: req.Name, Tenant: req.TenantID},
				LoadError: &iam.StoredPolicyDecodeError{Reason: "unknown key"},
			}}, nil
		},
		updatePolicyFunc: func(_ context.Context, req *service.UpdatePolicyRequest) (*service.UpdatePolicyResponse, error) {
			updated = req.Policy
			return &service.UpdatePolicyResponse{Policy: req.Policy}, nil
		},
	}
	reg := newIAMTestRegistry(iamSvc)
	ctx := context.Background()

	_, err := reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
		"tenant_id": "t1", "name": "p1",
		"policy": map[string]interface{}{"description": "x"},
	})
	assert.True(t, errors.IsInvalidInput(err), "error = %v, want INVALID_INPUT", err)
	assert.Nil(t, updated, "a refused update reached the service")

	_, err = reg.executeIAMPolicyUpdate(ctx, map[string]interface{}{
		"tenant_id": "t1", "name": "p1",
		"policy": map[string]interface{}{"spec_yaml": sdkWriteDocsSpec},
	})
	require.NoError(t, err)
	require.NotNil(t, updated)
	assert.Nil(t, updated.LoadError)
	assert.Equal(t, "p1", updated.Metadata.Name)
	require.Len(t, updated.Spec.Rules, 1)
}
