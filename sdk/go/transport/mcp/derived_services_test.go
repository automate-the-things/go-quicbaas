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
	"context"
	"sync"
	"testing"
	"time"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/mark3labs/mcp-go/server/servertest"
	"google.golang.org/grpc"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/account"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/agents"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/attestation"
	dsclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/dynamicsecrets"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/embedding"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/messaging"
	osadmin "github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorageadmin"
	projectclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/project"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/prompt"
	ragclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/rag"
	registryclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/registry"
	schedclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/scheduler"
	sdlcclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
	servicesclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/services"
	sshclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/ssh"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// derivedToolCall is one call the derived-tool server answered.
type derivedToolCall struct {
	tool string
	args map[string]interface{}
}

// derivedToolServer is an in-process MCP server that registers every tool
// the node derives from the unary methods of its service descriptors, named
// as go-qrdb names them, and records each call.
type derivedToolServer struct {
	mu     sync.Mutex
	calls  []derivedToolCall
	answer func(tool string) *mcpgo.CallToolResult
}

// refuseDerivedTool answers a derived tool with the node's permission
// refusal.
func refuseDerivedTool(string) *mcpgo.CallToolResult {
	result := mcpgo.NewToolResultError("permission denied")
	result.StructuredContent = map[string]interface{}{"code": MCPPermissionDenied}
	return result
}

// newDerivedToolServer starts the server and returns a transport wired to
// it. answer, when nil, refuses every call.
func newDerivedToolServer(t *testing.T, answer func(tool string) *mcpgo.CallToolResult, descs ...*grpc.ServiceDesc) (*Transport, *derivedToolServer) {
	t.Helper()
	if answer == nil {
		answer = refuseDerivedTool
	}
	ds := &derivedToolServer{answer: answer}
	srv := mcpserver.NewMCPServer("DerivedToolServer", "1.0.0")
	for _, desc := range descs {
		for _, md := range desc.Methods {
			name := derivedToolName("/" + desc.ServiceName + "/" + md.MethodName)
			srv.AddTool(mcpgo.NewTool(name), func(_ context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
				ds.mu.Lock()
				ds.calls = append(ds.calls, derivedToolCall{tool: req.Params.Name, args: req.GetArguments()})
				ds.mu.Unlock()
				return ds.answer(req.Params.Name), nil
			})
		}
	}
	httpSrv := servertest.NewTestStreamableHTTPServer(srv)
	// Some derived tools' arguments carry a secret (#3153); the server is
	// plain http.
	tr, err := New(&transport.Config{Address: httpSrv.URL, Timeout: 5 * time.Second}, WithInsecurePlaintextCredentials())
	if err != nil {
		httpSrv.Close()
		t.Fatalf("new transport: %v", err)
	}
	t.Cleanup(func() {
		_ = tr.Close()
		httpSrv.Close()
	})
	return tr, ds
}

// takeCalls returns the calls recorded so far and forgets them.
func (ds *derivedToolServer) takeCalls() []derivedToolCall {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	calls := ds.calls
	ds.calls = nil
	return calls
}

// derivedServiceDescs are the gRPC services whose tools the node derives,
// by service name, for the services this transport serves on them.
var derivedServiceDescs = map[string]*grpc.ServiceDesc{
	pb.AccountService_ServiceDesc.ServiceName:        &pb.AccountService_ServiceDesc,
	pb.PromptService_ServiceDesc.ServiceName:         &pb.PromptService_ServiceDesc,
	pb.AgentCatalogService_ServiceDesc.ServiceName:   &pb.AgentCatalogService_ServiceDesc,
	pb.AttestationService_ServiceDesc.ServiceName:    &pb.AttestationService_ServiceDesc,
	pb.DynamicSecretsService_ServiceDesc.ServiceName: &pb.DynamicSecretsService_ServiceDesc,
	pb.EmbeddingService_ServiceDesc.ServiceName:      &pb.EmbeddingService_ServiceDesc,
	pb.MessagingService_ServiceDesc.ServiceName:      &pb.MessagingService_ServiceDesc,
	pb.ObjectStorageAdmin_ServiceDesc.ServiceName:    &pb.ObjectStorageAdmin_ServiceDesc,
	pb.ProjectService_ServiceDesc.ServiceName:        &pb.ProjectService_ServiceDesc,
	pb.RAGService_ServiceDesc.ServiceName:            &pb.RAGService_ServiceDesc,
	pb.RegistryService_ServiceDesc.ServiceName:       &pb.RegistryService_ServiceDesc,
	pb.SchedulerService_ServiceDesc.ServiceName:      &pb.SchedulerService_ServiceDesc,
	pb.SDLCService_ServiceDesc.ServiceName:           &pb.SDLCService_ServiceDesc,
	pb.SSHService_ServiceDesc.ServiceName:            &pb.SSHService_ServiceDesc,
	pb.ServicesService_ServiceDesc.ServiceName:       &pb.ServicesService_ServiceDesc,
}

// derivedVerbCase is one SDK verb of a derived service and a request it
// accepts.
type derivedVerbCase struct {
	service string
	method  string
	req     interface{}
}

// derivedVerbCases holds one case for every verb of every derived service.
var derivedVerbCases = []derivedVerbCase{
	{"quicbaas.Account", "Create", &account.CreateAccountRequest{TenantID: "t1", Provider: "anthropic", DisplayName: "a"}},
	{"quicbaas.Account", "Get", &account.GetAccountRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "List", &account.ListAccountsRequest{TenantID: "t1"}},
	{"quicbaas.Account", "Update", &account.UpdateAccountRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "Delete", &account.DeleteAccountRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "RotateCredential", &account.RotateCredentialRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "Revoke", &account.RevokeAccountRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "SetDefault", &account.SetDefaultAccountRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "Usage", &account.GetAccountUsageRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "Materialize", &account.MaterializeCredentialRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "ReserveSession", &account.ReserveSessionRequest{TenantID: "t1", AccountID: "acct-1"}},
	{"quicbaas.Account", "ReleaseSession", &account.ReleaseSessionRequest{TenantID: "t1", AccountID: "acct-1", ReservationID: "r-1"}},
	{"quicbaas.Prompts", "List", &prompt.ListRequest{TenantID: "t1"}},
	{"quicbaas.Prompts", "Get", &prompt.GetRequest{Address: prompt.Address{TenantID: "t1", Set: "s", Name: "n"}}},
	{"quicbaas.Prompts", "Effective", &prompt.Address{TenantID: "t1", Set: "s", Name: "n"}},
	{"quicbaas.Prompts", "Diff", &prompt.Address{TenantID: "t1", Set: "s", Name: "n"}},
	{"quicbaas.Prompts", "History", &prompt.Address{TenantID: "t1", Set: "s", Name: "n"}},
	{"quicbaas.Prompts", "Put", &prompt.PutRequest{Address: prompt.Address{TenantID: "t1", Set: "s", Name: "n"}, Content: "c"}},
	{"quicbaas.Prompts", "Rollback", &prompt.RollbackRequest{Address: prompt.Address{TenantID: "t1", Set: "s", Name: "n"}, ToVersion: 1}},
	{"quicbaas.Prompts", "Reset", &prompt.ResetRequest{Address: prompt.Address{TenantID: "t1", Set: "s", Name: "n"}}},
	{agents.ServiceName, "ListAgents", &agents.ListAgentsRequest{TenantID: "t1"}},
	{agents.ServiceName, "GetAgent", &agents.AgentRequest{TenantID: "t1", AgentID: "a-1"}},
	{agents.ServiceName, "CreateAgent", &agents.SaveAgentRequest{TenantID: "t1", Agent: &agents.Agent{}}},
	{agents.ServiceName, "UpdateAgent", &agents.SaveAgentRequest{TenantID: "t1", AgentID: "a-1", Agent: &agents.Agent{}}},
	{agents.ServiceName, "DeleteAgent", &agents.AgentRequest{TenantID: "t1", AgentID: "a-1"}},
	{agents.ServiceName, "AgentUsedBy", &agents.AgentRequest{TenantID: "t1", AgentID: "a-1"}},
	{agents.ServiceName, "ListPools", &agents.ListPoolsRequest{TenantID: "t1"}},
	{agents.ServiceName, "GetPool", &agents.PoolRequest{TenantID: "t1", PoolID: "p-1"}},
	{agents.ServiceName, "CreatePool", &agents.SavePoolRequest{TenantID: "t1", Pool: &agents.Pool{}}},
	{agents.ServiceName, "UpdatePool", &agents.SavePoolRequest{TenantID: "t1", PoolID: "p-1", Pool: &agents.Pool{}}},
	{agents.ServiceName, "DeletePool", &agents.PoolRequest{TenantID: "t1", PoolID: "p-1"}},
	{agents.ServiceName, "PoolUsedBy", &agents.PoolRequest{TenantID: "t1", PoolID: "p-1"}},
	{attestation.ServiceName, "Verify", &attestation.VerifyRequest{Format: "tpm2", ChainPEM: [][]byte{[]byte("pem")}}},
	{attestation.ServiceName, "VerifyChain", &attestation.VerifyChainRequest{ChainPEM: [][]byte{[]byte("pem")}}},
	{attestation.ServiceName, "AttestContainer", &attestation.AttestContainerRequest{Image: "registry.test/app:1"}},
	{attestation.ServiceName, "PutEndorsement", &attestation.PutEndorsementRequest{Name: "e", Kind: "ak-root"}},
	{attestation.ServiceName, "ListEndorsements", &attestation.ListEndorsementsRequest{Kind: "ak-root"}},
	{attestation.ServiceName, "DeleteEndorsement", &attestation.NameRequest{Name: "e"}},
	{attestation.ServiceName, "PutReferenceValues", &attestation.PutReferenceValuesRequest{Name: "golden", SignedCoRIM: []byte{0xd2}}},
	{attestation.ServiceName, "GetReferenceValues", &attestation.NameRequest{Name: "golden"}},
	{attestation.ServiceName, "ListReferenceValues", nil},
	{attestation.ServiceName, "DeleteReferenceValues", &attestation.NameRequest{Name: "golden"}},
	{attestation.ServiceName, "AppraiseQuote", &attestation.AppraiseQuoteRequest{Quote: []byte{1}}},
	{dynamicSecretsServiceName, "CreateRole", &dsclient.CreateRoleRequest{Name: "r", GeneratorType: "postgres", DefaultTTL: time.Hour, MaxTTL: time.Hour}},
	{dynamicSecretsServiceName, "GetRole", &dsclient.GetRoleRequest{Name: "r"}},
	{dynamicSecretsServiceName, "ListRoles", &dsclient.ListRolesRequest{Prefix: "db"}},
	{dynamicSecretsServiceName, "DeleteRole", &dsclient.DeleteRoleRequest{Name: "r"}},
	{dynamicSecretsServiceName, "GenerateCredential", &dsclient.GenerateCredentialRequest{RoleName: "r"}},
	{dynamicSecretsServiceName, "RenewLease", &dsclient.RenewLeaseRequest{LeaseID: "l", Increment: time.Hour}},
	{dynamicSecretsServiceName, "RevokeLease", &dsclient.RevokeLeaseRequest{LeaseID: "l"}},
	{dynamicSecretsServiceName, "ListLeases", &dsclient.ListLeasesRequest{}},
	{embeddingServiceName, "GenerateEmbedding", &embedding.GenerateEmbeddingRequest{Text: "t"}},
	{embeddingServiceName, "BatchGenerateEmbeddings", &embedding.BatchGenerateEmbeddingsRequest{Items: []*embedding.BatchEmbeddingItem{{ID: "1", Text: "t"}}}},
	{embeddingServiceName, "ListProviders", &embedding.ListProvidersRequest{}},
	{embeddingServiceName, "GetProviderInfo", &embedding.GetProviderInfoRequest{Provider: embedding.ProviderOllama}},
	{embeddingServiceName, "SetDefaultProvider", &embedding.SetDefaultProviderRequest{Provider: embedding.ProviderOllama}},
	{embeddingServiceName, "GetCacheStats", &embedding.GetEmbeddingCacheStatsRequest{}},
	{embeddingServiceName, "ClearCache", &embedding.ClearEmbeddingCacheRequest{}},
	{messagingServiceName, "CreateChannel", &messaging.CreateChannelRequest{Name: "c"}},
	{messagingServiceName, "DeleteChannel", &messaging.DeleteChannelRequest{Name: "c"}},
	{messagingServiceName, "GetChannel", &messaging.GetChannelRequest{Name: "c"}},
	{messagingServiceName, "ListChannels", &messaging.ListChannelsRequest{}},
	{messagingServiceName, "Subscribe", &messaging.SubscribeRequest{Channel: "c"}},
	{messagingServiceName, "Unsubscribe", &messaging.UnsubscribeRequest{SubscriptionID: "s"}},
	{messagingServiceName, "Publish", &messaging.PublishRequest{Channel: "c", Payload: []byte("p")}},
	{messagingServiceName, "PublishDelta", &messaging.PublishDeltaRequest{Channel: "c", Old: 1, New: 2}},
	{messagingServiceName, "WatchChannel", &messaging.WatchChannelRequest{KeyPrefix: "k"}},
	{messagingServiceName, "GetStats", nil},
	{messagingServiceName, "GetDedupStats", &messaging.GetDedupStatsRequest{Channel: "c"}},
	{messagingServiceName, "GetChannelStats", &messaging.GetChannelStatsRequest{Channel: "c"}},
	{objectStorageAdminServiceName, "CreateBackend", &osadmin.CreateBackendRequest{Name: "b"}},
	{objectStorageAdminServiceName, "UpdateBackend", &osadmin.UpdateBackendRequest{Name: "b"}},
	{objectStorageAdminServiceName, "DeleteBackend", &osadmin.DeleteBackendRequest{Name: "b"}},
	{objectStorageAdminServiceName, "SetBackendStatus", &osadmin.SetBackendStatusRequest{Name: "b", Enabled: true}},
	{objectStorageAdminServiceName, "GetStorageStats", &osadmin.GetStorageStatsRequest{IncludeBackends: true}},
	{objectStorageAdminServiceName, "RunGarbageCollection", &osadmin.RunGarbageCollectionRequest{DryRun: true}},
	{objectStorageAdminServiceName, "GetGarbageCollectionProgress", &osadmin.GetGarbageCollectionProgressRequest{OperationID: "op"}},
	{objectStorageAdminServiceName, "RepairObject", &osadmin.RepairObjectRequest{Key: "k"}},
	{objectStorageAdminServiceName, "CompactBackend", &osadmin.CompactBackendRequest{Name: "b"}},
	{"quicbaas.Project", "Create", &projectclient.CreateProjectRequest{TenantID: "t1", Name: "web"}},
	{"quicbaas.Project", "Get", &projectclient.GetProjectRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.Project", "GetByName", &projectclient.GetProjectByNameRequest{TenantID: "t1", Name: "web"}},
	{"quicbaas.Project", "Update", &projectclient.UpdateProjectRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.Project", "Delete", &projectclient.DeleteProjectRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.Project", "List", &projectclient.ListProjectsRequest{TenantID: "t1"}},
	{"quicbaas.Project", "GrantFleetNodeRole", &projectclient.GrantFleetNodeRoleRequest{TenantID: "t1", ProjectID: "p1", FleetNodeID: "n1", Role: "worker"}},
	{"quicbaas.Project", "RevokeFleetNodeRole", &projectclient.RevokeFleetNodeRoleRequest{TenantID: "t1", ProjectID: "p1", FleetNodeID: "n1"}},
	{"quicbaas.RAG", "Query", &ragclient.QueryRequest{Query: "q", Namespace: "code"}},
	{"quicbaas.RAG", "BuildContext", &ragclient.BuildContextRequest{Results: []ragclient.ResultInput{{Content: "c", Score: 0.5}}}},
	{schedclient.ServiceName, "CreateJob", &schedclient.CreateJobRequest{Name: "j", Handler: "h", Schedule: "@every 1m"}},
	{schedclient.ServiceName, "GetJob", &schedclient.GetJobRequest{JobID: 7}},
	{schedclient.ServiceName, "UpdateJob", &schedclient.UpdateJobRequest{JobID: 7, Name: "j"}},
	{schedclient.ServiceName, "DeleteJob", &schedclient.DeleteJobRequest{JobID: 7}},
	{schedclient.ServiceName, "ListJobs", &schedclient.ListJobsOptions{Limit: 5}},
	{schedclient.ServiceName, "TriggerJob", &schedclient.TriggerJobRequest{JobID: 7}},
	{schedclient.ServiceName, "PauseJob", &schedclient.PauseJobRequest{JobID: 7}},
	{schedclient.ServiceName, "ResumeJob", &schedclient.ResumeJobRequest{JobID: 7}},
	{schedclient.ServiceName, "CancelJob", &schedclient.CancelJobRequest{JobID: 7, Reason: "r"}},
	{schedclient.ServiceName, "GetJobHistory", &schedclient.GetJobHistoryRequest{JobID: 7}},
	{schedclient.ServiceName, "GetStatus", &schedclient.GetStatusRequest{}},
	{schedclient.ServiceName, "ListRemoteRuns", &schedclient.ListRemoteRunsRequest{Handlers: []string{"h"}}},
	{schedclient.ServiceName, "CompleteRemoteRun", &schedclient.CompleteRemoteRunRequest{Run: schedclient.RemoteRunRef{JobID: 7, Firing: time.Unix(1700000000, 0), StartedAt: time.Unix(1700000001, 0)}, Message: "ok"}},
	{schedclient.ServiceName, "RegisterNode", &schedclient.RegisterNodeRequest{Facts: schedclient.NodeFacts{NodeID: "n1"}, TTLSeconds: 30}},
	{schedclient.ServiceName, "RenewNode", &schedclient.NodeRequest{NodeID: "n1"}},
	{schedclient.ServiceName, "DeregisterNode", &schedclient.NodeRequest{NodeID: "n1"}},
	{schedclient.ServiceName, "GetNode", &schedclient.NodeRequest{NodeID: "n1"}},
	{schedclient.ServiceName, "ListNodes", &schedclient.ListNodesRequest{}},
	{schedclient.ServiceName, "CordonNode", &schedclient.NodeRequest{NodeID: "n1"}},
	{schedclient.ServiceName, "UncordonNode", &schedclient.NodeRequest{NodeID: "n1"}},
	{schedclient.ServiceName, "DrainNode", &schedclient.NodeRequest{NodeID: "n1"}},
	{schedclient.ServiceName, "Place", &schedclient.PlacementRequest{WorkloadID: "w1"}},
	{schedclient.ServiceName, "Release", &schedclient.WorkloadRequest{WorkloadID: "w1"}},
	{schedclient.ServiceName, "GetPlacement", &schedclient.WorkloadRequest{WorkloadID: "w1"}},
	{schedclient.ServiceName, "ListPlacements", &schedclient.PlacementFilter{}},
	{"quicbaas.SDLC", "Bind", &sdlcclient.BindRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.SDLC", "Unbind", &sdlcclient.UnbindRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.SDLC", "Binding", &sdlcclient.GetBindingRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.SDLC", "Delivery", &sdlcclient.GetDeliveryRequest{TenantID: "t1", TaskID: "task-1"}},
	{"quicbaas.SDLC", "ListForges", &sdlcclient.ListForgesRequest{}},
	{"quicbaas.SDLC", "Onboard", &sdlcclient.OnboardRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.SDLC", "OnboardRepo", &sdlcclient.RepoOnboardRequest{Repo: "o/r", Like: "p1"}},
	{"quicbaas.SDLC", "Conformance", &sdlcclient.ConformanceRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.SDLC", "OpenWork", &sdlcclient.OpenWorkRequest{TenantID: "t1", ProjectID: "p1"}},
	{"quicbaas.SDLC", "Reviewer", &sdlcclient.ReviewerRequest{TenantID: "t1", ProjectID: "p1", PullRequest: 3}},
	{"quicbaas.SDLC", "SetReviewer", &sdlcclient.SetReviewerRequest{TenantID: "t1", ProjectID: "p1", PullRequest: 3, Profile: "strict"}},
	{"quicbaas.SDLC", "ClearReviewer", &sdlcclient.ReviewerRequest{TenantID: "t1", ProjectID: "p1", PullRequest: 3}},
	{"quicbaas.SDLC", "AdoptIssue", &sdlcclient.AdoptIssueRequest{TenantID: "t1", ProjectID: "p1", Issue: 5}},
	{"quicbaas.SDLC", "WorkerImageStatus", &sdlcclient.WorkerImageStatusRequest{}},
	{"quicbaas.SDLC", "RefreshWorkerImage", &sdlcclient.RefreshWorkerImageRequest{}},
	{"quicbaas.SDLC", "FileIssue", &sdlcclient.FileIssueRequest{TenantID: "t1", ProjectID: "p1", Title: "t"}},
	{"quicbaas.SDLC", "Collaborators", &sdlcclient.CollaboratorsRequest{TenantID: "t1", ProjectID: "p1"}},
	{sshclient.ServiceName, sshclient.MethodGenerateKey, &sshclient.GenerateRequest{}},
	{sshclient.ServiceName, sshclient.MethodImportKey, &sshclient.ImportKeyRequest{}},
	{sshclient.ServiceName, sshclient.MethodGetKey, &sshclient.GetKeyRequest{}},
	{sshclient.ServiceName, sshclient.MethodListKeys, &sshclient.ListKeysRequest{}},
	{sshclient.ServiceName, sshclient.MethodDeleteKey, &sshclient.DeleteKeyRequest{}},
	{sshclient.ServiceName, sshclient.MethodExportPublicKey, &sshclient.ExportRequest{}},
	{sshclient.ServiceName, sshclient.MethodSignDigest, &sshclient.SignRequest{Name: "k", Digest: []byte("d")}},
	{sshclient.ServiceName, sshclient.MethodAddKnownHost, &sshclient.AddKnownHostRequest{}},
	{sshclient.ServiceName, sshclient.MethodListKnownHosts, &sshclient.ListKnownHostsRequest{}},
	{sshclient.ServiceName, sshclient.MethodRemoveKnownHost, &sshclient.RemoveKnownHostRequest{}},
	{sshclient.ServiceName, sshclient.MethodAddAuthorizedKey, &sshclient.AddAuthorizedKeyRequest{}},
	{sshclient.ServiceName, sshclient.MethodListAuthorizedKeys, &sshclient.ListAuthorizedKeysRequest{}},
	{sshclient.ServiceName, sshclient.MethodRemoveAuthorizedKey, &sshclient.RemoveAuthorizedKeyRequest{}},
	{sshclient.ServiceName, sshclient.MethodEmitAuthorizedKey, &sshclient.EmitRequest{}},
	{registryclient.ServiceName, "Register", &registryclient.RegisterRequest{Instance: registryclient.ServiceInstance{Service: "svc"}, TTLSeconds: 30}},
	{registryclient.ServiceName, "Renew", &registryclient.RenewRequest{LeaseID: 7}},
	{registryclient.ServiceName, "Deregister", &registryclient.DeregisterRequest{LeaseID: 7}},
	{registryclient.ServiceName, "Resolve", &registryclient.ResolveRequest{Service: "svc"}},
	{servicesclient.ServiceName, "Deploy", &servicesclient.DeployRequest{Manifest: &servicesclient.SignedManifest{Payload: []byte("m"), KeyID: "k", Signature: []byte("s")}}},
	{servicesclient.ServiceName, "Redeploy", &servicesclient.RedeployRequest{Release: &servicesclient.SignedRelease{Payload: []byte("m"), KeyID: "k", Signature: []byte("s")}}},
	{servicesclient.ServiceName, "Undeploy", &servicesclient.NameRequest{Name: "svc"}},
	{servicesclient.ServiceName, "Start", &servicesclient.NameRequest{Name: "svc"}},
	{servicesclient.ServiceName, "Stop", &servicesclient.NameRequest{Name: "svc"}},
	{servicesclient.ServiceName, "Resume", &servicesclient.NameRequest{Name: "svc"}},
	{servicesclient.ServiceName, "Restart", &servicesclient.NameRequest{Name: "svc"}},
}

// TestDerivedServices_CasesCoverEveryVerb keeps the cases and the served
// verbs in step, and pins every served verb to a unary method of a service
// whose tools the node derives.
func TestDerivedServices_CasesCoverEveryVerb(t *testing.T) {
	covered := make(map[string]map[string]bool)
	for _, c := range derivedVerbCases {
		d, ok := derivedServiceFor(c.service)
		if !ok {
			t.Fatalf("case %s.%s names no derived service", c.service, c.method)
		}
		if covered[d.name] == nil {
			covered[d.name] = make(map[string]bool)
		}
		covered[d.name][c.method] = true
	}
	for _, d := range derivedServices {
		for method, fullMethod := range d.methods {
			if !covered[d.name][method] {
				t.Errorf("%s.%s has no case", d.name, method)
			}
			if !isDerivedUnaryMethod(fullMethod) {
				t.Errorf("%s.%s calls %s, which is not a unary method of a derived service", d.name, method, fullMethod)
			}
		}
		if len(covered[d.name]) != len(d.methods) {
			t.Errorf("%s: %d cases for %d verbs", d.name, len(covered[d.name]), len(d.methods))
		}
	}
}

// isDerivedUnaryMethod reports whether fullMethod is a unary method of a
// service in derivedServiceDescs.
func isDerivedUnaryMethod(fullMethod string) bool {
	for _, desc := range derivedServiceDescs {
		for _, md := range desc.Methods {
			if "/"+desc.ServiceName+"/"+md.MethodName == fullMethod {
				return true
			}
		}
	}
	return false
}

// TestDerivedServices_EveryVerbCallsItsDerivedTool drives every verb through
// the transport and asserts it calls exactly the derived tool ToolName
// names, and that the node's refusal reaches the caller as forbidden.
func TestDerivedServices_EveryVerbCallsItsDerivedTool(t *testing.T) {
	descs := make([]*grpc.ServiceDesc, 0, len(derivedServiceDescs))
	for _, desc := range derivedServiceDescs {
		descs = append(descs, desc)
	}
	tr, ds := newDerivedToolServer(t, nil, descs...)
	for _, c := range derivedVerbCases {
		t.Run(c.service+"."+c.method, func(t *testing.T) {
			d, _ := derivedServiceFor(c.service)
			want := derivedToolName(d.methods[c.method])
			if got := ToolName(c.service, c.method); got != want {
				t.Errorf("ToolName = %q, want %q", got, want)
			}
			_, err := tr.Request(context.Background(), c.service, c.method, c.req)
			if !errors.IsForbidden(err) {
				t.Errorf("error = %v, want the node's refusal as forbidden", err)
			}
			calls := ds.takeCalls()
			if len(calls) != 1 || calls[0].tool != want {
				t.Fatalf("calls = %+v, want one call to %s", calls, want)
			}
		})
	}
}

// TestDerivedServices_UnservedVerbFailsFast asserts a verb with no derived
// tool is refused before any round trip.
func TestDerivedServices_UnservedVerbFailsFast(t *testing.T) {
	tr, ds := newDerivedToolServer(t, nil, &pb.AccountService_ServiceDesc)
	_, err := tr.Request(context.Background(), "quicbaas.Account", "NoSuchVerb", &account.GetAccountRequest{})
	if !errors.IsUnimplemented(err) {
		t.Errorf("error = %v, want unimplemented", err)
	}
	if calls := ds.takeCalls(); len(calls) != 0 {
		t.Errorf("calls = %+v, want none", calls)
	}
}

// TestDerivedServices_AccountGetRoundTrip sends the request message's
// protojson form as the tool's arguments and decodes the tool's protojson
// result into the SDK type.
func TestDerivedServices_AccountGetRoundTrip(t *testing.T) {
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{"account":{"id":"acct-1","tenantId":"t1","provider":"anthropic","displayName":"Main","isDefault":true}}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.AccountService_ServiceDesc)
	got, err := account.NewClient(tr).Get(context.Background(), "t1", "acct-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != "acct-1" || got.TenantID != "t1" || got.DisplayName != "Main" || !got.Default || got.Provider != "anthropic" {
		t.Errorf("account = %+v", got)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["tenantId"] != "t1" || calls[0].args["accountId"] != "acct-1" {
		t.Errorf("arguments = %v", calls[0].args)
	}
}

// TestDerivedServices_AgentsAnswerOfTheWrongShapeFails asserts the Agents
// service is declared and served on its derived tools, and that a tool
// answer the response message cannot hold is a failure.
func TestDerivedServices_AgentsAnswerOfTheWrongShapeFails(t *testing.T) {
	if !(&Transport{}).SupportsAgents() || !isMCPAgentsService(agents.ServiceName) || isMCPAgentsService("quicbaas.Fleet") {
		t.Fatal("service declaration")
	}
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{"agent":{"model":7}}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.AgentCatalogService_ServiceDesc)
	if _, err := agents.NewClient(tr).GetAgent(context.Background(), "t1", "a-1"); err == nil {
		t.Fatal("an answer of the wrong shape must be a failure")
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != "quicbaas_agents_v1_AgentCatalogService_GetAgent" {
		t.Errorf("calls = %+v", calls)
	}
}

// TestDerivedServices_AttestationVerifyRoundTrip asserts the attestation
// verbs are served on their derived tools: the binary chain travels as the
// request message's protojson (base64) and the tool's protojson answer
// decodes into the SDK response.
func TestDerivedServices_AttestationVerifyRoundTrip(t *testing.T) {
	if !isMCPAttestationService(attestation.ServiceName) || isMCPAttestationService("quicbaas.Fleet") {
		t.Fatal("service declaration")
	}
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{"valid":true,"format":"tpm2","chainValid":true,"reason":"ok"}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.AttestationService_ServiceDesc)
	out, err := tr.Request(context.Background(), attestation.ServiceName, "Verify", &attestation.VerifyRequest{
		Format: "tpm2", ChainPEM: [][]byte{[]byte("pem")},
	})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	got, ok := out.(*attestation.VerifyResponse)
	if !ok {
		t.Fatalf("response type = %T", out)
	}
	if !got.Valid || got.Format != "tpm2" || !got.ChainValid || got.Reason != "ok" {
		t.Errorf("response = %+v", got)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != "quicbaas_attestation_v1_AttestationService_Verify" {
		t.Fatalf("calls = %+v", calls)
	}
	chain, _ := calls[0].args["chainPem"].([]interface{})
	if calls[0].args["format"] != "tpm2" || len(chain) != 1 || chain[0] != "cGVt" {
		t.Errorf("arguments = %v", calls[0].args)
	}
}

// TestDerivedServices_DynamicSecretsGenerateRoundTrip asserts the dynamic
// secrets verbs are served on their derived tools: the TTL travels as the
// request message's protojson duration and the tool's answer decodes into
// the SDK response.
func TestDerivedServices_DynamicSecretsGenerateRoundTrip(t *testing.T) {
	if !isMCPDynamicSecretsService(dynamicSecretsServiceName) || isMCPDynamicSecretsService("quicbaas.Secrets") {
		t.Fatal("service declaration")
	}
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{"leaseId":"l-1"}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.DynamicSecretsService_ServiceDesc)
	out, err := tr.Request(context.Background(), dynamicSecretsServiceName, "GenerateCredential",
		&dsclient.GenerateCredentialRequest{RoleName: "r", TTL: 30 * time.Minute})
	if err != nil {
		t.Fatalf("GenerateCredential: %v", err)
	}
	got, ok := out.(*dsclient.GenerateCredentialResponse)
	if !ok {
		t.Fatalf("response type = %T", out)
	}
	if got.LeaseID != "l-1" {
		t.Errorf("response = %+v", got)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.DynamicSecretsService_GenerateCredential_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["roleName"] != "r" || calls[0].args["ttl"] != "1800s" {
		t.Errorf("arguments = %v", calls[0].args)
	}
}

// TestDerivedServices_EmbeddingGenerateRoundTrip asserts the embedding verbs
// are served on their derived tools and the vector decodes into the SDK
// response.
func TestDerivedServices_EmbeddingGenerateRoundTrip(t *testing.T) {
	if !isMCPEmbeddingService(embeddingServiceName) || isMCPEmbeddingService("quicbaas.EmbeddingService") {
		t.Fatal("service declaration")
	}
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{"embedding":[0.5,1.5]}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.EmbeddingService_ServiceDesc)
	out, err := tr.Request(context.Background(), embeddingServiceName, "GenerateEmbedding",
		&embedding.GenerateEmbeddingRequest{Text: "hello"})
	if err != nil {
		t.Fatalf("GenerateEmbedding: %v", err)
	}
	got, ok := out.(*embedding.GenerateEmbeddingResponse)
	if !ok {
		t.Fatalf("response type = %T", out)
	}
	if len(got.Embedding) != 2 || got.Embedding[0] != 0.5 || got.Embedding[1] != 1.5 {
		t.Errorf("response = %+v", got)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.EmbeddingService_EmbeddingGenerate_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["text"] != "hello" {
		t.Errorf("arguments = %v", calls[0].args)
	}
}

// TestDerivedServices_MessagingPublishRoundTrip asserts the messaging verbs
// are served on their derived tools: the payload travels as the request
// message's protojson (base64) and a void verb answers nil.
func TestDerivedServices_MessagingPublishRoundTrip(t *testing.T) {
	if !isMCPMessagingService(messagingServiceName) || isMCPMessagingService("quicbaas.MessagingAdmin") {
		t.Fatal("service declaration")
	}
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.MessagingService_ServiceDesc)
	if err := messaging.NewClient(tr).Publish(context.Background(), &messaging.PublishRequest{
		Channel: "events", Payload: []byte("hi"),
	}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.MessagingService_Publish_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["channel"] != "events" || calls[0].args["payload"] != "aGk=" {
		t.Errorf("arguments = %v", calls[0].args)
	}
}

// TestDerivedServices_ObjectStorageAdminSetStatusRoundTrip asserts the object
// storage administration verbs are served on their derived tools.
func TestDerivedServices_ObjectStorageAdminSetStatusRoundTrip(t *testing.T) {
	if !isMCPObjectStorageAdminService(objectStorageAdminServiceName) || isMCPObjectStorageAdminService("quicbaas.ObjectStorage") {
		t.Fatal("service declaration")
	}
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{"success":true}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.ObjectStorageAdmin_ServiceDesc)
	if _, err := tr.Request(context.Background(), objectStorageAdminServiceName, "SetBackendStatus",
		&osadmin.SetBackendStatusRequest{Name: "cold", Enabled: true}); err != nil {
		t.Fatalf("SetBackendStatus: %v", err)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.ObjectStorageAdmin_SetBackendStatus_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["name"] != "cold" || calls[0].args["enabled"] != true {
		t.Errorf("arguments = %v", calls[0].args)
	}
}

// TestDerivedServices_RegistryAndServicesRoundTrip asserts the registry and
// service plane verbs are served on their derived tools: a lease ID travels
// as the protojson decimal string and a signed manifest's bytes as base64.
func TestDerivedServices_RegistryAndServicesRoundTrip(t *testing.T) {
	if !isMCPRegistryService(registryclient.ServiceName) || !isMCPServicesService(servicesclient.ServiceName) {
		t.Fatal("service declaration")
	}
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.RegistryService_ServiceDesc, &pb.ServicesService_ServiceDesc)
	if _, err := tr.Request(context.Background(), registryclient.ServiceName, "Renew",
		&registryclient.RenewRequest{LeaseID: 9007199254740993}); err != nil {
		t.Fatalf("Renew: %v", err)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.RegistryService_Renew_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["leaseId"] != "9007199254740993" {
		t.Errorf("arguments = %v", calls[0].args)
	}
	if _, err := tr.Request(context.Background(), servicesclient.ServiceName, "Deploy", &servicesclient.DeployRequest{
		Manifest: &servicesclient.SignedManifest{Payload: []byte("m"), KeyID: "k", Signature: []byte("s")},
	}); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	calls = ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.ServicesService_Deploy_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	manifest, _ := calls[0].args["manifest"].(map[string]interface{})
	if manifest["payload"] != "bQ==" || manifest["keyId"] != "k" {
		t.Errorf("arguments = %v", calls[0].args)
	}
}

// TestDerivedServices_ProjectRoundTrip asserts the Project verbs are served
// on their derived tools: a role grant crosses as the request message's
// protojson form, and a project read decodes into the SDK type.
func TestDerivedServices_ProjectRoundTrip(t *testing.T) {
	answer := func(tool string) *mcpgo.CallToolResult {
		if tool == derivedToolName(pb.ProjectService_GetProject_FullMethodName) {
			return mcpgo.NewToolResultText(`{"project":{"id":"p1","tenantId":"t1","name":"web","gitRepoUrl":"https://example.com/r.git"}}`)
		}
		return mcpgo.NewToolResultText(`{}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.ProjectService_ServiceDesc)
	if _, err := projectclient.NewClient(tr).GrantFleetNodeRole(context.Background(), &projectclient.GrantFleetNodeRoleRequest{
		TenantID: "t1", ProjectID: "p1", FleetNodeID: "n1", Role: projectclient.ProjectRoleWorker,
	}); err != nil {
		t.Fatalf("GrantFleetNodeRole: %v", err)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.ProjectService_GrantFleetNodeRole_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["projectId"] != "p1" || calls[0].args["nodeId"] != "n1" || calls[0].args["role"] != "worker" {
		t.Errorf("arguments = %v", calls[0].args)
	}
	got, err := projectclient.NewClient(tr).Get(context.Background(), "t1", "p1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != "p1" || got.TenantID != "t1" || got.Name != "web" || got.Git.RepoURL != "https://example.com/r.git" {
		t.Errorf("project = %+v", got)
	}
}

// TestDerivedServices_RAGQueryRoundTrip asserts RAG's Query is served on
// its derived tool: an explicit zero threshold crosses as min_score 0 (an
// omitted one does not cross, so the node applies its default), and the
// answer decodes into the SDK type with its citations.
func TestDerivedServices_RAGQueryRoundTrip(t *testing.T) {
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{"context":"the close chunk","tokens":3,"resultCount":1,"citations":[{"filePath":"close.go","startLine":3,"endLine":9,"score":0.9}]}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.RAGService_ServiceDesc)
	client := ragclient.NewClient(tr)
	resp, err := client.Query(context.Background(), &ragclient.QueryRequest{Query: "q", Namespace: "code", MinScoreSet: true})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.RAGService_Query_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if v, ok := calls[0].args["minScore"]; !ok || v != float64(0) {
		t.Errorf("arguments = %v, want minScore 0", calls[0].args)
	}
	if resp.ResultCount != 1 || resp.Context != "the close chunk" || len(resp.Citations) != 1 || resp.Citations[0].FilePath != "close.go" {
		t.Errorf("response = %+v", resp)
	}
	if _, err := client.Query(context.Background(), &ragclient.QueryRequest{Query: "q", Namespace: "code"}); err != nil {
		t.Fatalf("Query: %v", err)
	}
	calls = ds.takeCalls()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if _, ok := calls[0].args["minScore"]; ok {
		t.Errorf("arguments = %v, want no minScore", calls[0].args)
	}
}

// TestDerivedServices_SchedulerRoundTrip asserts the scheduler's job and
// placement verbs are served on their derived tools: a job ID crosses as the
// protojson decimal string and a fetched job decodes into the SDK type.
func TestDerivedServices_SchedulerRoundTrip(t *testing.T) {
	answer := func(tool string) *mcpgo.CallToolResult {
		if tool == derivedToolName(pb.SchedulerService_GetJob_FullMethodName) {
			return mcpgo.NewToolResultText(`{"job":{"id":"9007199254740993","name":"nightly","handler":"backup"}}`)
		}
		if tool == derivedToolName(pb.SchedulerService_CordonNode_FullMethodName) {
			return mcpgo.NewToolResultText(`{"node":{"facts":{"nodeId":"n1"}}}`)
		}
		return mcpgo.NewToolResultText(`{}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.SchedulerService_ServiceDesc)
	job, err := schedclient.NewClient(tr).GetJob(context.Background(), 9007199254740993)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.SchedulerService_GetJob_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["jobId"] != "9007199254740993" {
		t.Errorf("arguments = %v", calls[0].args)
	}
	if job == nil || job.JobID != 9007199254740993 || job.Name != "nightly" || job.Handler != "backup" {
		t.Errorf("job = %+v", job)
	}
	if _, err := schedclient.NewClient(tr).CordonNode(context.Background(), "n1"); err != nil {
		t.Fatalf("CordonNode: %v", err)
	}
	calls = ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.SchedulerService_CordonNode_FullMethodName) || calls[0].args["nodeId"] != "n1" {
		t.Errorf("calls = %+v", calls)
	}
}

// TestDerivedServices_SDLCRoundTrip asserts the SDLC verbs are served on
// their derived tools: the forge listing decodes into the SDK envelope in the
// node's order, and a reviewer override crosses as the request message.
func TestDerivedServices_SDLCRoundTrip(t *testing.T) {
	answer := func(tool string) *mcpgo.CallToolResult {
		if tool == derivedToolName(pb.SDLCService_ListForges_FullMethodName) {
			return mcpgo.NewToolResultText(`{"forges":["gitea","github"]}`)
		}
		return mcpgo.NewToolResultText(`{}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.SDLCService_ServiceDesc)
	resp, err := tr.Request(context.Background(), "quicbaas.SDLC", "ListForges", &sdlcclient.ListForgesRequest{})
	if err != nil {
		t.Fatalf("ListForges: %v", err)
	}
	forges, ok := resp.(*sdlcclient.ListForgesResponse)
	if !ok || len(forges.Forges) != 2 || forges.Forges[0] != "gitea" || forges.Forges[1] != "github" {
		t.Errorf("forges = %#v", resp)
	}
	if calls := ds.takeCalls(); len(calls) != 1 || calls[0].tool != derivedToolName(pb.SDLCService_ListForges_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if _, err := tr.Request(context.Background(), "quicbaas.SDLC", "SetReviewer", &sdlcclient.SetReviewerRequest{
		TenantID: "t1", ProjectID: "p1", PullRequest: 3, Profile: "strict",
	}); err != nil {
		t.Fatalf("SetReviewer: %v", err)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.SDLCService_SetReviewerOverride_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["projectId"] != "p1" || calls[0].args["profile"] != "strict" {
		t.Errorf("arguments = %v", calls[0].args)
	}
}

// TestDerivedServices_SSHSignRoundTrip asserts the SSH verbs are served on
// their derived tools: a digest to sign crosses as the protojson base64 of
// its bytes with its algorithm, and the signature decodes into the SDK type.
func TestDerivedServices_SSHSignRoundTrip(t *testing.T) {
	answer := func(string) *mcpgo.CallToolResult {
		return mcpgo.NewToolResultText(`{"format":"rsa-sha2-512","blob":"c2ln"}`)
	}
	tr, ds := newDerivedToolServer(t, answer, &pb.SSHService_ServiceDesc)
	resp, err := tr.Request(context.Background(), sshclient.ServiceName, sshclient.MethodSignDigest, &sshclient.SignRequest{
		Scope: "user", Owner: "alice", Name: "laptop", Digest: []byte("digest"), Algorithm: "rsa-sha2-512",
	})
	if err != nil {
		t.Fatalf("SignDigest: %v", err)
	}
	calls := ds.takeCalls()
	if len(calls) != 1 || calls[0].tool != derivedToolName(pb.SSHService_SignSSHDigest_FullMethodName) {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].args["digest"] != "ZGlnZXN0" || calls[0].args["algorithm"] != "rsa-sha2-512" || calls[0].args["name"] != "laptop" {
		t.Errorf("arguments = %v", calls[0].args)
	}
	sig, ok := resp.(*sshclient.SignResponse)
	if !ok || string(sig.Blob) != "sig" || sig.Format != "rsa-sha2-512" {
		t.Errorf("response = %#v", resp)
	}
}
