import type { AuthClient, Client, ConnectionClient, DataClient, IAMClient, KMSClient, ObjectsClient, BarrierClient, TenantBarrierClient, CeremonyClient, BootstrapClient, ClusterClient, BackupClient, SealClient, SecretsClient, SSHKeysClient, SSHKnownHostsClient, SSHAuthorizedKeysClient, SSHClient, TimeSeriesClient, VectorsClient, OrchestratorClient } from './interfaces.js';
import type { RAGClient } from './rag.js';
import type { EmbeddingsClient } from './embedding_sdk.js';
import type { MessagingClient } from './messaging_sdk.js';
import type { SchedulerClient } from './scheduler_sdk.js';
import type { ProjectsClient, Project, CreateProjectRequest, CreateProjectResponse, GetProjectResponse, UpdateProjectRequest, UpdateProjectResponse, DeleteProjectResponse, ListProjectsResponse, GrantFleetNodeRoleRequest, GrantFleetNodeRoleResponse, RevokeFleetNodeRoleRequest, RevokeFleetNodeRoleResponse } from './projects.js';
import type { SdlcClient, ProjectBinding, Delivery, OnboardingReport, ConformanceReport, OpenWork, ReviewerSelection, FileIssueRequest, ForgeIssue, CollaboratorsResponse, AdoptIssueRequest, Adoption } from './sdlc.js';
import type { CAClient, IssueCertificateRequest, IssueCertificateResponse, SignCSRRequest, SignCSRResponse, RevokeCertificateResponse, VerifyCertificateResponse, GetCACertificateResponse, CAInfoResponse, CABundleResponse, ListCertificatesRequest, ListCertificatesResponse, GenerateCRLResponse, IsRevokedResponse } from './ca.js';
import type { TrustClient, CrossSignedRootPoolResponse, AutoImportAIARequest, AutoImportAIAResponse, PublishDANERequest, PublishDANEResponse } from './trust.js';
import type { CryptoClient, CryptoEncryptRequest, CryptoEncryptResponse, CryptoDecryptRequest, CryptoDecryptResponse, CryptoRewrapRequest, CryptoRewrapResponse, CryptoSignRequest, CryptoSignResponse, CryptoVerifyRequest, CryptoVerifyResponse, CryptoHashRequest, CryptoHashResponse, CryptoRandomResponse, CryptoDataKeyRequest, CryptoDataKeyResponse } from './crypto.js';
import type { DEKClient, CreateDEKRequest, CreateDEKResponse, GetDEKResponse, ListDEKsRequest, ListDEKsResponse, RotateDEKRequest, RotateDEKResponse, DeleteDEKRequest, DeleteDEKResponse, GetDEKStatusResponse, SetDefaultDEKResponse, SetDEKSafetyRequest, SetDEKSafetyResponse, ClearDEKSafetyResponse, StartReencryptionRequest, StartReencryptionResponse, GetReencryptionProgressResponse } from './dek.js';
import type { DynamicSecretsClient, DynamicSecretRole, CreateRoleRequest as DynamicSecretCreateRoleRequest, ListRolesResponse as ListDynamicSecretRolesResponse, DeleteRoleResponse as DeleteDynamicSecretRoleResponse, GenerateCredentialRequest, GenerateCredentialResponse, RenewLeaseRequest, RenewLeaseResponse, RevokeLeaseResponse as RevokeDynamicSecretLeaseResponse, ListLeasesResponse } from './dynamicsecrets.js';
import type { AccountsClient, Account, CreateAccountRequest, CreateAccountResponse, GetAccountResponse, ListAccountsRequest, ListAccountsResponse, UpdateAccountRequest, UpdateAccountResponse, DeleteAccountResponse, RotateAccountCredentialRequest, RotateAccountCredentialResponse, RevokeAccountRequest, RevokeAccountResponse, SetDefaultAccountResponse, GetAccountUsageResponse } from './accounts.js';
import type { EffectivePrompt, GetPromptRequest, ListPromptsRequest, ListPromptsResponse, PromptAddress, PromptDiff, PromptHistory, PromptRecord, PromptsClient, PutPromptRequest, ResetPromptRequest, RollbackPromptRequest } from './prompts.js';
import type { AgentsClient } from './agents.js';
import type { ClientConfig, BarrierStatusResponse, BarrierInitRequest, BarrierUnsealRequest, BarrierSealRequest, BarrierShamirInitRequest, BarrierShamirInitResponse, BarrierUnsealShareRequest, BarrierUnsealShareResponse, BarrierUnsealSharesRequest, BarrierQuorumBeginRequest, BarrierQuorumChallenge, BarrierQuorumSubmitRequest, BarrierQuorumOutcome, BarrierRekeyRequest, BarrierRekeyResponse, BarrierGenerateRecoveryKeysRequest, BarrierRecoveryKeysResponse, BarrierRecoverWithKeysRequest, BarrierHasRecoveryKeysResponse, BarrierGenerateRootTokenRequest, BarrierEnableEncryptionRequest, BarrierEnableEncryptionResponse, BarrierRootTokenResponse, TenantBarrierInitRequest, TenantBarrierInitResponse, TenantBarrierUnsealShareResponse, TenantBarrierStatusResponse, CeremonyInitializeRequest, CeremonyInitializeResponse, CeremonyStatusResponse, CeremonyClaimCertBeginRequest, CeremonyClaimCertBeginResponse, CeremonyClaimCertCompleteRequest, CeremonyClaimCertCompleteResponse, CeremonyClaimShareBeginRequest, CeremonyClaimShareBeginResponse, CeremonyClaimShareCompleteRequest, CeremonyClaimShareCompleteResponse, CeremonySignCSRRequest, CeremonySignCSRResponse, CeremonyEnrollExternalOfficerRequest, CeremonyEnrollExternalOfficerResponse, BootstrapBundleRequest, BootstrapBundleResponse, ClusterStatusResponse, ListClusterNodesResponse, BackupStatusResponse, CreateBackupResponse, DeleteBackupResponse, ListBackupsOptions, ListBackupsResponse, RestoreBackupRequest, RestoreBackupResponse, VerifyBackupResponse, SessionInfo, SSHScope, SSHKey, SSHPublicKey, SignRequest, SignResponse, CreateSSHKeyRequest, ImportSSHKeyRequest, ListSSHKeysQuery, ListSSHKeysResponse, AddSSHPinRequest, ListSSHPinsResponse, VerifySSHPinRequest, EmitAuthorizedRequest, EmitAuthorizedResponse, VerifyAuthorizedRequest, VerifyAuthorizedResponse } from './types.js';
import { type AccountPageParams, type PageResult, type ProjectPageParams } from './page.js';
import { APIError, ConnectionError, NotConnectedError, SSHError, SSHNotFoundError, SSHDuplicateError, SSHInvalidError, SSHUnavailableError, SSHServerError, SSHHostMismatchError } from './errors.js';
export declare function resolveToken(token: string | (() => Promise<string>) | undefined): Promise<string>;
export declare class RestProjectsClient implements ProjectsClient {
    private readonly baseUrl;
    private readonly config;
    constructor(baseUrl: string, config?: ClientConfig);
    private fetchJSON;
    createProject(req: CreateProjectRequest): Promise<CreateProjectResponse>;
    getProject(tenantId: string, projectId: string): Promise<GetProjectResponse>;
    updateProject(req: UpdateProjectRequest): Promise<UpdateProjectResponse>;
    deleteProject(tenantId: string, projectId: string): Promise<DeleteProjectResponse>;
    listProjects(tenantId: string): Promise<ListProjectsResponse>;
    listProjectsPage(tenantId: string, page?: ProjectPageParams): Promise<PageResult<Project>>;
    grantFleetNodeRole(req: GrantFleetNodeRoleRequest): Promise<GrantFleetNodeRoleResponse>;
    revokeFleetNodeRole(req: RevokeFleetNodeRoleRequest): Promise<RevokeFleetNodeRoleResponse>;
}
export declare class RestSdlcClient implements SdlcClient {
    private readonly baseUrl;
    private readonly config;
    constructor(baseUrl: string, config?: ClientConfig);
    private fetchJSON;
    private bindingPath;
    forges(): Promise<string[]>;
    bind(tenantId: string, projectId: string, binding: ProjectBinding, paused?: boolean): Promise<ProjectBinding>;
    unbind(tenantId: string, projectId: string): Promise<void>;
    binding(tenantId: string, projectId: string): Promise<ProjectBinding>;
    delivery(tenantId: string, taskId: string): Promise<Delivery>;
    onboard(tenantId: string, projectId: string): Promise<OnboardingReport>;
    conformance(tenantId: string, projectId: string): Promise<ConformanceReport>;
    openWork(tenantId: string, projectId: string): Promise<OpenWork>;
    private reviewerPath;
    reviewer(tenantId: string, projectId: string, pullRequest: number): Promise<ReviewerSelection>;
    setReviewer(tenantId: string, projectId: string, pullRequest: number, profile: string): Promise<ReviewerSelection>;
    clearReviewer(tenantId: string, projectId: string, pullRequest: number): Promise<ReviewerSelection>;
    fileIssue(tenantId: string, projectId: string, req: FileIssueRequest): Promise<ForgeIssue>;
    collaborators(tenantId: string, projectId: string): Promise<CollaboratorsResponse>;
    adoptIssue(tenantId: string, projectId: string, request: AdoptIssueRequest): Promise<Adoption>;
}
export declare class RestAccountsClient implements AccountsClient {
    private readonly baseUrl;
    private readonly config;
    constructor(baseUrl: string, config?: ClientConfig);
    private fetchJSON;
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
export declare class RestPromptsClient implements PromptsClient {
    private readonly baseUrl;
    private readonly config;
    constructor(baseUrl: string, config?: ClientConfig);
    private fetchJSON;
    listPrompts(req: ListPromptsRequest): Promise<ListPromptsResponse>;
    getPrompt(req: GetPromptRequest): Promise<PromptRecord>;
    getEffectivePrompt(addr: PromptAddress): Promise<EffectivePrompt>;
    diffPrompt(addr: PromptAddress): Promise<PromptDiff>;
    getPromptHistory(addr: PromptAddress): Promise<PromptHistory>;
    putPrompt(req: PutPromptRequest): Promise<PromptRecord>;
    rollbackPrompt(req: RollbackPromptRequest): Promise<PromptRecord>;
    resetPrompt(req: ResetPromptRequest): Promise<PromptRecord>;
}
export declare class RestCAClient implements CAClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    issueCertificate(req: IssueCertificateRequest): Promise<IssueCertificateResponse>;
    signCSR(req: SignCSRRequest): Promise<SignCSRResponse>;
    revokeCertificate(serialNumber: string): Promise<RevokeCertificateResponse>;
    verifyCertificate(certificatePEM: string): Promise<VerifyCertificateResponse>;
    getCACertificate(): Promise<GetCACertificateResponse>;
    caInfo(): Promise<CAInfoResponse>;
    getCABundle(): Promise<CABundleResponse>;
    listCertificates(req?: ListCertificatesRequest): Promise<ListCertificatesResponse>;
    generateCRL(): Promise<GenerateCRLResponse>;
    isRevoked(serialNumber: string): Promise<IsRevokedResponse>;
}
export declare class RestTrustClient implements TrustClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    crossSignedRootPool(): Promise<CrossSignedRootPoolResponse>;
    autoImportAIA(req: AutoImportAIARequest): Promise<AutoImportAIAResponse>;
    publishDANE(req: PublishDANERequest): Promise<PublishDANEResponse>;
}
export declare class RestCryptoClient implements CryptoClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    encrypt(req: CryptoEncryptRequest): Promise<CryptoEncryptResponse>;
    decrypt(req: CryptoDecryptRequest): Promise<CryptoDecryptResponse>;
    rewrap(req: CryptoRewrapRequest): Promise<CryptoRewrapResponse>;
    sign(req: CryptoSignRequest): Promise<CryptoSignResponse>;
    verify(req: CryptoVerifyRequest): Promise<CryptoVerifyResponse>;
    hash(req: CryptoHashRequest): Promise<CryptoHashResponse>;
    random(numBytes?: number): Promise<CryptoRandomResponse>;
    dataKey(req: CryptoDataKeyRequest): Promise<CryptoDataKeyResponse>;
}
export declare class RestDEKClient implements DEKClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    createDEK(req: CreateDEKRequest): Promise<CreateDEKResponse>;
    getDEK(path: string, version?: number): Promise<GetDEKResponse>;
    listDEKs(req?: ListDEKsRequest): Promise<ListDEKsResponse>;
    rotateDEK(path: string, req?: RotateDEKRequest): Promise<RotateDEKResponse>;
    deleteDEK(path: string, req?: DeleteDEKRequest): Promise<DeleteDEKResponse>;
    getDEKStatus(path: string): Promise<GetDEKStatusResponse>;
    setDefaultDEK(path: string): Promise<SetDefaultDEKResponse>;
    setDEKSafety(path: string, req: SetDEKSafetyRequest): Promise<SetDEKSafetyResponse>;
    clearDEKSafety(path: string): Promise<ClearDEKSafetyResponse>;
    startReencryption(path: string, req?: StartReencryptionRequest): Promise<StartReencryptionResponse>;
    getReencryptionProgress(path: string, operationId?: string, verbose?: boolean): Promise<GetReencryptionProgressResponse>;
}
export declare class RestDynamicSecretsClient implements DynamicSecretsClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    createRole(req: DynamicSecretCreateRoleRequest): Promise<DynamicSecretRole>;
    getRole(name: string): Promise<DynamicSecretRole>;
    listRoles(prefix?: string): Promise<ListDynamicSecretRolesResponse>;
    deleteRole(name: string): Promise<DeleteDynamicSecretRoleResponse>;
    generateCredential(roleName: string, req?: GenerateCredentialRequest): Promise<GenerateCredentialResponse>;
    renewLease(leaseId: string, req?: RenewLeaseRequest): Promise<RenewLeaseResponse>;
    revokeLease(leaseId: string): Promise<RevokeDynamicSecretLeaseResponse>;
    listLeases(prefix?: string): Promise<ListLeasesResponse>;
}
export declare class RestBarrierClient implements BarrierClient {
    private readonly baseUrl;
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    status(): Promise<BarrierStatusResponse>;
    initialize(req: BarrierInitRequest): Promise<void>;
    unseal(req: BarrierUnsealRequest): Promise<void>;
    seal(req?: BarrierSealRequest): Promise<void>;
    initializeShamir(req: BarrierShamirInitRequest): Promise<BarrierShamirInitResponse>;
    unsealWithShare(req: BarrierUnsealShareRequest): Promise<BarrierUnsealShareResponse>;
    unsealWithShares(req: BarrierUnsealSharesRequest): Promise<void>;
    quorumBegin(req: BarrierQuorumBeginRequest): Promise<BarrierQuorumChallenge>;
    quorumSubmit(req: BarrierQuorumSubmitRequest): Promise<BarrierQuorumOutcome>;
    rekey(req: BarrierRekeyRequest): Promise<BarrierRekeyResponse>;
    generateRecoveryKeys(req: BarrierGenerateRecoveryKeysRequest): Promise<BarrierRecoveryKeysResponse>;
    recoverWithKeys(req: BarrierRecoverWithKeysRequest): Promise<void>;
    deleteRecoveryKeys(): Promise<void>;
    recoveryStatus(): Promise<BarrierHasRecoveryKeysResponse>;
    generateRootToken(req: BarrierGenerateRootTokenRequest): Promise<BarrierRootTokenResponse>;
    enableEncryption(req: BarrierEnableEncryptionRequest): Promise<BarrierEnableEncryptionResponse>;
}
export declare class RestTenantBarrierClient implements TenantBarrierClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    private base;
    tenantBarrierInit(tenantId: string, req: TenantBarrierInitRequest): Promise<TenantBarrierInitResponse | undefined>;
    tenantBarrierUnseal(tenantId: string, key: Uint8Array): Promise<void>;
    tenantBarrierUnsealShare(tenantId: string, share: string): Promise<TenantBarrierUnsealShareResponse>;
    tenantBarrierSeal(tenantId: string): Promise<void>;
    tenantBarrierStatus(tenantId: string): Promise<TenantBarrierStatusResponse>;
}
export declare class RestCeremonyClient implements CeremonyClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    initialize(req: CeremonyInitializeRequest): Promise<CeremonyInitializeResponse>;
    status(): Promise<CeremonyStatusResponse>;
    claimCertBegin(req: CeremonyClaimCertBeginRequest): Promise<CeremonyClaimCertBeginResponse>;
    claimCertComplete(req: CeremonyClaimCertCompleteRequest): Promise<CeremonyClaimCertCompleteResponse>;
    claimShareBegin(req: CeremonyClaimShareBeginRequest): Promise<CeremonyClaimShareBeginResponse>;
    claimShareComplete(req: CeremonyClaimShareCompleteRequest): Promise<CeremonyClaimShareCompleteResponse>;
    signCSR(req: CeremonySignCSRRequest): Promise<CeremonySignCSRResponse>;
    enrollExternalOfficer(req: CeremonyEnrollExternalOfficerRequest): Promise<CeremonyEnrollExternalOfficerResponse>;
}
export declare class RestClusterClient implements ClusterClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    status(): Promise<ClusterStatusResponse>;
    listNodes(): Promise<ListClusterNodesResponse>;
}
export declare class RestBackupClient implements BackupClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    list(opts?: ListBackupsOptions): Promise<ListBackupsResponse>;
    create(): Promise<CreateBackupResponse>;
    delete(id: string): Promise<DeleteBackupResponse>;
    restore(id: string, req?: RestoreBackupRequest): Promise<RestoreBackupResponse>;
    status(id: string): Promise<BackupStatusResponse>;
    verify(id: string): Promise<VerifyBackupResponse>;
}
export declare class RestBootstrapClient implements BootstrapClient {
    private readonly http;
    constructor(baseUrl: string, config?: ClientConfig);
    private fetchMethod;
    auto(req?: BootstrapBundleRequest): Promise<BootstrapBundleResponse>;
    dane(req?: BootstrapBundleRequest): Promise<BootstrapBundleResponse>;
    noise(req?: BootstrapBundleRequest): Promise<BootstrapBundleResponse>;
    spki(req?: BootstrapBundleRequest): Promise<BootstrapBundleResponse>;
}
export declare class RestSSHKeysClient implements SSHKeysClient {
    private readonly baseUrl;
    private readonly config;
    constructor(baseUrl: string, config?: ClientConfig);
    private authHeaders;
    private fetchSSH;
    list(): Promise<ListSSHKeysResponse>;
    create(req: CreateSSHKeyRequest): Promise<SSHKey>;
    get(name: string): Promise<SSHKey>;
    remove(name: string): Promise<void>;
    listScoped(query?: ListSSHKeysQuery): Promise<ListSSHKeysResponse>;
    getScoped(scope: SSHScope, owner: string, name: string): Promise<SSHKey>;
    deleteScoped(scope: SSHScope, owner: string, name: string): Promise<void>;
    exportPublic(scope: SSHScope, owner: string, name: string): Promise<SSHPublicKey>;
    sign(scope: SSHScope, owner: string, name: string, req: SignRequest): Promise<SignResponse>;
    import_(req: ImportSSHKeyRequest): Promise<SSHKey>;
}
export declare class RestKnownHostsClient implements SSHKnownHostsClient {
    private readonly baseUrl;
    private readonly config;
    constructor(baseUrl: string, config?: ClientConfig);
    private authHeaders;
    private fetchSSH;
    add(req: AddSSHPinRequest): Promise<void>;
    list(query?: ListSSHKeysQuery): Promise<ListSSHPinsResponse>;
    remove(host: string, query?: ListSSHKeysQuery): Promise<void>;
    verify(host: string, req: VerifySSHPinRequest): Promise<void>;
}
export declare class RestAuthorizedKeysClient implements SSHAuthorizedKeysClient {
    private readonly baseUrl;
    private readonly config;
    constructor(baseUrl: string, config?: ClientConfig);
    private authHeaders;
    private fetchSSH;
    emit(req: EmitAuthorizedRequest): Promise<EmitAuthorizedResponse>;
    verify(req: VerifyAuthorizedRequest): Promise<VerifyAuthorizedResponse>;
}
export declare class RestClient implements Client {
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
    readonly dynamicSecrets: DynamicSecretsClient;
    readonly barrier: BarrierClient;
    readonly tenantBarrier: TenantBarrierClient;
    readonly ceremony: CeremonyClient;
    readonly bootstrap: BootstrapClient;
    readonly cluster: ClusterClient;
    readonly backups: BackupClient;
    /** @deprecated Use barrier. The legacy seal accessor is kept for one release. */
    readonly seal: SealClient;
    /**
     * sshKeys is the legacy backward-compat accessor.
     * Points to the same RestSSHKeysClient instance as ssh.keys.
     */
    readonly sshKeys: SSHKeysClient;
    /**
     * ssh exposes the full scoped SSH surface (keys, knownHosts, authorized).
     * client.ssh.keys is the same instance as client.sshKeys.
     */
    readonly ssh: SSHClient;
    constructor(baseUrl: string, config?: ClientConfig);
}
export { APIError, ConnectionError, NotConnectedError, SSHError, SSHNotFoundError, SSHDuplicateError, SSHInvalidError, SSHUnavailableError, SSHServerError, SSHHostMismatchError, };
export type { SessionInfo };
//# sourceMappingURL=rest.d.ts.map