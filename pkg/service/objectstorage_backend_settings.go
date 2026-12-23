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

package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// =============================================================================
// Storage backend settings
// =============================================================================
//
// A backend created or updated through the admin service takes its
// credentials only as secret references: the setting named after the
// credential plus backendSecretRefSuffix holds the short name of a secret in
// the caller's tenant. The secret is read when the store is opened and handed
// to the catalog as BackendConfig.OpenSettings, which it does not keep, so
// every stored setting can be read back.

// backendSecretRefSuffix turns a credential's name into the name of the
// setting that names its secret.
const backendSecretRefSuffix = "_secret_ref"

// backendSettingNames lists the settings the storage engine reads for one
// backend type, and the credentials it takes.
type backendSettingNames struct {
	settings    []string
	credentials []string
}

// backendSettingsByType holds, for each lower-cased backend type, the
// settings and credentials the storage engine reads. It ignores any other
// setting, so the admin service refuses one.
var backendSettingsByType = map[string]backendSettingNames{
	"local": {
		settings: []string{"path", "lifecycleManagerType", "lifecyclePolicyFile", "runLifecycle"},
	},
	"s3": {
		settings:    []string{"bucket", "region", "endpoint", "forcePathStyle"},
		credentials: []string{"accessKey", "secretKey"},
	},
	"minio": {
		settings:    []string{"bucket", "region", "endpoint"},
		credentials: []string{"accessKey", "secretKey"},
	},
	"gcs": {
		settings: []string{"bucket", "skip_client"},
	},
	"azure": {
		settings:    []string{"accountName", "containerName", "endpoint", "subscriptionID", "resourceGroup"},
		credentials: []string{"accountKey"},
	},
	"memory": {},
}

// accepted returns the setting names a request may send for the type, sorted.
func (n backendSettingNames) accepted() []string {
	names := make([]string, 0, len(n.settings)+len(n.credentials))
	names = append(names, n.settings...)
	for _, credential := range n.credentials {
		names = append(names, credential+backendSecretRefSuffix)
	}
	sort.Strings(names)
	return names
}

func containsName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// sortedSettingKeys returns the keys of settings in sorted order, so that a
// check reports the same key on every call.
func sortedSettingKeys(settings map[string]string) []string {
	keys := make([]string, 0, len(settings))
	for key := range settings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// backendSecretRefCredential returns the credential a secret reference
// setting names, and whether key is such a setting.
func backendSecretRefCredential(key string) (string, bool) {
	credential, ok := strings.CutSuffix(key, backendSecretRefSuffix)
	if !ok || credential == "" {
		return "", false
	}
	return credential, true
}

// backendHasSecretRefs reports whether settings hold a secret reference.
func backendHasSecretRefs(settings map[string]string) bool {
	for key := range settings {
		if _, ok := backendSecretRefCredential(key); ok {
			return true
		}
	}
	return false
}

// copyBackendSettings returns a copy of settings, or nil for nil.
func copyBackendSettings(settings map[string]string) map[string]string {
	if settings == nil {
		return nil
	}
	out := make(map[string]string, len(settings))
	for k, v := range settings {
		out[k] = v
	}
	return out
}

// backendCallerTenant returns the caller's tenant, with the system tenant by
// its ID: it owns the secrets the caller's references name.
func backendCallerTenant(ctx context.Context) (string, error) {
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return "", err
	}
	if tenantID == "" {
		tenantID = tenantctx.SystemTenantID
	}
	return tenantID, nil
}

// checkBackendSecretOwner refuses a settings update by a tenant of a backend
// whose references name another tenant's secrets. An update that sends no
// settings, such as one of the tier alone, is allowed.
func checkBackendSecretOwner(existing *catalog.BackendConfig, tenantID string, update map[string]string) error {
	if len(update) == 0 || !backendHasSecretRefs(existing.Settings) {
		return nil
	}
	if existing.SecretTenant != tenantID {
		return api.NewCrossTenantAccessError("admin.UpdateBackend")
	}
	return nil
}

// checkBackendSettings checks the settings one request sends for a backend
// type. Each refusal is an invalid input that names the type and the key and
// never the value.
func checkBackendSettings(backendType string, settings map[string]string) error {
	if len(settings) == 0 {
		return nil
	}
	keys := sortedSettingKeys(settings)
	names, ok := backendSettingsByType[strings.ToLower(backendType)]
	if !ok {
		return api.NewInvalidInputError(fmt.Sprintf(
			"backend type %q is unknown, so its setting %q is refused", backendType, keys[0]))
	}
	for _, key := range keys {
		if containsName(names.credentials, key) {
			return api.NewInvalidInputError(fmt.Sprintf(
				"%s backend setting %q is a plaintext credential and is refused: send %q with the name of a secret in your tenant",
				backendType, key, key+backendSecretRefSuffix))
		}
		if credential, ok := backendSecretRefCredential(key); ok && containsName(names.credentials, credential) {
			if err := checkBackendSecretRef(backendType, key, settings[key]); err != nil {
				return err
			}
			continue
		}
		if !containsName(names.settings, key) {
			accepted := "none"
			if list := names.accepted(); len(list) > 0 {
				accepted = strings.Join(list, ", ")
			}
			return api.NewInvalidInputError(fmt.Sprintf(
				"%s backend setting %q is unknown; accepted settings: %s", backendType, key, accepted))
		}
		if key == "endpoint" && strings.ContainsAny(settings[key], "@?") {
			return api.NewInvalidInputError(fmt.Sprintf(
				"%s backend setting %q must carry no credential: user information and a query are refused", backendType, key))
		}
	}
	return nil
}

// resolveBackendSecrets reads the secret each reference in settings names in
// tenantID and returns them keyed by the engine's credential name, for
// BackendConfig.OpenSettings. It returns nil when settings hold no reference.
// A missing secret is an invalid input and an unavailable store an
// unavailable error, each wrapping the reference error.
func resolveBackendSecrets(ctx context.Context, secrets SecretsService, tenantID string, settings map[string]string) (map[string]string, error) {
	var open map[string]string
	for _, key := range sortedSettingKeys(settings) {
		credential, ok := backendSecretRefCredential(key)
		if !ok {
			continue
		}
		data, err := requireSecretRef(ctx, secrets, tenantID, key, settings[key])
		if err != nil {
			return nil, backendReferenceError(err)
		}
		if len(data) == 0 {
			return nil, api.NewInvalidInputError(fmt.Sprintf("backend setting %q names an empty secret", key))
		}
		if open == nil {
			open = make(map[string]string)
		}
		open[credential] = string(data)
	}
	return open, nil
}

// backendReferenceError wraps a reference error in a QBError whose code the
// transports map: a missing secret is an invalid input, a store that could
// not answer is unavailable.
func backendReferenceError(err error) error {
	var notFound *dberrors.ReferenceNotFoundError
	if errors.As(err, &notFound) {
		return &dberrors.QBError{Code: dberrors.ErrInvalidInput, Op: "admin.resolveBackendSecrets", Err: err}
	}
	var unavailable *dberrors.ReferenceUnavailableError
	if errors.As(err, &unavailable) {
		return &dberrors.QBError{Code: dberrors.ErrUnavailable, Op: "admin.resolveBackendSecrets", Err: err}
	}
	return err
}

// checkBackendSecretRef checks the value of a secret reference setting.
func checkBackendSecretRef(backendType, key, ref string) error {
	err := orchestration.ValidateAccountSecretRef(ref)
	if err == nil {
		return nil
	}
	var source *orchestration.AccountCredentialSourceError
	if errors.As(err, &source) {
		return api.NewInvalidInputError(fmt.Sprintf("%s backend setting %q: %s", backendType, key, source.Message))
	}
	return api.NewInvalidInputError(fmt.Sprintf("%s backend setting %q is not a valid secret name", backendType, key))
}
