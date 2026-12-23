//go:build integration

package iaccontract

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"testing"
	"time"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/project"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/spend"
)

const (
	skipFleetNode = "must name a fleet node, which the table does not register"
	skipAgent     = "must name a registered agent or pool, which the table does not create"
	skipWorkflow  = "must name a registered workflow, which the table does not register"
	skipKMSKey    = "must name a KMS key, which the table does not create"
	skipManaged   = "needs a workspace provisioner and excludes a workspace path"
	skipSecret    = "must name a tenant secret, which the table does not create; never stored"
)

var projectKind = Kind{
	Name:          "project",
	Request:       reflect.TypeOf(project.CreateProjectRequest{}),
	UpdateRequest: reflect.TypeOf(project.UpdateProjectRequest{}),
	Read:          reflect.TypeOf(project.ProjectInfo{}),
	Noun:          "project",
	Scope:         "TenantID",
	IDPath:        "ID",
	Fields: []Field{
		{Name: "TenantID", Value: Tenant, Update: Tenant},
		{Name: "Name", Value: Name, Update: Renamed, EmbeddedNoUpdate: "a rename needs a guarded store transaction, which the embedded server's store does not have"},
		{Name: "Description", Value: "iac project", Update: "iac project updated"},
		{Name: "WorkspaceFleetNodeID", Read: "Workspace.FleetNodeID", Value: "iac-node-a", Update: "iac-node-b"},
		{Name: "WorkspacePath", Read: "Workspace.Path", Value: "/srv/iac/a", Update: "/srv/iac/b"},
		{Name: "HostAffinity", Skip: skipFleetNode},
		{Name: "DefaultLeadAgent", Skip: skipAgent},
		{Name: "GitRepoURL", Read: "Git.RepoURL", Value: "https://git.example.com/iac/a.git", Update: "https://git.example.com/iac/b.git"},
		{Name: "GitDefaultBranch", Read: "Git.DefaultBranch", Value: "main", Update: "develop"},
		{Name: "Spend",
			Value:  spend.Limits{Windows: []spend.Window{{Name: "daily", Size: 24 * time.Hour, MaxTokens: 1000}}},
			Update: spend.Limits{Windows: []spend.Window{{Name: "daily", Size: 24 * time.Hour, MaxTokens: 2000}}}},
		{Name: "GPUMinutes", Read: "Quotas.GPUMinutes", Value: int64(60), Update: int64(120)},
		{Name: "MaxConcurrency", Read: "Quotas.MaxConcurrency", Value: 2, Update: 3},
		{Name: "Metadata", Value: map[string]string{"team": "a"}, Update: map[string]string{"team": "b"}},
		{Name: "DefaultWorkflow", Skip: skipWorkflow},
		{Name: "Autonomous", Value: true, Update: false},
		{Name: "ContextRepos",
			Value:  []project.ContextRepo{{Name: "docs", RepoURL: "https://git.example.com/iac/docs.git", Ref: "main"}},
			Update: []project.ContextRepo{{Name: "docs", RepoURL: "https://git.example.com/iac/docs.git", Ref: "v1"}}},
		{Name: "GitAuthorName", Read: "Git.Author.Name", Value: "IaC Bot", Update: "IaC Bot 2"},
		{Name: "GitAuthorEmail", Read: "Git.Author.Email", Value: "iac@example.com", Update: "iac2@example.com"},
		{Name: "GitSigningEnabled", Read: "Git.Signing.Enabled", Skip: skipKMSKey},
		{Name: "GitSigningAlgorithm", Read: "Git.Signing.Algorithm", Skip: skipKMSKey},
		{Name: "GitSigningKeyName", Read: "Git.Signing.Key.Name", Skip: skipKMSKey},
		{Name: "GitSigningKeyScope", Read: "Git.Signing.Key.Scope", Skip: skipKMSKey},
		{Name: "GitSigningKeyOwner", Read: "Git.Signing.Key.Owner", Skip: skipKMSKey},
		{Name: "GitSSHKeyName", Read: "Git.SSHKey.Name", Skip: skipKMSKey},
		{Name: "GitSSHKeyScope", Read: "Git.SSHKey.Scope", Skip: skipKMSKey},
		{Name: "GitSSHKeyOwner", Read: "Git.SSHKey.Owner", Skip: skipKMSKey},
		// The ephemeral tier is the only one a tmpfs size is valid on, so
		// the tier is written again unchanged and the size carries the
		// update.
		{Name: "WorkspaceTier", Read: "Storage.WorkspaceTier", Value: project.WorkspaceTierEphemeral, Update: project.WorkspaceTierEphemeral},
		{Name: "WorkspaceTmpfsMB", Read: "Storage.WorkspaceTmpfsMB", Value: 64, Update: 128},
		{Name: "ContainerMemoryMB", Read: "Storage.ContainerMemoryMB", Value: 512, Update: 1024},
		{Name: "SessionRotation", Value: project.SessionRotationFresh, Update: project.SessionRotationResume},
		{Name: "WorkspaceManaged", Read: "Provisioning.Managed", Skip: skipManaged},
		{Name: "GitCredentialSecretRef", Read: NotStored, Skip: skipSecret},
		{Name: "GitCredentialUsername", Read: NotStored, Skip: skipSecret},
	},
	ReadOnly: []string{
		"CreatedAt", "UpdatedAt", "Parked", "ParkedAt", "ParkedBy",
		"Git.CurrentSHA", "Git.Signing.Retired", "Provisioning.State",
		"Provisioning.Error", "Provisioning.UpdatedAt", "Permissions",
	},
	UpdateOnly: map[string]string{
		"ProjectID":                "the key the update addresses",
		"ClearDescription":         "a clear flag; the description update is driven by value",
		"GitCurrentSHA":            "the checkout's current commit, set by the workspace, read only to a provider",
		"FleetNodeRoles":           "fleet node grants, which name fleet nodes the table does not register",
		"ClearDefaultWorkflow":     "a clear flag for a skipped field",
		"Parked":                   "park and resume are their own verbs",
		"ClearContextRepos":        "a clear flag; the context repos update is driven by value",
		"GitSigningRetireKeyName":  "key retirement names a KMS key the table does not create",
		"GitSigningRetireKeyScope": "key retirement names a KMS key the table does not create",
		"GitSigningRetireKeyOwner": "key retirement names a KMS key the table does not create",
		"GitSigningRetiredAt":      "key retirement names a KMS key the table does not create",
	},
	CLI: CLIOps{
		Create: func(_ *testing.T, tenant string, req any) []string {
			return append([]string{"project", "create", "--tenant", tenant, "--output", "json"}, projectFlags(req.(*project.CreateProjectRequest))...)
		},
		Update: func(_ *testing.T, tenant, id string, req any) []string {
			return append([]string{"project", "update", id, "--tenant", tenant, "--output", "json"}, projectFlags(req.(*project.CreateProjectRequest))...)
		},
		Get: func(tenant, id string) []string {
			return []string{"project", "get", id, "--tenant", tenant, "--output", "json"}
		},
		GetByName: func(tenant, name string) []string {
			return []string{"project", "get", "--name", name, "--tenant", tenant, "--output", "json"}
		},
		Delete: func(tenant, id string) []string {
			return []string{"project", "delete", id, "--tenant", tenant}
		},
	},
	SDK: SDKOps{
		Create: func(ctx context.Context, c quicbaas.Client, _ string, req any) (any, error) {
			return c.Project().Create(ctx, req.(*project.CreateProjectRequest))
		},
		Get: func(ctx context.Context, c quicbaas.Client, tenant, id string) (any, error) {
			return c.Project().Get(ctx, tenant, id)
		},
		GetByName: func(ctx context.Context, c quicbaas.Client, tenant, name string) (any, error) {
			return c.Project().GetByName(ctx, tenant, name)
		},
		Update: func(ctx context.Context, c quicbaas.Client, tenant, id string, req any) (any, error) {
			r := req.(*project.UpdateProjectRequest)
			r.TenantID, r.ProjectID = tenant, id
			return c.Project().Update(ctx, r)
		},
		Delete: func(ctx context.Context, c quicbaas.Client, tenant, id string) error {
			return c.Project().Delete(ctx, tenant, id)
		},
	},
}

// projectFlags renders the fields the table writes as the flags project
// create and project update share.
func projectFlags(r *project.CreateProjectRequest) []string {
	args := []string{
		"--name", r.Name,
		"--description", r.Description,
		"--workspace-node", r.WorkspaceFleetNodeID,
		"--workspace-path", r.WorkspacePath,
		"--git-repo", r.GitRepoURL,
		"--git-branch", r.GitDefaultBranch,
		"--gpu-minutes", strconv.FormatInt(r.GPUMinutes, 10),
		"--max-concurrency", strconv.Itoa(r.MaxConcurrency),
		"--autonomous=" + strconv.FormatBool(r.Autonomous),
		"--git-author-name", r.GitAuthorName,
		"--git-author-email", r.GitAuthorEmail,
		"--workspace-tier", string(r.WorkspaceTier),
		"--workspace-tmpfs-mb", strconv.Itoa(r.WorkspaceTmpfsMB),
		"--container-memory-mb", strconv.Itoa(r.ContainerMemoryMB),
		"--session-rotation", string(r.SessionRotation),
	}
	for _, w := range r.Spend.Windows {
		args = append(args, "--spend-window", fmt.Sprintf("name=%s,size=%s,tokens=%d", w.Name, w.Size, w.MaxTokens))
	}
	for _, c := range r.ContextRepos {
		args = append(args, "--context-repo", fmt.Sprintf("name=%s,url=%s,ref=%s", c.Name, c.RepoURL, c.Ref))
	}
	keys := make([]string, 0, len(r.Metadata))
	for k := range r.Metadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--metadata", k+"="+r.Metadata[k])
	}
	return args
}
