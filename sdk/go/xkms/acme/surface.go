// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package acme

// The rest of the go-xkms ACME SDK surface (#1662), so go-trusted-platform
// reaches the whole go-xkms ACME service through sdk/go and never imports
// go-xkms for it:
//
//   - the client's six transports (REST, gRPC, QUIC, MCP, Unix socket,
//     embedded) and the options that select and tune them;
//   - the RFC 8555 protocol model (directory, account, order,
//     authorization, challenge, certificate, statuses, revocation
//     reasons) with its request and response types and the RFC 8555
//     problem-type errors;
//   - ARI renewal info, the CAA validator and the HTTP-01 responder;
//   - the issuance seams: the pre-issuance and order-finalize hook
//     registries and the permanent-identifier URI SAN hook;
//   - the challenge verifiers (DNS-01, HTTP-01, endorse-01, enroll-01 and
//     the attestation verifier set with device-attest-01) and the
//     enrolment result;
//   - the ACME admin clients (accounts, orders, certificates, EAB, tenants,
//     tenant CAs, users, roles, status) and the workflow client.
//
// Every name is an alias of go-xkms's own: go-quicbaas adds no ACME code.

import xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"

type (
	ACMECAAValidator                = xkmsacme.ACMECAAValidator
	ACMECAAValidatorInterface       = xkmsacme.ACMECAAValidatorInterface
	ACMECAAValidatorParams          = xkmsacme.ACMECAAValidatorParams
	ACMECertificateAuthority        = xkmsacme.ACMECertificateAuthority
	ACMEChainInfo                   = xkmsacme.ACMEChainInfo
	ACMEChainOption                 = xkmsacme.ACMEChainOption
	ACMEChallengeClient             = xkmsacme.ACMEChallengeClient
	ACMEChallengeClientConfig       = xkmsacme.ACMEChallengeClientConfig
	ACMEComplianceConfig            = xkmsacme.ACMEComplianceConfig
	ACMEComplianceData              = xkmsacme.ACMEComplianceData
	ACMEDirectory                   = xkmsacme.ACMEDirectory
	ACMEEnroll01TCGCSRVerifier      = xkmsacme.ACMEEnroll01TCGCSRVerifier
	ACMEEnrollmentResult            = xkmsacme.ACMEEnrollmentResult
	ACMEErrCAADNSError              = xkmsacme.ACMEErrCAADNSError
	ACMEErrCAAValidationFailed      = xkmsacme.ACMEErrCAAValidationFailed
	ACMEErrURISANNotIA5             = xkmsacme.ACMEErrURISANNotIA5
	ACMEGlobalComplianceConfig      = xkmsacme.ACMEGlobalComplianceConfig
	ACMEMeta                        = xkmsacme.ACMEMeta
	ACMENonceGeneratorFunc          = xkmsacme.ACMENonceGeneratorFunc
	ACMEOrderFinalizeHookRegistry   = xkmsacme.ACMEOrderFinalizeHookRegistry
	ACMEPreIssuanceHook             = xkmsacme.ACMEPreIssuanceHook
	ACMEPreIssuanceHookContext      = xkmsacme.ACMEPreIssuanceHookContext
	ACMEPreIssuanceHookRegistry     = xkmsacme.ACMEPreIssuanceHookRegistry
	ACMERenewalInfo                 = xkmsacme.ACMERenewalInfo
	ACMERestService                 = xkmsacme.ACMERestService
	Account                         = xkmsacme.Account
	AccountStatus                   = xkmsacme.AccountStatus
	AdminAccountClient              = xkmsacme.AdminAccountClient
	AdminAccountInfo                = xkmsacme.AdminAccountInfo
	AdminCAStats                    = xkmsacme.AdminCAStats
	AdminCAStatus                   = xkmsacme.AdminCAStatus
	AdminCertificateClient          = xkmsacme.AdminCertificateClient
	AdminCertificateInfo            = xkmsacme.AdminCertificateInfo
	AdminCreateEABRequest           = xkmsacme.AdminCreateEABRequest
	AdminCreateEABResponse          = xkmsacme.AdminCreateEABResponse
	AdminCreateRoleRequest          = xkmsacme.AdminCreateRoleRequest
	AdminCreateTenantIntCARequest   = xkmsacme.AdminCreateTenantIntCARequest
	AdminCreateTenantRequest        = xkmsacme.AdminCreateTenantRequest
	AdminCreateTenantRootCARequest  = xkmsacme.AdminCreateTenantRootCARequest
	AdminCreateUserRequest          = xkmsacme.AdminCreateUserRequest
	AdminEABClient                  = xkmsacme.AdminEABClient
	AdminEABInfo                    = xkmsacme.AdminEABInfo
	AdminListAccountsRequest        = xkmsacme.AdminListAccountsRequest
	AdminListAccountsResponse       = xkmsacme.AdminListAccountsResponse
	AdminListCertsRequest           = xkmsacme.AdminListCertsRequest
	AdminListCertsResponse          = xkmsacme.AdminListCertsResponse
	AdminListEABRequest             = xkmsacme.AdminListEABRequest
	AdminListEABResponse            = xkmsacme.AdminListEABResponse
	AdminListOrdersRequest          = xkmsacme.AdminListOrdersRequest
	AdminListOrdersResponse         = xkmsacme.AdminListOrdersResponse
	AdminListRolesRequest           = xkmsacme.AdminListRolesRequest
	AdminListRolesResponse          = xkmsacme.AdminListRolesResponse
	AdminListTenantsRequest         = xkmsacme.AdminListTenantsRequest
	AdminListTenantsResponse        = xkmsacme.AdminListTenantsResponse
	AdminListUsersRequest           = xkmsacme.AdminListUsersRequest
	AdminListUsersResponse          = xkmsacme.AdminListUsersResponse
	AdminOrderClient                = xkmsacme.AdminOrderClient
	AdminOrderInfo                  = xkmsacme.AdminOrderInfo
	AdminPagination                 = xkmsacme.AdminPagination
	AdminRole                       = xkmsacme.AdminRole
	AdminRoleClient                 = xkmsacme.AdminRoleClient
	AdminStatusClient               = xkmsacme.AdminStatusClient
	AdminTenantCAClient             = xkmsacme.AdminTenantCAClient
	AdminTenantCAStatusInfo         = xkmsacme.AdminTenantCAStatusInfo
	AdminTenantClient               = xkmsacme.AdminTenantClient
	AdminTenantInfo                 = xkmsacme.AdminTenantInfo
	AdminTenantIntCAInfo            = xkmsacme.AdminTenantIntCAInfo
	AdminTenantRootCAInfo           = xkmsacme.AdminTenantRootCAInfo
	AdminUpdateIntCAStatusRequest   = xkmsacme.AdminUpdateIntCAStatusRequest
	AdminUpdateRoleRequest          = xkmsacme.AdminUpdateRoleRequest
	AdminUpdateTenantRequest        = xkmsacme.AdminUpdateTenantRequest
	AdminUpdateTenantStatusRequest  = xkmsacme.AdminUpdateTenantStatusRequest
	AdminUpdateUserRequest          = xkmsacme.AdminUpdateUserRequest
	AdminUser                       = xkmsacme.AdminUser
	AdminUserClient                 = xkmsacme.AdminUserClient
	Authorization                   = xkmsacme.Authorization
	AuthorizationStatus             = xkmsacme.AuthorizationStatus
	Certificate                     = xkmsacme.Certificate
	CertificateStatus               = xkmsacme.CertificateStatus
	Challenge                       = xkmsacme.Challenge
	ChallengeHandler                = xkmsacme.ChallengeHandler
	ChallengeHandlerFunc            = xkmsacme.ChallengeHandlerFunc
	ChallengeStatus                 = xkmsacme.ChallengeStatus
	ChallengeType                   = xkmsacme.ChallengeType
	CreateAccountRequest            = xkmsacme.CreateAccountRequest
	CreateAccountResponse           = xkmsacme.CreateAccountResponse
	CreateOrderRequest              = xkmsacme.CreateOrderRequest
	CreateOrderResponse             = xkmsacme.CreateOrderResponse
	DAOConditionOp                  = xkmsacme.DAOConditionOp
	DAOConditionTarget              = xkmsacme.DAOConditionTarget
	DeactivateAccountRequest        = xkmsacme.DeactivateAccountRequest
	DeactivateAuthorizationRequest  = xkmsacme.DeactivateAuthorizationRequest
	DeactivateAuthorizationResponse = xkmsacme.DeactivateAuthorizationResponse
	Directory                       = xkmsacme.Directory
	DirectoryMeta                   = xkmsacme.DirectoryMeta
	ErrorType                       = xkmsacme.ErrorType
	FinalizeOrderRequest            = xkmsacme.FinalizeOrderRequest
	FinalizeOrderResponse           = xkmsacme.FinalizeOrderResponse
	GetAccountRequest               = xkmsacme.GetAccountRequest
	GetAccountResponse              = xkmsacme.GetAccountResponse
	GetAuthorizationRequest         = xkmsacme.GetAuthorizationRequest
	GetAuthorizationResponse        = xkmsacme.GetAuthorizationResponse
	GetCertificateRequest           = xkmsacme.GetCertificateRequest
	GetCertificateResponse          = xkmsacme.GetCertificateResponse
	GetChallengeRequest             = xkmsacme.GetChallengeRequest
	GetChallengeResponse            = xkmsacme.GetChallengeResponse
	GetDirectoryRequest             = xkmsacme.GetDirectoryRequest
	GetDirectoryResponse            = xkmsacme.GetDirectoryResponse
	GetOrderRequest                 = xkmsacme.GetOrderRequest
	GetOrderResponse                = xkmsacme.GetOrderResponse
	HTTP01Responder                 = xkmsacme.HTTP01Responder
	HTTP01ResponderBindError        = xkmsacme.HTTP01ResponderBindError
	HTTP01ResponderConfig           = xkmsacme.HTTP01ResponderConfig
	HTTP01ResponderConfigError      = xkmsacme.HTTP01ResponderConfigError
	HTTP01ResponderShutdownError    = xkmsacme.HTTP01ResponderShutdownError
	KeyChangeRequest                = xkmsacme.KeyChangeRequest
	ListOrdersRequest               = xkmsacme.ListOrdersRequest
	ListOrdersResponse              = xkmsacme.ListOrdersResponse
	NewNonceRequest                 = xkmsacme.NewNonceRequest
	NewNonceResponse                = xkmsacme.NewNonceResponse
	Order                           = xkmsacme.Order
	OrderIdentifier                 = xkmsacme.OrderIdentifier
	OrderStatus                     = xkmsacme.OrderStatus
	RegisterRequest                 = xkmsacme.RegisterRequest
	RegisterResponse                = xkmsacme.RegisterResponse
	RespondToChallengeRequest       = xkmsacme.RespondToChallengeRequest
	RespondToChallengeResponse      = xkmsacme.RespondToChallengeResponse
	RevocationReason                = xkmsacme.RevocationReason
	RevokeCertificateRequest        = xkmsacme.RevokeCertificateRequest
	Transport                       = xkmsacme.Transport
	TransportType                   = xkmsacme.TransportType
	UpdateAccountRequest            = xkmsacme.UpdateAccountRequest
	UpdateAccountResponse           = xkmsacme.UpdateAccountResponse
	WorkflowCertRequest             = xkmsacme.WorkflowCertRequest
	WorkflowCertResponse            = xkmsacme.WorkflowCertResponse
	WorkflowClient                  = xkmsacme.WorkflowClient
	WorkflowInterface               = xkmsacme.WorkflowInterface
	WorkflowOption                  = xkmsacme.WorkflowOption
	WorkflowRevokeRequest           = xkmsacme.WorkflowRevokeRequest
)

const (
	ACMEAuthzTypeDNS                      = xkmsacme.ACMEAuthzTypeDNS
	ACMEAuthzTypeIP                       = xkmsacme.ACMEAuthzTypeIP
	ACMEAuthzTypePermanentIdentifier      = xkmsacme.ACMEAuthzTypePermanentIdentifier
	ACMEChallengeTypeDNS01                = xkmsacme.ACMEChallengeTypeDNS01
	ACMEChallengeTypeDeviceAttest01       = xkmsacme.ACMEChallengeTypeDeviceAttest01
	ACMEChallengeTypeEndorse01            = xkmsacme.ACMEChallengeTypeEndorse01
	ACMEChallengeTypeEnroll01             = xkmsacme.ACMEChallengeTypeEnroll01
	ACMEChallengeTypeHTTP01               = xkmsacme.ACMEChallengeTypeHTTP01
	ACMEStatusDeactivated                 = xkmsacme.ACMEStatusDeactivated
	ACMEStatusExpired                     = xkmsacme.ACMEStatusExpired
	ACMEStatusInvalid                     = xkmsacme.ACMEStatusInvalid
	ACMEStatusPending                     = xkmsacme.ACMEStatusPending
	ACMEStatusProcessing                  = xkmsacme.ACMEStatusProcessing
	ACMEStatusReady                       = xkmsacme.ACMEStatusReady
	ACMEStatusRevoked                     = xkmsacme.ACMEStatusRevoked
	ACMEStatusValid                       = xkmsacme.ACMEStatusValid
	AccountStatusDeactivated              = xkmsacme.AccountStatusDeactivated
	AccountStatusRevoked                  = xkmsacme.AccountStatusRevoked
	AccountStatusValid                    = xkmsacme.AccountStatusValid
	AuthorizationStatusDeactivated        = xkmsacme.AuthorizationStatusDeactivated
	AuthorizationStatusExpired            = xkmsacme.AuthorizationStatusExpired
	AuthorizationStatusInvalid            = xkmsacme.AuthorizationStatusInvalid
	AuthorizationStatusPending            = xkmsacme.AuthorizationStatusPending
	AuthorizationStatusRevoked            = xkmsacme.AuthorizationStatusRevoked
	AuthorizationStatusValid              = xkmsacme.AuthorizationStatusValid
	CertificateStatusExpired              = xkmsacme.CertificateStatusExpired
	CertificateStatusRevoked              = xkmsacme.CertificateStatusRevoked
	CertificateStatusValid                = xkmsacme.CertificateStatusValid
	ChallengeStatusInvalid                = xkmsacme.ChallengeStatusInvalid
	ChallengeStatusPending                = xkmsacme.ChallengeStatusPending
	ChallengeStatusProcessing             = xkmsacme.ChallengeStatusProcessing
	ChallengeStatusValid                  = xkmsacme.ChallengeStatusValid
	ChallengeTypeDNS01                    = xkmsacme.ChallengeTypeDNS01
	ChallengeTypeHTTP01                   = xkmsacme.ChallengeTypeHTTP01
	ChallengeTypeTLSALPN01                = xkmsacme.ChallengeTypeTLSALPN01
	DAOConditionCreate                    = xkmsacme.DAOConditionCreate
	DAOConditionMod                       = xkmsacme.DAOConditionMod
	DAOConditionVersion                   = xkmsacme.DAOConditionVersion
	DAOOpEqual                            = xkmsacme.DAOOpEqual
	DAOOpGreater                          = xkmsacme.DAOOpGreater
	DAOOpGreaterEqual                     = xkmsacme.DAOOpGreaterEqual
	DAOOpLess                             = xkmsacme.DAOOpLess
	DAOOpLessEqual                        = xkmsacme.DAOOpLessEqual
	DefaultHTTP01ResponderIdleTimeout     = xkmsacme.DefaultHTTP01ResponderIdleTimeout
	DefaultHTTP01ResponderReadTimeout     = xkmsacme.DefaultHTTP01ResponderReadTimeout
	DefaultHTTP01ResponderShutdownTimeout = xkmsacme.DefaultHTTP01ResponderShutdownTimeout
	DefaultHTTP01ResponderWriteTimeout    = xkmsacme.DefaultHTTP01ResponderWriteTimeout
	OrderStatusInvalid                    = xkmsacme.OrderStatusInvalid
	OrderStatusPending                    = xkmsacme.OrderStatusPending
	OrderStatusProcessing                 = xkmsacme.OrderStatusProcessing
	OrderStatusReady                      = xkmsacme.OrderStatusReady
	OrderStatusValid                      = xkmsacme.OrderStatusValid
	RevocationReasonAACompromise          = xkmsacme.RevocationReasonAACompromise
	RevocationReasonAffiliationChanged    = xkmsacme.RevocationReasonAffiliationChanged
	RevocationReasonCACompromise          = xkmsacme.RevocationReasonCACompromise
	RevocationReasonCertificateHold       = xkmsacme.RevocationReasonCertificateHold
	RevocationReasonCessationOfOperation  = xkmsacme.RevocationReasonCessationOfOperation
	RevocationReasonKeyCompromise         = xkmsacme.RevocationReasonKeyCompromise
	RevocationReasonPrivilegeWithdrawn    = xkmsacme.RevocationReasonPrivilegeWithdrawn
	RevocationReasonRemoveFromCRL         = xkmsacme.RevocationReasonRemoveFromCRL
	RevocationReasonSuperseded            = xkmsacme.RevocationReasonSuperseded
	RevocationReasonUnspecified           = xkmsacme.RevocationReasonUnspecified
	TransportEmbedded                     = xkmsacme.TransportEmbedded
	TransportGRPC                         = xkmsacme.TransportGRPC
	TransportMCP                          = xkmsacme.TransportMCP
	TransportQUIC                         = xkmsacme.TransportQUIC
	TransportREST                         = xkmsacme.TransportREST
	TransportUnix                         = xkmsacme.TransportUnix
)

var (
	ACMEAttestationVerifiers             = xkmsacme.ACMEAttestationVerifiers
	ACMEComputeDNS01ChallengeValue       = xkmsacme.ACMEComputeDNS01ChallengeValue
	ACMEErrAccountAlreadyExists          = xkmsacme.ACMEErrAccountAlreadyExists
	ACMEErrAccountDeactivated            = xkmsacme.ACMEErrAccountDeactivated
	ACMEErrAccountNotFound               = xkmsacme.ACMEErrAccountNotFound
	ACMEErrInvalidChallengeType          = xkmsacme.ACMEErrInvalidChallengeType
	ACMEResolveComplianceConfig          = xkmsacme.ACMEResolveComplianceConfig
	ACMEVerifyDNS01                      = xkmsacme.ACMEVerifyDNS01
	ACMEVerifyEndorse01                  = xkmsacme.ACMEVerifyEndorse01
	ACMEVerifyEnroll01                   = xkmsacme.ACMEVerifyEnroll01
	ACMEVerifyHTTP01                     = xkmsacme.ACMEVerifyHTTP01
	ErrACMEEnrollCAUnsupported           = xkmsacme.ErrACMEEnrollCAUnsupported
	ErrAccountDoesNotExist               = xkmsacme.ErrAccountDoesNotExist
	ErrAccountExists                     = xkmsacme.ErrAccountExists
	ErrAlreadyReplaced                   = xkmsacme.ErrAlreadyReplaced
	ErrAlreadyRevoked                    = xkmsacme.ErrAlreadyRevoked
	ErrAuthorizationExpired              = xkmsacme.ErrAuthorizationExpired
	ErrBadAttestationStatement           = xkmsacme.ErrBadAttestationStatement
	ErrBadCSR                            = xkmsacme.ErrBadCSR
	ErrBadNonce                          = xkmsacme.ErrBadNonce
	ErrBadPublicKey                      = xkmsacme.ErrBadPublicKey
	ErrBadRevocationReason               = xkmsacme.ErrBadRevocationReason
	ErrBadSignatureAlgorithm             = xkmsacme.ErrBadSignatureAlgorithm
	ErrCAA                               = xkmsacme.ErrCAA
	ErrCRLFailure                        = xkmsacme.ErrCRLFailure
	ErrCertificateExpired                = xkmsacme.ErrCertificateExpired
	ErrCertificateNotYetValid            = xkmsacme.ErrCertificateNotYetValid
	ErrChallengeTimeout                  = xkmsacme.ErrChallengeTimeout
	ErrCompoundError                     = xkmsacme.ErrCompoundError
	ErrConflict                          = xkmsacme.ErrConflict
	ErrConnectionFailure                 = xkmsacme.ErrConnectionFailure
	ErrDNS                               = xkmsacme.ErrDNS
	ErrDuplicate                         = xkmsacme.ErrDuplicate
	ErrExternalAccountRequired           = xkmsacme.ErrExternalAccountRequired
	ErrIncorrectResponse                 = xkmsacme.ErrIncorrectResponse
	ErrInternalServer                    = xkmsacme.ErrInternalServer
	ErrInvalidContact                    = xkmsacme.ErrInvalidContact
	ErrInvalidEmail                      = xkmsacme.ErrInvalidEmail
	ErrInvalidProfile                    = xkmsacme.ErrInvalidProfile
	ErrInvalidToken                      = xkmsacme.ErrInvalidToken
	ErrKeyGenerationFailure              = xkmsacme.ErrKeyGenerationFailure
	ErrMalformed                         = xkmsacme.ErrMalformed
	ErrMissingSCTs                       = xkmsacme.ErrMissingSCTs
	ErrOCSPFailure                       = xkmsacme.ErrOCSPFailure
	ErrOrderNotReady                     = xkmsacme.ErrOrderNotReady
	ErrPolicyViolation                   = xkmsacme.ErrPolicyViolation
	ErrRateLimit                         = xkmsacme.ErrRateLimit
	ErrRejectedIdentifier                = xkmsacme.ErrRejectedIdentifier
	ErrSerializationFailure              = xkmsacme.ErrSerializationFailure
	ErrSigningFailure                    = xkmsacme.ErrSigningFailure
	ErrStorageFailure                    = xkmsacme.ErrStorageFailure
	ErrTLSError                          = xkmsacme.ErrTLSError
	ErrTPMError                          = xkmsacme.ErrTPMError
	ErrTenantNotFound                    = xkmsacme.ErrTenantNotFound
	ErrTenantQuotaExceeded               = xkmsacme.ErrTenantQuotaExceeded
	ErrTenantSuspended                   = xkmsacme.ErrTenantSuspended
	ErrUnauthorized                      = xkmsacme.ErrUnauthorized
	ErrUnknownSerial                     = xkmsacme.ErrUnknownSerial
	ErrUnsupportedContact                = xkmsacme.ErrUnsupportedContact
	ErrUnsupportedIdentifier             = xkmsacme.ErrUnsupportedIdentifier
	ErrUserActionRequired                = xkmsacme.ErrUserActionRequired
	ErrVerificationFailure               = xkmsacme.ErrVerificationFailure
	IsDAOConditionFailed                 = xkmsacme.IsDAOConditionFailed
	NewACMECAAValidator                  = xkmsacme.NewACMECAAValidator
	NewACMEChallengeClient               = xkmsacme.NewACMEChallengeClient
	NewACMEPermanentIdentifierURISANHook = xkmsacme.NewACMEPermanentIdentifierURISANHook
	NewACMEPreIssuanceHookRegistry       = xkmsacme.NewACMEPreIssuanceHookRegistry
	NewACMEStorageFactoryFromKVStore     = xkmsacme.NewACMEStorageFactoryFromKVStore
	NewHTTP01Responder                   = xkmsacme.NewHTTP01Responder
	WithConnectionPool                   = xkmsacme.WithConnectionPool
	WithEmbedded                         = xkmsacme.WithEmbedded
	WithInsecure                         = xkmsacme.WithInsecure
	WithKeepalive                        = xkmsacme.WithKeepalive
	WithLogger                           = xkmsacme.WithLogger
	WithMaxRetryBackoff                  = xkmsacme.WithMaxRetryBackoff
	WithPoolAcquireTimeout               = xkmsacme.WithPoolAcquireTimeout
	WithPoolHealthInterval               = xkmsacme.WithPoolHealthInterval
	WithPoolMaxAge                       = xkmsacme.WithPoolMaxAge
	WithRetry                            = xkmsacme.WithRetry
	WithTLSConfig                        = xkmsacme.WithTLSConfig
)
