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

package rest

import sshclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/ssh"

// parameterStoreServiceName is the parameter store client's service name,
// which has no handler of its own.
const parameterStoreServiceName = "quicbaas.ParameterStore"

// requestCarriesBodySecret reports whether the body of a service's method
// carries a secret: a secret or parameter value, a provider credential, an
// imported private key, or the configuration of a secret generator or
// storage backend. Transport.Request marks the context of such a call
// (bodysecret.With), so the shared credential policy treats it as it does a
// credential header. The auth, IAM and FIDO2 handlers mark their own calls.
func requestCarriesBodySecret(service, method string) bool {
	switch {
	case isSecretsService(service):
		return method == "Store" || method == "Rotate"
	case isAccountService(service):
		return method == "Create" || method == "RotateCredential"
	case isSSHService(service):
		return method == sshclient.MethodImportKey
	case isKMSService(service):
		return method == "ImportKey"
	case isDynamicSecretsService(service):
		return method == "CreateRole"
	case isObjectStorageAdminService(service):
		return method == "CreateBackend" || method == "UpdateBackend"
	case service == parameterStoreServiceName:
		return method == "SetParameter" || method == "SetParameters"
	}
	return false
}
