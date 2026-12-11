import type { AuthClient, BackupClient, BarrierClient, CeremonyClient, Client, ClusterClient, ConnectionClient, DataClient, IAMClient, KMSClient, ObjectsClient, OrchestratorClient, SecretsClient, SSHClient, SSHKeysClient, TenantBarrierClient, TimeSeriesClient, VectorsClient } from './interfaces.js';
import type { AgentsClient } from './agents.js';
import type { CAClient } from './ca.js';
import type { CryptoClient } from './crypto.js';
import type { DEKClient } from './dek.js';
import type { DynamicSecretsClient } from './dynamicsecrets.js';
import type { EmbeddingsClient } from './embedding_sdk.js';
import type { MessagingClient } from './messaging_sdk.js';
import type { RAGClient } from './rag.js';
import type { SchedulerClient } from './scheduler_sdk.js';
import type { TrustClient } from './trust.js';
import type { BarrierGenerateRecoveryKeysRequest, BarrierGenerateRootTokenRequest, BarrierEnableEncryptionRequest, BarrierEnableEncryptionResponse, BarrierHasRecoveryKeysResponse, BarrierInitRequest, BarrierRecoverWithKeysRequest, BarrierRecoveryKeysResponse, BarrierRekeyRequest, BarrierRekeyResponse, BarrierRootTokenResponse, BarrierShamirInitRequest, BarrierShamirInitResponse, BarrierStatusResponse, BarrierUnsealRequest, BarrierSealRequest, BarrierUnsealShareRequest, BarrierUnsealShareResponse, BarrierUnsealSharesRequest, CeremonyClaimCertBeginRequest, CeremonyClaimCertBeginResponse, CeremonyClaimCertCompleteRequest, CeremonyClaimCertCompleteResponse, CeremonyClaimShareBeginRequest, CeremonyClaimShareBeginResponse, CeremonyClaimShareCompleteRequest, CeremonyClaimShareCompleteResponse, CeremonyEnrollExternalOfficerRequest, CeremonyEnrollExternalOfficerResponse, CeremonyInitializeRequest, CeremonyInitializeResponse, CeremonySignCSRRequest, CeremonySignCSRResponse, CeremonyStatusResponse, ClientConfig } from './types.js';
import type { Account, AccountsClient, CreateAccountRequest, CreateAccountResponse, DeleteAccountResponse, GetAccountResponse, GetAccountUsageResponse, ListAccountsRequest, ListAccountsResponse, RevokeAccountRequest, RevokeAccountResponse, RotateAccountCredentialRequest, RotateAccountCredentialResponse, SetDefaultAccountResponse, UpdateAccountRequest, UpdateAccountResponse } from './accounts.js';
import type { EffectivePrompt, GetPromptRequest, ListPromptsRequest, ListPromptsResponse, PromptAddress, PromptDiff, PromptHistory, PromptRecord, PromptsClient, PutPromptRequest, ResetPromptRequest, RollbackPromptRequest } from './prompts.js';
import type { CreateProjectRequest, CreateProjectResponse, DeleteProjectResponse, GetProjectResponse, GrantFleetNodeRoleRequest, GrantFleetNodeRoleResponse, ListProjectsResponse, Project, ProjectsClient, RevokeFleetNodeRoleRequest, RevokeFleetNodeRoleResponse, UpdateProjectRequest, UpdateProjectResponse } from './projects.js';
import type { SdlcClient, ProjectBinding, Delivery, OnboardingReport, ConformanceReport, OpenWork, ReviewerSelection, FileIssueRequest, ForgeIssue, CollaboratorsResponse, AdoptIssueRequest, Adoption } from './sdlc.js';
import { McpSession } from './mcp_rpc.js';
import { type ProjectPageParams, type AccountPageParams, type PageResult } from './page.js';
import { QuicBaaSError } from './errors.js';
export declare class McpNotImplementedError extends QuicBaaSError {
    constructor(method: string);
}
export declare class McpBarrierClient implements BarrierClient {
    private readonly session;
    constructor(session: McpSession);
    status(): Promise<BarrierStatusResponse>;
    initialize(req: BarrierInitRequest): Promise<void>;
    unseal(req: BarrierUnsealRequest): Promise<void>;
    seal(req?: BarrierSealRequest): Promise<void>;
    initializeShamir(req: BarrierShamirInitRequest): Promise<BarrierShamirInitResponse>;
    unsealWithShare(req: BarrierUnsealShareRequest): Promise<BarrierUnsealShareResponse>;
    unsealWithShares(req: BarrierUnsealSharesRequest): Promise<void>;
    rekey(req: BarrierRekeyRequest): Promise<BarrierRekeyResponse>;
    generateRecoveryKeys(req: BarrierGenerateRecoveryKeysRequest): Promise<BarrierRecoveryKeysResponse>;
    recoverWithKeys(req: BarrierRecoverWithKeysRequest): Promise<void>;
    deleteRecoveryKeys(): Promise<void>;
    recoveryStatus(): Promise<BarrierHasRecoveryKeysResponse>;
    generateRootToken(req: BarrierGenerateRootTokenRequest): Promise<BarrierRootTokenResponse>;
    enableEncryption(req: BarrierEnableEncryptionRequest): Promise<BarrierEnableEncryptionResponse>;
}
export declare class McpCeremonyClient implements CeremonyClient {
    private readonly session;
    constructor(session: McpSession);
    initialize(req: CeremonyInitializeRequest): Promise<CeremonyInitializeResponse>;
    status(): Promise<CeremonyStatusResponse>;
    claimCertBegin(req: CeremonyClaimCertBeginRequest): Promise<CeremonyClaimCertBeginResponse>;
    claimCertComplete(req: CeremonyClaimCertCompleteRequest): Promise<CeremonyClaimCertCompleteResponse>;
    claimShareBegin(req: CeremonyClaimShareBeginRequest): Promise<CeremonyClaimShareBeginResponse>;
    claimShareComplete(req: CeremonyClaimShareCompleteRequest): Promise<CeremonyClaimShareCompleteResponse>;
    signCSR(req: CeremonySignCSRRequest): Promise<CeremonySignCSRResponse>;
    enrollExternalOfficer(req: CeremonyEnrollExternalOfficerRequest): Promise<CeremonyEnrollExternalOfficerResponse>;
}
export declare class McpProjectsClient implements ProjectsClient {
    private readonly session;
    constructor(session: McpSession);
    createProject(req: CreateProjectRequest): Promise<CreateProjectResponse>;
    getProject(tenantId: string, projectId: string): Promise<GetProjectResponse>;
    updateProject(req: UpdateProjectRequest): Promise<UpdateProjectResponse>;
    deleteProject(tenantId: string, projectId: string): Promise<DeleteProjectResponse>;
    listProjects(tenantId: string): Promise<ListProjectsResponse>;
    listProjectsPage(tenantId: string, page?: ProjectPageParams): Promise<PageResult<Project>>;
    grantFleetNodeRole(req: GrantFleetNodeRoleRequest): Promise<GrantFleetNodeRoleResponse>;
    revokeFleetNodeRole(req: RevokeFleetNodeRoleRequest): Promise<RevokeFleetNodeRoleResponse>;
}
export declare class McpSdlcClient implements SdlcClient {
    private readonly session;
    constructor(session: McpSession);
    forges(): Promise<string[]>;
    bind(tenantId: string, projectId: string, binding: ProjectBinding, paused?: boolean): Promise<ProjectBinding>;
    unbind(tenantId: string, projectId: string): Promise<void>;
    binding(tenantId: string, projectId: string): Promise<ProjectBinding>;
    delivery(tenantId: string, taskId: string): Promise<Delivery>;
    onboard(tenantId: string, projectId: string): Promise<OnboardingReport>;
    conformance(tenantId: string, projectId: string): Promise<ConformanceReport>;
    openWork(tenantId: string, projectId: string): Promise<OpenWork>;
    reviewer(tenantId: string, projectId: string, pullRequest: number): Promise<ReviewerSelection>;
    setReviewer(tenantId: string, projectId: string, pullRequest: number, profile: string): Promise<ReviewerSelection>;
    clearReviewer(tenantId: string, projectId: string, pullRequest: number): Promise<ReviewerSelection>;
    fileIssue(tenantId: string, projectId: string, req: FileIssueRequest): Promise<ForgeIssue>;
    collaborators(tenantId: string, projectId: string): Promise<CollaboratorsResponse>;
    adoptIssue(tenantId: string, projectId: string, request: AdoptIssueRequest): Promise<Adoption>;
}
export declare class McpAccountsClient implements AccountsClient {
    private readonly session;
    constructor(session: McpSession);
    createAccount(req: CreateAccountRequest): Promise<CreateAccountResponse>;
    getAccount(tenantId: string, accountId: string): Promise<GetAccountResponse>;
    listAccounts(req: ListAccountsRequest): Promise<ListAccountsResponse>;
    listAccountsPage(req: AccountPageParams & {
        tenant_id: string;
    }): Promise<PageResult<Account>>;
    updateAccount(req: UpdateAccountRequest): Promise<UpdateAccountResponse>;
    deleteAccount(tenantId: string, accountId: string): Promise<DeleteAccountResponse>;
    rotateAccountCredential(req: RotateAccountCredentialRequest): Promise<RotateAccountCredentialResponse>;
    revokeAccount(req: RevokeAccountRequest): Promise<RevokeAccountResponse>;
    setDefaultAccount(tenantId: string, accountId: string): Promise<SetDefaultAccountResponse>;
    getAccountUsage(tenantId: string, accountId: string): Promise<GetAccountUsageResponse>;
}
export declare class McpPromptsClient implements PromptsClient {
    private readonly session;
    constructor(session: McpSession);
    listPrompts(req: ListPromptsRequest): Promise<ListPromptsResponse>;
    getPrompt(req: GetPromptRequest): Promise<PromptRecord>;
    getEffectivePrompt(addr: PromptAddress): Promise<EffectivePrompt>;
    diffPrompt(addr: PromptAddress): Promise<PromptDiff>;
    getPromptHistory(addr: PromptAddress): Promise<PromptHistory>;
    putPrompt(req: PutPromptRequest): Promise<PromptRecord>;
    rollbackPrompt(req: RollbackPromptRequest): Promise<PromptRecord>;
    resetPrompt(req: ResetPromptRequest): Promise<PromptRecord>;
}
export declare class McpClient implements Client {
    readonly connection: ConnectionClient;
    readonly orchestrator: OrchestratorClient;
    readonly auth: AuthClient;
    readonly data: DataClient;
    readonly vectors: VectorsClient;
    readonly timeseries: TimeSeriesClient;
    readonly objects: ObjectsClient;
    readonly rag: RAGClient;
    readonly embeddings: EmbeddingsClient;
    readonly messaging: MessagingClient;
    readonly scheduler: SchedulerClient;
    readonly projects: ProjectsClient;
    readonly sdlc: SdlcClient;
    readonly accounts: AccountsClient;
    readonly prompts: PromptsClient;
    readonly agents: AgentsClient;
    readonly iam: IAMClient;
    readonly kms: KMSClient;
    readonly secrets: SecretsClient;
    readonly ca: CAClient;
    readonly trust: TrustClient;
    readonly crypto: CryptoClient;
    readonly dek: DEKClient;
    readonly entities: import("./entities.js").EntitiesClient;
    readonly attestation: import("./attestation.js").AttestationClient;
    readonly xkmsKeys: import("./xkms_keys.js").XKMSKeysClient;
    readonly piv: import("./piv.js").PIVClient;
    readonly xkms: import("./xkms.js").XKMSClient;
    readonly clusterNodes: import("./cluster_nodes.js").ClusterNodesClient;
    readonly kmsAdmin: import("./kms_admin.js").KMSAdminClient;
    readonly objectStorageAdmin: import("./objectstorage_admin.js").ObjectStorageAdminClient;
    readonly parameters: import("./parameters.js").ParametersClient;
    readonly vectorAdmin: import("./vector_admin.js").VectorAdminClient;
    readonly xkmsFido2: import("./xkms_fido2.js").XKMSFIDO2Client;
    readonly registry: import("./registry.js").RegistryClient;
    readonly cache: import("./cache.js").CacheClient;
    readonly dynamicSecrets: DynamicSecretsClient;
    readonly barrier: BarrierClient;
    readonly tenantBarrier: TenantBarrierClient;
    readonly ceremony: CeremonyClient;
    readonly cluster: ClusterClient;
    readonly backups: BackupClient;
    readonly seal: import("./interfaces.js").SealClient;
    readonly sshKeys: SSHKeysClient;
    readonly ssh: SSHClient;
    constructor(endpoint: string, config?: ClientConfig);
    logout(_token?: string): Promise<void>;
}
//# sourceMappingURL=mcp.d.ts.map