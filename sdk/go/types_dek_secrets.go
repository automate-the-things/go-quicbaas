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

// This file completes the root package's view of the secrets client. With
// this constructor and these aliases a consumer reaches every secrets
// operation, and names every request and response type, through sdk/go alone,
// without importing sdk/go/client/secrets, pkg/service or any generated
// api/proto type. The DEK client, go-qrdb's, is named in qrdb.go.

package quicbaas

import (
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/secrets"
)

// NewSecretsClient returns a secrets client over t; it returns nil for a nil transport.
func NewSecretsClient(t Transport) SecretsClient { return secrets.NewClient(t) }

// EnsureSecretRequest asks SecretsClient.Ensure for a secret, generating it on first access.
type EnsureSecretRequest = secrets.EnsureSecretRequest

// EnsureSecretResponse is the result of SecretsClient.Ensure.
type EnsureSecretResponse = secrets.EnsureSecretResponse

// GetSecretDataResponse is the stored payload a transport returns for the
// secrets service's GetData verb, the read behind SecretsClient.GetWithBytes.
// A custom transport must answer GetData with a *GetSecretDataResponse.
type GetSecretDataResponse = service.GetSecretResponse

// SecretStatus is the status of a secret, set with SecretsClient.UpdateStatus.
type SecretStatus = secrets.SecretStatus

const (
	// SecretStatusEnabled indicates the secret is active.
	SecretStatusEnabled = secrets.SecretStatusEnabled
	// SecretStatusDisabled indicates the secret is disabled.
	SecretStatusDisabled = secrets.SecretStatusDisabled
	// SecretStatusDeleted indicates the secret is deleted.
	SecretStatusDeleted = secrets.SecretStatusDeleted
)
