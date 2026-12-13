# Console coverage of the backend API

This matrix lists every operation of the TypeScript SDK's `Client`
(`sdk/typescript/src/interfaces.ts`), family by family, against the web
console. The console reaches the backend only through that client, so an
operation the SDK does not carry is not reachable from the console and is
not listed here.

A row names the console sources, relative to
`cmd/quicbaas/frontend/src/`, that call the operation, or `—` when no
screen calls it. `test/buildgates/console_coverage_test.go` holds the
matrix to the code: it fails when a family or method of the client is
missing here or listed but gone, when a named source does not call the
method, when a row marked `—` has a direct `client.<family>.<method>(` call
in the console, and when the summary's counts do not match the rows.

The `ssh` family has no methods of its own; its three sub-clients
(`ssh.keys`, `ssh.knownHosts`, `ssh.authorized`) are listed as families.

## Summary

| Family | Methods | In the console |
|--------|---------|----------------|
| `connection` | 5 | 2 |
| `orchestrator` | 53 | 49 |
| `auth` | 8 | 7 |
| `data` | 4 | 3 |
| `vectors` | 12 | 4 |
| `timeseries` | 9 | 6 |
| `objects` | 7 | 4 |
| `rag` | 6 | 5 |
| `embeddings` | 7 | 7 |
| `messaging` | 9 | 9 |
| `scheduler` | 20 | 7 |
| `projects` | 8 | 7 |
| `sdlc` | 14 | 11 |
| `accounts` | 10 | 9 |
| `prompts` | 8 | 8 |
| `agents` | 12 | 4 |
| `iam` | 85 | 32 |
| `kms` | 9 | 7 |
| `secrets` | 6 | 6 |
| `ca` | 15 | 9 |
| `trust` | 3 | 3 |
| `crypto` | 8 | 7 |
| `dek` | 11 | 0 |
| `attestation` | 7 | 0 |
| `xkmsKeys` | 14 | 0 |
| `piv` | 6 | 0 |
| `xkms` | 10 | 0 |
| `clusterNodes` | 5 | 0 |
| `entities` | 4 | 0 |
| `kmsAdmin` | 7 | 0 |
| `objectStorageAdmin` | 9 | 0 |
| `parameters` | 8 | 0 |
| `vectorAdmin` | 5 | 0 |
| `xkmsFido2` | 5 | 0 |
| `registry` | 4 | 0 |
| `cache` | 4 | 0 |
| `dynamicSecrets` | 8 | 7 |
| `barrier` | 14 | 3 |
| `tenantBarrier` | 5 | 5 |
| `ceremony` | 8 | 3 |
| `cluster` | 10 | 2 |
| `backups` | 6 | 5 |
| `sshKeys` | 10 | 1 |
| `ssh.keys` | 10 | 4 |
| `ssh.knownHosts` | 4 | 3 |
| `ssh.authorized` | 6 | 0 |
| Total | 498 | 239 |

## Families

### `connection`

`ConnectionClient`

| Method | Console |
|--------|---------|
| `connect` | — |
| `disconnect` | — |
| `isConnected` | — |
| `getAddress` | `views/SystemDashboard.svelte`, `views/data/ObjectsView.svelte` |
| `getTransport` | `components/orchestrator/FleetList.svelte` |

### `orchestrator`

`OrchestratorClient`

| Method | Console |
|--------|---------|
| `listJobsPage` | `views/orchestrator/FleetNodeDetailView.svelte`, `views/orchestrator/JobsView.svelte` |
| `listTasksPage` | `views/orchestrator/TasksView.svelte` |
| `listSessionsPage` | `components/orchestrator/SessionList.svelte`, `stores/sessionStore.svelte.ts`, `views/orchestrator/FleetNodeDetailView.svelte` |
| `listFleetNodesPage` | `lib/refs/providers.ts`, `stores/referenceOptions.svelte.ts` |
| `listWorkflowsPage` | `lib/refs/providers.ts`, `views/orchestrator/WorkflowsView.svelte` |
| `listJobs` | `stores/orchestrator.svelte.ts` |
| `getJobStatus` | `stores/orchestrator.svelte.ts` |
| `startJob` | `components/orchestrator/StartJobDialog.svelte` |
| `cancelJob` | `views/orchestrator/JobDetailView.svelte`, `views/orchestrator/JobsView.svelte` |
| `listFleetNodes` | `components/orchestrator/CreateTaskDialog.svelte`, `stores/fleetStore.svelte.ts`, `stores/orchestrator.svelte.ts`, `views/orchestrator/InferenceView.svelte`, `views/orchestrator/ProjectsView.svelte`, `views/orchestrator/WorkflowsView.svelte` |
| `getFleetNode` | — |
| `listSessions` | `stores/orchestrator.svelte.ts`, `stores/sessionStore.svelte.ts` |
| `listTasks` | `stores/orchestrator.svelte.ts` |
| `getTask` | — |
| `listBackends` | `components/orchestrator/SpawnDialog.svelte`, `stores/referenceOptions.svelte.ts`, `views/orchestrator/InferenceView.svelte`, `views/orchestrator/WorkflowsView.svelte` |
| `listRunners` | `views/orchestrator/JobDetailView.svelte` |
| `listBackendModels` | `views/orchestrator/InferenceView.svelte` |
| `healthCheck` | `stores/orchestrator.svelte.ts`, `views/SystemDashboard.svelte` |
| `subscribeJobEvents` | `stores/job-events.svelte.ts` |
| `spawnSession` | `components/orchestrator/SpawnDialog.svelte` |
| `promptSession` | `components/orchestrator/PromptComposer.svelte`, `components/orchestrator/SessionDetail.svelte`, `components/orchestrator/SpawnDialog.svelte` |
| `closeSession` | `stores/sessionStore.svelte.ts` |
| `rotateSessionAccount` | `components/orchestrator/SessionDetail.svelte` |
| `getSessionHistory` | `stores/sessionStore.svelte.ts` |
| `getSessionConversation` | `stores/sessionStore.svelte.ts` |
| `getSpendReport` | `views/orchestrator/CostView.svelte`, `views/orchestrator/JobDetailView.svelte` |
| `getTenantSpendPolicy` | `components/orchestrator/TenantSpendLimitsEditor.svelte` |
| `setTenantSpendPolicy` | `components/orchestrator/TenantSpendLimitsEditor.svelte` |
| `getCostSettings` | `components/orchestrator/CostSettingsPanel.svelte` |
| `setCostSettings` | `components/orchestrator/CostSettingsPanel.svelte` |
| `getWorkerImageStatus` | `stores/workerImage.svelte.ts` |
| `refreshWorkerImage` | `stores/workerImage.svelte.ts` |
| `subscribeSession` | `stores/sessionStore.svelte.ts` |
| `createWorkflow` | `views/orchestrator/WorkflowsView.svelte` |
| `listWorkflows` | `views/SystemDashboard.svelte` |
| `getWorkflow` | — |
| `updateWorkflow` | `views/orchestrator/WorkflowsView.svelte` |
| `deleteWorkflow` | `views/orchestrator/WorkflowsView.svelte` |
| `createTask` | `components/orchestrator/CreateTaskDialog.svelte` |
| `claimTask` | `views/orchestrator/TasksView.svelte` |
| `completeTask` | `views/orchestrator/TasksView.svelte` |
| `readmitTask` | `views/orchestrator/JobDetailView.svelte` |
| `deleteTask` | — |
| `listAttention` | `stores/attentionStore.svelte.ts` |
| `resolveAttention` | `stores/attentionStore.svelte.ts` |
| `decomposeTask` | `views/orchestrator/TasksView.svelte` |
| `registerFleetNode` | `components/orchestrator/RegisterFleetNodeDialog.svelte` |
| `removeFleetNode` | `components/orchestrator/FleetList.svelte`, `views/orchestrator/FleetNodeDetailView.svelte` |
| `disableFleetNode` | `views/orchestrator/FleetNodeDetailView.svelte` |
| `enableFleetNode` | `views/orchestrator/FleetNodeDetailView.svelte` |
| `deployFleetNode` | `components/orchestrator/DeployFleetNodeDialog.svelte` |
| `inference` | `views/orchestrator/InferenceView.svelte` |
| `inferenceStream` | `views/orchestrator/InferenceView.svelte` |

### `auth`

`AuthClient`

| Method | Console |
|--------|---------|
| `authValidate` | `stores/auth.svelte.ts` |
| `authLogin` | — |
| `webAuthnBeginLogin` | `views/orchestrator/LoginView.svelte` |
| `webAuthnFinishLogin` | `views/orchestrator/LoginView.svelte` |
| `loginPIV` | `views/orchestrator/LoginView.svelte` |
| `registerBegin` | `views/orchestrator/RegisterView.svelte` |
| `registerFinish` | `views/orchestrator/RegisterView.svelte` |
| `logout` | `views/MainApp.svelte` |

### `data`

`DataClient`

| Method | Console |
|--------|---------|
| `kvList` | `views/data/KVStoreView.svelte` |
| `kvGet` | — |
| `kvPut` | `views/data/KVStoreView.svelte` |
| `kvDelete` | `views/data/KVStoreView.svelte` |

### `vectors`

`VectorsClient`

| Method | Console |
|--------|---------|
| `listNamespaces` | `views/data/VectorsView.svelte` |
| `createNamespace` | `views/data/VectorsView.svelte` |
| `deleteNamespace` | `views/data/VectorsView.svelte` |
| `getNamespace` | — |
| `getNamespaceStats` | — |
| `rebuildIndex` | — |
| `getIndexProgress` | — |
| `searchSimilar` | `views/data/VectorsView.svelte` |
| `health` | — |
| `clusterStats` | — |
| `hybridSearch` | — |
| `searchByMetadata` | — |

### `timeseries`

`TimeSeriesClient`

| Method | Console |
|--------|---------|
| `write` | `views/data/TimeSeriesView.svelte` |
| `query` | `views/data/TimeSeriesView.svelte` |
| `listMetrics` | `views/data/TimeSeriesView.svelte` |
| `deleteSeries` | `views/data/TimeSeriesView.svelte` |
| `getRetention` | `views/data/TimeSeriesView.svelte` |
| `setRetention` | `views/data/TimeSeriesView.svelte` |
| `writeBatch` | — |
| `getRetentionPolicy` | — |
| `setRetentionPolicy` | — |

### `objects`

`ObjectsClient`

| Method | Console |
|--------|---------|
| `listObjects` | `views/data/ObjectsView.svelte` |
| `getObject` | `views/data/ObjectsView.svelte` |
| `putObject` | `views/data/ObjectsView.svelte` |
| `deleteObject` | `views/data/ObjectsView.svelte` |
| `batchPut` | — |
| `batchGet` | — |
| `batchDelete` | — |

### `rag`

`RAGClient`

| Method | Console |
|--------|---------|
| `query` | `views/ai/RAGView.svelte` |
| `buildContext` | `views/ai/RAGView.svelte` |
| `listDocuments` | `views/ai/RAGView.svelte` |
| `getDocument` | — |
| `deleteDocument` | `views/ai/RAGView.svelte` |
| `reindexDocument` | `views/ai/RAGView.svelte` |

### `embeddings`

`EmbeddingsClient`

| Method | Console |
|--------|---------|
| `generate` | `views/ai/EmbeddingsView.svelte` |
| `listProviders` | `views/ai/EmbeddingsView.svelte` |
| `setDefaultProvider` | `views/ai/EmbeddingsView.svelte` |
| `setProviderStatus` | `views/ai/EmbeddingsView.svelte` |
| `getCacheStats` | `views/ai/EmbeddingsView.svelte` |
| `clearCache` | `views/ai/EmbeddingsView.svelte` |
| `getProvider` | `views/ai/EmbeddingsView.svelte` |

### `messaging`

`MessagingClient`

| Method | Console |
|--------|---------|
| `listChannels` | `views/async/MessagingView.svelte` |
| `createChannel` | `views/async/MessagingView.svelte` |
| `deleteChannel` | `views/async/MessagingView.svelte` |
| `publish` | `views/async/MessagingView.svelte` |
| `subscribe` | `views/async/MessagingView.svelte` |
| `unsubscribe` | `views/async/MessagingView.svelte` |
| `getStats` | `views/async/MessagingView.svelte` |
| `getChannelStats` | `views/async/MessagingView.svelte` |
| `getDedupStats` | `views/async/MessagingView.svelte` |

### `scheduler`

`SchedulerClient`

| Method | Console |
|--------|---------|
| `listJobs` | `lib/refs/providers.ts`, `views/SystemDashboard.svelte`, `views/async/SchedulerView.svelte` |
| `createJob` | `views/async/SchedulerView.svelte` |
| `deleteJob` | `views/async/SchedulerView.svelte` |
| `triggerJob` | `views/async/SchedulerView.svelte` |
| `pauseJob` | `views/async/SchedulerView.svelte` |
| `resumeJob` | `views/async/SchedulerView.svelte` |
| `updateJob` | `views/async/SchedulerView.svelte` |
| `getStatus` | — |
| `registerNode` | — |
| `renewNode` | — |
| `deregisterNode` | — |
| `getNode` | — |
| `listNodes` | — |
| `cordonNode` | — |
| `uncordonNode` | — |
| `drainNode` | — |
| `place` | — |
| `release` | — |
| `getPlacement` | — |
| `listPlacements` | — |

### `projects`

`ProjectsClient`

| Method | Console |
|--------|---------|
| `createProject` | `views/orchestrator/ProjectsView.svelte` |
| `getProject` | — |
| `updateProject` | `views/orchestrator/ProjectsView.svelte` |
| `deleteProject` | `views/orchestrator/ProjectsView.svelte` |
| `listProjects` | `views/orchestrator/ProjectsView.svelte`, `views/orchestrator/TaskDetailView.svelte` |
| `listProjectsPage` | `lib/refs/providers.ts`, `stores/referenceOptions.svelte.ts` |
| `grantFleetNodeRole` | `views/orchestrator/ProjectsView.svelte` |
| `revokeFleetNodeRole` | `views/orchestrator/ProjectsView.svelte` |

### `sdlc`

`SdlcClient`

| Method | Console |
|--------|---------|
| `forges` | `views/orchestrator/ProjectsView.svelte` |
| `bind` | `views/orchestrator/ProjectsView.svelte` |
| `unbind` | `views/orchestrator/ProjectsView.svelte` |
| `binding` | `components/orchestrator/SdlcReviewerPicker.svelte`, `views/orchestrator/ProjectsView.svelte` |
| `delivery` | — |
| `onboard` | `views/orchestrator/ProjectsView.svelte` |
| `conformance` | `views/orchestrator/ProjectsView.svelte` |
| `openWork` | — |
| `reviewer` | `components/orchestrator/SdlcReviewerPicker.svelte` |
| `setReviewer` | `components/orchestrator/SdlcReviewerPicker.svelte` |
| `clearReviewer` | `components/orchestrator/SdlcReviewerPicker.svelte` |
| `fileIssue` | `views/orchestrator/ProjectsView.svelte` |
| `collaborators` | `views/orchestrator/ProjectsView.svelte` |
| `adoptIssue` | — |

### `accounts`

`AccountsClient`

| Method | Console |
|--------|---------|
| `createAccount` | `views/orchestrator/AccountsView.svelte` |
| `getAccount` | — |
| `listAccounts` | `components/orchestrator/AccountSetupBanner.svelte`, `views/orchestrator/AccountsView.svelte` |
| `listAccountsPage` | `lib/refs/providers.ts` |
| `updateAccount` | `components/orchestrator/AccountEditDialog.svelte` |
| `deleteAccount` | `views/orchestrator/AccountsView.svelte` |
| `rotateAccountCredential` | `views/orchestrator/AccountsView.svelte` |
| `revokeAccount` | `views/orchestrator/AccountsView.svelte` |
| `setDefaultAccount` | `views/orchestrator/AccountsView.svelte` |
| `getAccountUsage` | `views/orchestrator/AccountsView.svelte` |

### `prompts`

`PromptsClient`

| Method | Console |
|--------|---------|
| `listPrompts` | `views/orchestrator/PromptsView.svelte` |
| `getPrompt` | `views/orchestrator/PromptsView.svelte` |
| `getEffectivePrompt` | `views/orchestrator/PromptsView.svelte` |
| `diffPrompt` | `views/orchestrator/PromptsView.svelte` |
| `getPromptHistory` | `views/orchestrator/PromptsView.svelte` |
| `putPrompt` | `views/orchestrator/PromptsView.svelte` |
| `rollbackPrompt` | `views/orchestrator/PromptsView.svelte` |
| `resetPrompt` | `views/orchestrator/PromptsView.svelte` |

### `agents`

`AgentsClient`

| Method | Console |
|--------|---------|
| `listAgents` | `components/orchestrator/StartJobDialog.svelte` |
| `getAgent` | `components/orchestrator/AgentSpendLimitsEditor.svelte` |
| `createAgent` | — |
| `updateAgent` | `components/orchestrator/AgentSpendLimitsEditor.svelte` |
| `deleteAgent` | — |
| `agentUsedBy` | — |
| `listPools` | `components/orchestrator/StartJobDialog.svelte` |
| `getPool` | — |
| `createPool` | — |
| `updatePool` | — |
| `deletePool` | — |
| `poolUsedBy` | — |

### `iam`

`IAMClient`

| Method | Console |
|--------|---------|
| `listUsers` | `lib/refs/providers.ts`, `views/security/IAMView.svelte` |
| `createUser` | `views/security/IAMView.svelte` |
| `updateUser` | `views/security/IAMView.svelte` |
| `deleteUser` | `views/security/IAMView.svelte` |
| `assignRoleToUser` | `views/security/IAMView.svelte` |
| `revokeRoleFromUser` | `views/security/IAMView.svelte` |
| `listSessions` | — |
| `getSession` | — |
| `revokeSession` | — |
| `revokeAllSessions` | — |
| `revokeOtherSessions` | — |
| `listWebAuthnCredentials` | — |
| `deleteAllWebAuthnCredentials` | — |
| `deleteWebAuthnCredential` | — |
| `createAccountLink` | — |
| `listAccountLinks` | — |
| `deleteAccountLink` | — |
| `getMFAStatus` | — |
| `disableMFA` | — |
| `beginMFAEnrollment` | — |
| `completeMFAEnrollment` | — |
| `cancelMFAEnrollment` | — |
| `beginMFAChallenge` | — |
| `verifyMFAChallenge` | — |
| `getBackupCodeStatus` | — |
| `generateBackupCodes` | — |
| `listTenants` | `lib/refs/providers.ts`, `views/MainApp.svelte`, `views/security/IAMView.svelte`, `views/security/TenantBarrierView.svelte` |
| `createTenant` | `views/security/IAMView.svelte` |
| `updateTenant` | `views/security/IAMView.svelte` |
| `deleteTenant` | `views/security/IAMView.svelte` |
| `getTenant` | — |
| `getUser` | — |
| `listUserSessions` | — |
| `revokeAllUserSessions` | — |
| `listApps` | — |
| `registerApp` | — |
| `getApp` | — |
| `updateApp` | — |
| `deleteApp` | — |
| `rotateAppSecret` | — |
| `updateTenantQuotas` | — |
| `updateTenantEntitlements` | — |
| `provisionTenant` | — |
| `listRoles` | `lib/refs/providers.ts`, `views/security/IAMView.svelte` |
| `createRole` | `views/security/IAMView.svelte` |
| `updateRole` | `views/security/IAMView.svelte` |
| `listAuditEvents` | — |
| `getAuditEvent` | — |
| `recordAuditEvent` | — |
| `deleteAuditEventsBefore` | — |
| `listImpersonations` | — |
| `startImpersonation` | — |
| `endImpersonation` | — |
| `listUserImpersonations` | — |
| `getRole` | — |
| `registerProvider` | — |
| `listProviders` | — |
| `getProvider` | — |
| `updateProvider` | — |
| `deleteProvider` | — |
| `deleteRole` | `views/security/IAMView.svelte` |
| `reconcileRoles` | `views/security/IAMView.svelte` |
| `listPolicies` | `views/security/IAMView.svelte` |
| `createPolicy` | `views/security/IAMView.svelte` |
| `updatePolicy` | `views/security/IAMView.svelte` |
| `deletePolicy` | `views/security/IAMView.svelte` |
| `getPolicy` | — |
| `validatePolicy` | — |
| `testPolicy` | — |
| `simulatePolicy` | — |
| `getEffectivePermissions` | — |
| `getInvite` | `views/security/InviteActivateView.svelte` |
| `activateFIDO2Begin` | `views/security/InviteActivateView.svelte` |
| `activateFIDO2Finish` | `views/security/InviteActivateView.svelte` |
| `activatePIV` | `views/security/InviteActivateView.svelte` |
| `grantConsent` | `views/security/IAMView.svelte` |
| `listUserConsents` | `views/security/IAMView.svelte` |
| `getConsent` | — |
| `withdrawConsent` | `views/security/IAMView.svelte` |
| `requestDataExport` | `views/security/IAMView.svelte` |
| `getExportStatus` | `views/security/IAMView.svelte` |
| `downloadExport` | `views/security/IAMView.svelte` |
| `requestDeletion` | `views/security/IAMView.svelte` |
| `getDeletionStatus` | `views/security/IAMView.svelte` |
| `cancelDeletion` | `views/security/IAMView.svelte` |

### `kms`

`KMSClient`

| Method | Console |
|--------|---------|
| `listKeys` | `lib/refs/providers.ts`, `views/SystemDashboard.svelte`, `views/security/KMSView.svelte` |
| `createKey` | `views/security/KMSView.svelte` |
| `rotateKey` | `views/security/KMSView.svelte` |
| `deleteKey` | `views/security/KMSView.svelte` |
| `encrypt` | — |
| `decrypt` | — |
| `listKeyVersions` | `views/security/KMSView.svelte` |
| `updateKeyStatus` | `views/security/KMSView.svelte` |
| `setDefaultKey` | `views/security/KMSView.svelte` |

### `secrets`

`SecretsClient`

| Method | Console |
|--------|---------|
| `listSecrets` | `lib/refs/providers.ts`, `views/security/SecretsView.svelte` |
| `storeSecret` | `lib/refs/providers.ts`, `views/security/SecretsView.svelte` |
| `getSecret` | `lib/refs/providers.ts`, `views/security/SecretsView.svelte` |
| `deleteSecret` | `views/security/SecretsView.svelte` |
| `rotateSecret` | `views/security/SecretsView.svelte` |
| `listVersions` | `views/security/SecretsView.svelte` |

### `ca`

`CAClient`

| Method | Console |
|--------|---------|
| `issueCertificate` | `views/security/CertificatesView.svelte` |
| `signCSR` | `views/security/CertificatesView.svelte` |
| `revokeCertificate` | `views/security/CertificatesView.svelte` |
| `verifyCertificate` | `views/security/CertificatesView.svelte` |
| `getCACertificate` | — |
| `caInfo` | `views/security/CertificatesView.svelte` |
| `getCABundle` | `views/security/CertificatesView.svelte` |
| `listCertificates` | `lib/refs/providers.ts`, `views/security/CertificatesView.svelte` |
| `generateCRL` | `views/security/CertificatesView.svelte` |
| `isRevoked` | `lib/refs/providers.ts`, `views/security/CertificatesView.svelte` |
| `xkmsGetCABundle` | — |
| `xkmsGetCACertificate` | — |
| `xkmsSignCSR` | — |
| `xkmsIssueCertificate` | — |
| `xkmsRevokeCertificate` | — |

### `trust`

`TrustClient`

| Method | Console |
|--------|---------|
| `crossSignedRootPool` | `views/security/TrustView.svelte` |
| `autoImportAIA` | `views/security/TrustView.svelte` |
| `publishDANE` | `views/security/TrustView.svelte` |

### `crypto`

`CryptoClient`

| Method | Console |
|--------|---------|
| `encrypt` | `views/security/CryptoView.svelte` |
| `decrypt` | `views/security/CryptoView.svelte` |
| `rewrap` | — |
| `sign` | `views/security/CryptoView.svelte` |
| `verify` | `views/security/CryptoView.svelte` |
| `hash` | `views/security/CryptoView.svelte` |
| `random` | `views/security/CryptoView.svelte` |
| `dataKey` | `views/security/CryptoView.svelte` |

### `dek`

`DEKClient`

| Method | Console |
|--------|---------|
| `createDEK` | — |
| `getDEK` | — |
| `listDEKs` | — |
| `rotateDEK` | — |
| `deleteDEK` | — |
| `getDEKStatus` | — |
| `setDefaultDEK` | — |
| `setDEKSafety` | — |
| `clearDEKSafety` | — |
| `startReencryption` | — |
| `getReencryptionProgress` | — |

### `attestation`

`AttestationClient`

| Method | Console |
|--------|---------|
| `putEndorsement` | — |
| `listEndorsements` | — |
| `deleteEndorsement` | — |
| `putReferenceValues` | — |
| `getReferenceValues` | — |
| `listReferenceValues` | — |
| `deleteReferenceValues` | — |

### `xkmsKeys`

`XKMSKeysClient`

| Method | Console |
|--------|---------|
| `listKeys` | — |
| `generateKey` | — |
| `getKey` | — |
| `deleteKey` | — |
| `rotateKey` | — |
| `encrypt` | — |
| `decrypt` | — |
| `sign` | — |
| `verify` | — |
| `listKeyVersions` | — |
| `enableAllKeyVersions` | — |
| `disableAllKeyVersions` | — |
| `enableKeyVersion` | — |
| `disableKeyVersion` | — |

### `piv`

`PIVClient`

| Method | Console |
|--------|---------|
| `listSlots` | — |
| `getCertificate` | — |
| `storeCertificate` | — |
| `deleteCertificate` | — |
| `generateKey` | — |
| `generateCSR` | — |

### `xkms`

`XKMSClient`

| Method | Console |
|--------|---------|
| `listBackends` | — |
| `getBackend` | — |
| `health` | — |
| `canSeal` | — |
| `seal` | — |
| `unseal` | — |
| `listCertificates` | — |
| `getCertificate` | — |
| `saveCertificate` | — |
| `deleteCertificate` | — |

### `clusterNodes`

`ClusterNodesClient`

| Method | Console |
|--------|---------|
| `listNodes` | — |
| `addNode` | — |
| `listNonLeaderNodes` | — |
| `removeNode` | — |
| `replaceNode` | — |

### `entities`

`EntitiesClient`

| Method | Console |
|--------|---------|
| `list` | — |
| `put` | — |
| `get` | — |
| `delete` | — |

### `kmsAdmin`

`KMSAdminClient`

| Method | Console |
|--------|---------|
| `getKeyMetadata` | — |
| `updateKeyMetadata` | — |
| `getKeyPolicy` | — |
| `setKeyPolicy` | — |
| `getKeyRotationPolicy` | — |
| `setKeyRotationPolicy` | — |
| `deleteKeyRotationPolicy` | — |

### `objectStorageAdmin`

`ObjectStorageAdminClient`

| Method | Console |
|--------|---------|
| `createBackend` | — |
| `updateBackend` | — |
| `deleteBackend` | — |
| `setBackendStatus` | — |
| `compactBackend` | — |
| `storageStats` | — |
| `runGarbageCollection` | — |
| `garbageCollectionProgress` | — |
| `repairObject` | — |

### `parameters`

`ParametersClient`

| Method | Console |
|--------|---------|
| `get` | — |
| `set` | — |
| `delete` | — |
| `list` | — |
| `getBatch` | — |
| `setBatch` | — |
| `deleteBatch` | — |
| `searchByTags` | — |

### `vectorAdmin`

`VectorAdminClient`

| Method | Console |
|--------|---------|
| `getGlobalStats` | — |
| `compactNamespace` | — |
| `getCompactionProgress` | — |
| `exportVectors` | — |
| `importVectors` | — |

### `xkmsFido2`

`XKMSFIDO2Client`

| Method | Console |
|--------|---------|
| `beginRegistration` | — |
| `finishRegistration` | — |
| `beginAddCredential` | — |
| `beginAuthentication` | — |
| `finishAuthentication` | — |

### `registry`

`RegistryClient`

| Method | Console |
|--------|---------|
| `register` | — |
| `renew` | — |
| `deregister` | — |
| `resolve` | — |

### `cache`

`CacheClient`

| Method | Console |
|--------|---------|
| `stats` | — |
| `clear` | — |
| `getConfig` | — |
| `updateConfig` | — |

### `dynamicSecrets`

`DynamicSecretsClient`

| Method | Console |
|--------|---------|
| `createRole` | `views/security/DynamicSecretsView.svelte` |
| `getRole` | — |
| `listRoles` | `views/security/DynamicSecretsView.svelte` |
| `deleteRole` | `views/security/DynamicSecretsView.svelte` |
| `generateCredential` | `views/security/DynamicSecretsView.svelte` |
| `renewLease` | `views/security/DynamicSecretsView.svelte` |
| `revokeLease` | `views/security/DynamicSecretsView.svelte` |
| `listLeases` | `views/security/DynamicSecretsView.svelte` |

### `barrier`

`BarrierClient`

| Method | Console |
|--------|---------|
| `status` | `views/security/BarrierView.svelte` |
| `initialize` | — |
| `unseal` | — |
| `seal` | — |
| `initializeShamir` | `views/security/BarrierView.svelte` |
| `unsealWithShare` | `views/security/BarrierView.svelte` |
| `unsealWithShares` | — |
| `rekey` | — |
| `generateRecoveryKeys` | — |
| `recoverWithKeys` | — |
| `deleteRecoveryKeys` | — |
| `recoveryStatus` | — |
| `generateRootToken` | — |
| `enableEncryption` | — |

### `tenantBarrier`

`TenantBarrierClient`

| Method | Console |
|--------|---------|
| `tenantBarrierInit` | `views/security/TenantBarrierView.svelte` |
| `tenantBarrierUnseal` | `views/security/TenantBarrierView.svelte` |
| `tenantBarrierUnsealShare` | `views/security/TenantBarrierView.svelte` |
| `tenantBarrierSeal` | `views/security/TenantBarrierView.svelte` |
| `tenantBarrierStatus` | `views/security/TenantBarrierView.svelte` |

### `ceremony`

`CeremonyClient`

| Method | Console |
|--------|---------|
| `initialize` | — |
| `status` | — |
| `claimCertBegin` | — |
| `claimCertComplete` | `views/security/CeremonyView.svelte` |
| `claimShareBegin` | — |
| `claimShareComplete` | `views/security/CeremonyView.svelte` |
| `signCSR` | — |
| `enrollExternalOfficer` | `views/security/CeremonyView.svelte` |

### `cluster`

`ClusterClient`

| Method | Console |
|--------|---------|
| `status` | `views/SystemDashboard.svelte`, `views/cluster/ClusterDashboard.svelte` |
| `listNodes` | `views/cluster/NodesView.svelte` |
| `leader` | — |
| `shardLeader` | — |
| `startRebalance` | — |
| `rebalanceStatus` | — |
| `rebalancePlan` | — |
| `startMigration` | — |
| `migrationStatus` | — |
| `cancelMigration` | — |

### `backups`

`BackupClient`

| Method | Console |
|--------|---------|
| `list` | `views/cluster/BackupView.svelte` |
| `create` | `views/cluster/BackupView.svelte` |
| `delete` | `views/cluster/BackupView.svelte` |
| `restore` | `views/cluster/BackupView.svelte` |
| `status` | — |
| `verify` | `views/cluster/BackupView.svelte` |

### `sshKeys`

`SSHKeysClient`

| Method | Console |
|--------|---------|
| `list` | `components/orchestrator/DeployFleetNodeDialog.svelte` |
| `create` | — |
| `get` | — |
| `remove` | — |
| `listScoped` | — |
| `getScoped` | — |
| `deleteScoped` | — |
| `exportPublic` | — |
| `sign` | — |
| `import_` | — |

### `ssh.keys`

`SSHKeysClient`

| Method | Console |
|--------|---------|
| `list` | — |
| `create` | `views/security/ssh/GenerateKeyModal.svelte` |
| `get` | — |
| `remove` | — |
| `listScoped` | `lib/refs/providers.ts`, `views/security/SSHKeysView.svelte` |
| `getScoped` | — |
| `deleteScoped` | `views/security/SSHKeysView.svelte` |
| `exportPublic` | — |
| `sign` | — |
| `import_` | `views/security/ssh/ImportKeyModal.svelte` |

### `ssh.knownHosts`

`SSHKnownHostsClient`

| Method | Console |
|--------|---------|
| `add` | `views/security/ssh/KnownHostsPanel.svelte` |
| `list` | `views/security/ssh/KnownHostsPanel.svelte` |
| `remove` | `views/security/ssh/KnownHostsPanel.svelte` |
| `verify` | — |

### `ssh.authorized`

`SSHAuthorizedKeysClient`

| Method | Console |
|--------|---------|
| `emit` | — |
| `verify` | — |
| `add` | — |
| `list` | — |
| `get` | — |
| `remove` | — |
