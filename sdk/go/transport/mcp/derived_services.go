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

// derived_services.go serves a module service's SDK verbs on the MCP tools
// the node derives from the service's unary gRPC methods. The request is
// converted exactly as the gRPC transport converts it (grpcverbs): the gRPC
// transport's per-service conversion runs on a client connection whose
// unary calls are the derived tools (derivedConn), so both transports send
// the same request messages and read the same responses.

package mcp

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	sshclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/ssh"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	// The gRPC transport registers the conversions grpcverbs serves.
	_ "github.com/jeremyhahn/go-quicbaas/sdk/go/transport/grpc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/internal/grpcverbs"
)

// derivedService is one module service whose SDK verbs are served on the
// node's derived tools: the predicate on the SDK service name, and the full
// gRPC method each SDK verb calls.
type derivedService struct {
	name    string
	matches func(service string) bool
	methods map[string]string
}

// derivedServices are the module services served on derived tools.
var derivedServices = []derivedService{
	{name: "account", matches: isMCPAccountService, methods: map[string]string{
		"Create":           pb.AccountService_CreateAccount_FullMethodName,
		"Get":              pb.AccountService_GetAccount_FullMethodName,
		"List":             pb.AccountService_ListAccounts_FullMethodName,
		"Update":           pb.AccountService_UpdateAccount_FullMethodName,
		"Delete":           pb.AccountService_DeleteAccount_FullMethodName,
		"RotateCredential": pb.AccountService_RotateAccountCredential_FullMethodName,
		"Revoke":           pb.AccountService_RevokeAccount_FullMethodName,
		"SetDefault":       pb.AccountService_SetDefaultAccount_FullMethodName,
		"Usage":            pb.AccountService_GetAccountUsage_FullMethodName,
		"Materialize":      pb.AccountService_MaterializeAccountCredential_FullMethodName,
		"ReserveSession":   pb.AccountService_ReserveAccountSession_FullMethodName,
		"ReleaseSession":   pb.AccountService_ReleaseAccountSession_FullMethodName,
	}},
	{name: "prompt", matches: isMCPPromptsService, methods: map[string]string{
		"List":      pb.PromptService_ListPrompts_FullMethodName,
		"Get":       pb.PromptService_GetPrompt_FullMethodName,
		"Effective": pb.PromptService_GetEffectivePrompt_FullMethodName,
		"Diff":      pb.PromptService_DiffPrompt_FullMethodName,
		"History":   pb.PromptService_GetPromptHistory_FullMethodName,
		"Put":       pb.PromptService_PutPrompt_FullMethodName,
		"Rollback":  pb.PromptService_RollbackPrompt_FullMethodName,
		"Reset":     pb.PromptService_ResetPrompt_FullMethodName,
	}},
	{name: "agents", matches: isMCPAgentsService, methods: map[string]string{
		"ListAgents":  pb.AgentCatalogService_ListAgents_FullMethodName,
		"GetAgent":    pb.AgentCatalogService_GetAgent_FullMethodName,
		"CreateAgent": pb.AgentCatalogService_CreateAgent_FullMethodName,
		"UpdateAgent": pb.AgentCatalogService_UpdateAgent_FullMethodName,
		"DeleteAgent": pb.AgentCatalogService_DeleteAgent_FullMethodName,
		"AgentUsedBy": pb.AgentCatalogService_AgentUsedBy_FullMethodName,
		"ListPools":   pb.AgentCatalogService_ListAgentPools_FullMethodName,
		"GetPool":     pb.AgentCatalogService_GetAgentPool_FullMethodName,
		"CreatePool":  pb.AgentCatalogService_CreateAgentPool_FullMethodName,
		"UpdatePool":  pb.AgentCatalogService_UpdateAgentPool_FullMethodName,
		"DeletePool":  pb.AgentCatalogService_DeleteAgentPool_FullMethodName,
		"PoolUsedBy":  pb.AgentCatalogService_AgentPoolUsedBy_FullMethodName,
	}},
	{name: "attestation", matches: isMCPAttestationService, methods: map[string]string{
		"Verify":                pb.AttestationService_Verify_FullMethodName,
		"VerifyChain":           pb.AttestationService_VerifyChain_FullMethodName,
		"AttestContainer":       pb.AttestationService_AttestContainer_FullMethodName,
		"PutEndorsement":        pb.AttestationService_PutEndorsement_FullMethodName,
		"ListEndorsements":      pb.AttestationService_ListEndorsements_FullMethodName,
		"DeleteEndorsement":     pb.AttestationService_DeleteEndorsement_FullMethodName,
		"PutReferenceValues":    pb.AttestationService_PutReferenceValues_FullMethodName,
		"GetReferenceValues":    pb.AttestationService_GetReferenceValues_FullMethodName,
		"ListReferenceValues":   pb.AttestationService_ListReferenceValues_FullMethodName,
		"DeleteReferenceValues": pb.AttestationService_DeleteReferenceValues_FullMethodName,
		"AppraiseQuote":         pb.AttestationService_AppraiseQuote_FullMethodName,
	}},
	{name: "dynamicsecrets", matches: isMCPDynamicSecretsService, methods: map[string]string{
		"CreateRole":         pb.DynamicSecretsService_CreateRole_FullMethodName,
		"GetRole":            pb.DynamicSecretsService_GetRole_FullMethodName,
		"ListRoles":          pb.DynamicSecretsService_ListRoles_FullMethodName,
		"DeleteRole":         pb.DynamicSecretsService_DeleteRole_FullMethodName,
		"GenerateCredential": pb.DynamicSecretsService_GenerateCredential_FullMethodName,
		"RenewLease":         pb.DynamicSecretsService_RenewLease_FullMethodName,
		"RevokeLease":        pb.DynamicSecretsService_RevokeLease_FullMethodName,
		"ListLeases":         pb.DynamicSecretsService_ListLeases_FullMethodName,
	}},
	{name: "embedding", matches: isMCPEmbeddingService, methods: map[string]string{
		"GenerateEmbedding":       pb.EmbeddingService_EmbeddingGenerate_FullMethodName,
		"BatchGenerateEmbeddings": pb.EmbeddingService_EmbeddingBatchGenerate_FullMethodName,
		"ListProviders":           pb.EmbeddingService_EmbeddingListProviders_FullMethodName,
		"GetProviderInfo":         pb.EmbeddingService_EmbeddingGetProviderInfo_FullMethodName,
		"SetDefaultProvider":      pb.EmbeddingService_EmbeddingSetDefaultProvider_FullMethodName,
		"GetCacheStats":           pb.EmbeddingService_EmbeddingGetCacheStats_FullMethodName,
		"ClearCache":              pb.EmbeddingService_EmbeddingClearCache_FullMethodName,
	}},
	{name: "messaging", matches: isMCPMessagingService, methods: map[string]string{
		"CreateChannel":   pb.MessagingService_CreateChannel_FullMethodName,
		"DeleteChannel":   pb.MessagingService_DeleteChannel_FullMethodName,
		"GetChannel":      pb.MessagingService_GetChannel_FullMethodName,
		"ListChannels":    pb.MessagingService_ListChannels_FullMethodName,
		"Subscribe":       pb.MessagingService_Subscribe_FullMethodName,
		"Unsubscribe":     pb.MessagingService_Unsubscribe_FullMethodName,
		"Publish":         pb.MessagingService_Publish_FullMethodName,
		"PublishDelta":    pb.MessagingService_PublishDelta_FullMethodName,
		"WatchChannel":    pb.MessagingService_WatchChannel_FullMethodName,
		"GetStats":        pb.MessagingService_GetStats_FullMethodName,
		"GetDedupStats":   pb.MessagingService_GetDedupStats_FullMethodName,
		"GetChannelStats": pb.MessagingService_GetChannelStats_FullMethodName,
	}},
	{name: "objectstorageadmin", matches: isMCPObjectStorageAdminService, methods: map[string]string{
		"CreateBackend":                pb.ObjectStorageAdmin_CreateBackend_FullMethodName,
		"UpdateBackend":                pb.ObjectStorageAdmin_UpdateBackend_FullMethodName,
		"DeleteBackend":                pb.ObjectStorageAdmin_DeleteBackend_FullMethodName,
		"SetBackendStatus":             pb.ObjectStorageAdmin_SetBackendStatus_FullMethodName,
		"GetStorageStats":              pb.ObjectStorageAdmin_GetStorageStats_FullMethodName,
		"RunGarbageCollection":         pb.ObjectStorageAdmin_RunGarbageCollection_FullMethodName,
		"GetGarbageCollectionProgress": pb.ObjectStorageAdmin_GetGarbageCollectionProgress_FullMethodName,
		"RepairObject":                 pb.ObjectStorageAdmin_RepairObject_FullMethodName,
		"CompactBackend":               pb.ObjectStorageAdmin_CompactBackend_FullMethodName,
	}},
	{name: "project", matches: isMCPProjectService, methods: map[string]string{
		"Create":              pb.ProjectService_CreateProject_FullMethodName,
		"Get":                 pb.ProjectService_GetProject_FullMethodName,
		"GetByName":           pb.ProjectService_GetProjectByName_FullMethodName,
		"Update":              pb.ProjectService_UpdateProject_FullMethodName,
		"Delete":              pb.ProjectService_DeleteProject_FullMethodName,
		"List":                pb.ProjectService_ListProjects_FullMethodName,
		"GrantFleetNodeRole":  pb.ProjectService_GrantFleetNodeRole_FullMethodName,
		"RevokeFleetNodeRole": pb.ProjectService_RevokeFleetNodeRole_FullMethodName,
	}},
	{name: "rag", matches: isMCPRAGService, methods: map[string]string{
		"Query":        pb.RAGService_Query_FullMethodName,
		"BuildContext": pb.RAGService_BuildContext_FullMethodName,
	}},
	{name: "scheduler", matches: isMCPSchedulerService, methods: map[string]string{
		"CreateJob":         pb.SchedulerService_CreateJob_FullMethodName,
		"GetJob":            pb.SchedulerService_GetJob_FullMethodName,
		"UpdateJob":         pb.SchedulerService_UpdateJob_FullMethodName,
		"DeleteJob":         pb.SchedulerService_DeleteJob_FullMethodName,
		"ListJobs":          pb.SchedulerService_ListJobs_FullMethodName,
		"TriggerJob":        pb.SchedulerService_TriggerJob_FullMethodName,
		"PauseJob":          pb.SchedulerService_PauseJob_FullMethodName,
		"ResumeJob":         pb.SchedulerService_ResumeJob_FullMethodName,
		"CancelJob":         pb.SchedulerService_CancelJob_FullMethodName,
		"GetJobHistory":     pb.SchedulerService_GetJobHistory_FullMethodName,
		"GetStatus":         pb.SchedulerService_GetSchedulerStatus_FullMethodName,
		"ListRemoteRuns":    pb.SchedulerService_ListRemoteRuns_FullMethodName,
		"CompleteRemoteRun": pb.SchedulerService_CompleteRemoteRun_FullMethodName,
		"RegisterNode":      pb.SchedulerService_RegisterNode_FullMethodName,
		"RenewNode":         pb.SchedulerService_RenewNode_FullMethodName,
		"DeregisterNode":    pb.SchedulerService_DeregisterNode_FullMethodName,
		"GetNode":           pb.SchedulerService_GetNode_FullMethodName,
		"ListNodes":         pb.SchedulerService_ListNodes_FullMethodName,
		"CordonNode":        pb.SchedulerService_CordonNode_FullMethodName,
		"UncordonNode":      pb.SchedulerService_UncordonNode_FullMethodName,
		"DrainNode":         pb.SchedulerService_DrainNode_FullMethodName,
		"Place":             pb.SchedulerService_Place_FullMethodName,
		"Release":           pb.SchedulerService_Release_FullMethodName,
		"GetPlacement":      pb.SchedulerService_GetPlacement_FullMethodName,
		"ListPlacements":    pb.SchedulerService_ListPlacements_FullMethodName,
	}},
	{name: "sdlc", matches: isMCPSDLCService, methods: map[string]string{
		"Bind":               pb.SDLCService_BindProject_FullMethodName,
		"Unbind":             pb.SDLCService_UnbindProject_FullMethodName,
		"Binding":            pb.SDLCService_GetBinding_FullMethodName,
		"Delivery":           pb.SDLCService_GetDelivery_FullMethodName,
		"ListForges":         pb.SDLCService_ListForges_FullMethodName,
		"Onboard":            pb.SDLCService_Onboard_FullMethodName,
		"OnboardRepo":        pb.SDLCService_OnboardRepo_FullMethodName,
		"Conformance":        pb.SDLCService_GetConformance_FullMethodName,
		"OpenWork":           pb.SDLCService_GetOpenWork_FullMethodName,
		"Reviewer":           pb.SDLCService_GetReviewerSelection_FullMethodName,
		"SetReviewer":        pb.SDLCService_SetReviewerOverride_FullMethodName,
		"ClearReviewer":      pb.SDLCService_ClearReviewerOverride_FullMethodName,
		"AdoptIssue":         pb.SDLCService_AdoptIssue_FullMethodName,
		"WorkerImageStatus":  pb.SDLCService_GetWorkerImageStatus_FullMethodName,
		"RefreshWorkerImage": pb.SDLCService_RefreshWorkerImage_FullMethodName,
		"FileIssue":          pb.SDLCService_FileIssue_FullMethodName,
		"Collaborators":      pb.SDLCService_ListCollaborators_FullMethodName,
	}},
	{name: "ssh", matches: isMCPSSHService, methods: map[string]string{
		sshclient.MethodGenerateKey:         pb.SSHService_GenerateSSHKey_FullMethodName,
		sshclient.MethodImportKey:           pb.SSHService_ImportSSHKey_FullMethodName,
		sshclient.MethodGetKey:              pb.SSHService_GetSSHKey_FullMethodName,
		sshclient.MethodListKeys:            pb.SSHService_ListSSHKeys_FullMethodName,
		sshclient.MethodDeleteKey:           pb.SSHService_DeleteSSHKey_FullMethodName,
		sshclient.MethodExportPublicKey:     pb.SSHService_ExportSSHPublicKey_FullMethodName,
		sshclient.MethodSignDigest:          pb.SSHService_SignSSHDigest_FullMethodName,
		sshclient.MethodAddKnownHost:        pb.SSHService_AddSSHKnownHost_FullMethodName,
		sshclient.MethodListKnownHosts:      pb.SSHService_ListSSHKnownHosts_FullMethodName,
		sshclient.MethodRemoveKnownHost:     pb.SSHService_RemoveSSHKnownHost_FullMethodName,
		sshclient.MethodAddAuthorizedKey:    pb.SSHService_AddSSHAuthorizedKey_FullMethodName,
		sshclient.MethodListAuthorizedKeys:  pb.SSHService_ListSSHAuthorizedKeys_FullMethodName,
		sshclient.MethodRemoveAuthorizedKey: pb.SSHService_RemoveSSHAuthorizedKey_FullMethodName,
		sshclient.MethodEmitAuthorizedKey:   pb.SSHService_EmitSSHAuthorizedKey_FullMethodName,
	}},
	{name: "registry", matches: isMCPRegistryService, methods: map[string]string{
		"Register":   pb.RegistryService_Register_FullMethodName,
		"Renew":      pb.RegistryService_Renew_FullMethodName,
		"Deregister": pb.RegistryService_Deregister_FullMethodName,
		"Resolve":    pb.RegistryService_Resolve_FullMethodName,
	}},
	{name: "services", matches: isMCPServicesService, methods: map[string]string{
		"Deploy":   pb.ServicesService_Deploy_FullMethodName,
		"Redeploy": pb.ServicesService_Redeploy_FullMethodName,
		"Undeploy": pb.ServicesService_Undeploy_FullMethodName,
		"Start":    pb.ServicesService_Start_FullMethodName,
		"Stop":     pb.ServicesService_Stop_FullMethodName,
		"Resume":   pb.ServicesService_Resume_FullMethodName,
		"Restart":  pb.ServicesService_Restart_FullMethodName,
	}},
}

// derivedServiceFor returns the derived service the SDK service name
// targets.
func derivedServiceFor(service string) (derivedService, bool) {
	for _, d := range derivedServices {
		if d.matches(service) {
			return d, true
		}
	}
	return derivedService{}, false
}

// derivedToolFor returns the derived tool an SDK verb calls.
func derivedToolFor(service, method string) (string, bool) {
	d, ok := derivedServiceFor(service)
	if !ok {
		return "", false
	}
	fullMethod, ok := d.methods[method]
	if !ok {
		return "", false
	}
	return derivedToolName(fullMethod), true
}

// derivedGRPCConn returns a client connection whose unary calls are the
// derived tools of t. It never dials: its interceptors answer every call
// without invoking the connection.
func (t *Transport) derivedGRPCConn() (*grpc.ClientConn, error) {
	conn := t.derivedConn()
	return grpc.NewClient("passthrough:///quicbaas-mcp-derived-tools",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			return conn.Invoke(ctx, method, req, reply, opts...)
		}),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, _ *grpc.ClientConn, method string, _ grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			return conn.NewStream(ctx, desc, method, opts...)
		}),
	)
}

// requestDerived serves one SDK verb of d on its derived tool. A verb with
// no derived tool fails fast, before any round trip.
func (t *Transport) requestDerived(ctx context.Context, d derivedService, service, method string, req interface{}) (interface{}, error) {
	op := "mcp." + d.name + "." + method
	if _, ok := d.methods[method]; !ok {
		return nil, errors.NewUnimplemented(op, "method not exposed by the "+d.name+" MCP tool set")
	}
	conn, err := t.derivedGRPCConn()
	if err != nil {
		return nil, errors.NewInternal(op, "derived tool connection: "+err.Error())
	}
	defer func() { _ = conn.Close() }()
	return grpcverbs.Serve(ctx, conn, service, method, req)
}
