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
import type { AccountsClient } from './accounts.js';
import type { PromptsClient } from './prompts.js';
import type { ProjectsClient } from './projects.js';
import type { SdlcClient } from './sdlc.js';
import type { BarrierGenerateRecoveryKeysRequest, BarrierGenerateRootTokenRequest, BarrierEnableEncryptionRequest, BarrierEnableEncryptionResponse, BarrierHasRecoveryKeysResponse, BarrierInitRequest, BarrierRecoverWithKeysRequest, BarrierRecoveryKeysResponse, BarrierRekeyRequest, BarrierRekeyResponse, BarrierRootTokenResponse, BarrierShamirInitRequest, BarrierShamirInitResponse, BarrierStatusResponse, BarrierUnsealRequest, BarrierSealRequest, BarrierUnsealShareRequest, BarrierUnsealShareResponse, BarrierUnsealSharesRequest, CeremonyClaimCertBeginRequest, CeremonyClaimCertBeginResponse, CeremonyClaimCertCompleteRequest, CeremonyClaimCertCompleteResponse, CeremonyClaimShareBeginRequest, CeremonyClaimShareBeginResponse, CeremonyClaimShareCompleteRequest, CeremonyClaimShareCompleteResponse, CeremonyEnrollExternalOfficerRequest, CeremonyEnrollExternalOfficerResponse, CeremonyInitializeRequest, CeremonyInitializeResponse, CeremonySignCSRRequest, CeremonySignCSRResponse, CeremonyStatusResponse, ClientConfig } from './types.js';
import { TransportNotSupportedError } from './errors.js';
export declare class QuicNotImplementedError extends TransportNotSupportedError {
    constructor(family: string, method: string, reason: string);
}
export declare class QuicBarrierClient implements BarrierClient {
    status(): Promise<BarrierStatusResponse>;
    initialize(_req: BarrierInitRequest): Promise<void>;
    unseal(_req: BarrierUnsealRequest): Promise<void>;
    seal(_req?: BarrierSealRequest): Promise<void>;
    initializeShamir(_req: BarrierShamirInitRequest): Promise<BarrierShamirInitResponse>;
    unsealWithShare(_req: BarrierUnsealShareRequest): Promise<BarrierUnsealShareResponse>;
    unsealWithShares(_req: BarrierUnsealSharesRequest): Promise<void>;
    rekey(_req: BarrierRekeyRequest): Promise<BarrierRekeyResponse>;
    generateRecoveryKeys(_req: BarrierGenerateRecoveryKeysRequest): Promise<BarrierRecoveryKeysResponse>;
    recoverWithKeys(_req: BarrierRecoverWithKeysRequest): Promise<void>;
    deleteRecoveryKeys(): Promise<void>;
    recoveryStatus(): Promise<BarrierHasRecoveryKeysResponse>;
    generateRootToken(_req: BarrierGenerateRootTokenRequest): Promise<BarrierRootTokenResponse>;
    enableEncryption(_req: BarrierEnableEncryptionRequest): Promise<BarrierEnableEncryptionResponse>;
}
export declare class QuicCeremonyClient implements CeremonyClient {
    initialize(_req: CeremonyInitializeRequest): Promise<CeremonyInitializeResponse>;
    status(): Promise<CeremonyStatusResponse>;
    claimCertBegin(_req: CeremonyClaimCertBeginRequest): Promise<CeremonyClaimCertBeginResponse>;
    claimCertComplete(_req: CeremonyClaimCertCompleteRequest): Promise<CeremonyClaimCertCompleteResponse>;
    claimShareBegin(_req: CeremonyClaimShareBeginRequest): Promise<CeremonyClaimShareBeginResponse>;
    claimShareComplete(_req: CeremonyClaimShareCompleteRequest): Promise<CeremonyClaimShareCompleteResponse>;
    signCSR(_req: CeremonySignCSRRequest): Promise<CeremonySignCSRResponse>;
    enrollExternalOfficer(_req: CeremonyEnrollExternalOfficerRequest): Promise<CeremonyEnrollExternalOfficerResponse>;
}
export declare class QuicClient implements Client {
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
    constructor(endpoint: string, _config?: ClientConfig);
    logout(_token?: string): Promise<void>;
}
//# sourceMappingURL=quic.d.ts.map