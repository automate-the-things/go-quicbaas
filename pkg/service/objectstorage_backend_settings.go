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

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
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
// the caller's tenant, which the caller must be allowed to read. The secret
// is read when the store is opened and handed to the catalog as
// BackendConfig.OpenSettings, which it does not keep, so no stored setting a
// request wrote is a credential.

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
// never the value. With allowClear, as an update has it, an empty reference
// is accepted: it removes the reference.
func checkBackendSettings(backendType string, settings map[string]string, allowClear bool) error {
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
			if allowClear && settings[key] == "" {
				continue
			}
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

// mergeBackendSettings returns existing with update applied. A reference
// replaces the plain setting of the same credential, and an empty reference
// removes the reference.
func mergeBackendSettings(existing, update map[string]string) map[string]string {
	merged := copyBackendSettings(existing)
	if merged == nil {
		merged = make(map[string]string, len(update))
	}
	for key, value := range update {
		credential, isRef := backendSecretRefCredential(key)
		if isRef && value == "" {
			delete(merged, key)
			continue
		}
		merged[key] = value
		if isRef {
			delete(merged, credential)
		}
	}
	return merged
}

// checkNoPlaintextCredential refuses settings that hold a secret reference
// next to a plaintext credential, as a partial migration of a backend from
// the server configuration would leave them.
func checkNoPlaintextCredential(backendType string, settings map[string]string) error {
	if !backendHasSecretRefs(settings) {
		return nil
	}
	for _, credential := range backendSettingsByType[strings.ToLower(backendType)].credentials {
		if _, ok := settings[credential]; ok {
			return api.NewInvalidInputError(fmt.Sprintf(
				"%s backend still holds the plaintext credential %q: send %q in the same update, so no plaintext credential remains",
				backendType, credential, credential+backendSecretRefSuffix))
		}
	}
	return nil
}

// Permission a caller needs to have a secret read for a backend: the one the
// transports ask of a secret read.
const (
	backendSecretResource = interfaces.ResourceSecrets
	backendSecretAction   = "read"
)

// backendSecrets is what a backend's credential references are resolved with.
type backendSecrets struct {
	// service reads the secrets. With none, a reference is unavailable.
	service SecretsService

	// authz decides whether the caller may read secrets. With none, only a
	// system context may: a transport can pass on a remote caller without an
	// identity, so a missing one does not mark a caller as in-process.
	authz qrdbsdk.Authorizer
}

// authorize refuses a caller that may not read tenantID's secrets. Without
// this, a caller allowed to administer backends could have any secret sent
// to a storage endpoint of its choosing. A check that could not be made is
// reported as the reference setting field, naming ref, being unavailable.
func (b backendSecrets) authorize(ctx context.Context, tenantID, field, ref string) error {
	const op = "admin.authorizeBackendSecrets"
	if auth.IsSystemContext(ctx) {
		return nil
	}
	unavailable := func(cause error) error {
		return &dberrors.QBError{Code: dberrors.ErrUnavailable, Op: op, Err: &dberrors.ReferenceUnavailableError{
			Field: field, Kind: dberrors.ReferenceKindSecret, Ref: ref, Err: cause}}
	}
	if b.authz == nil {
		return unavailable(errors.New("no authorizer is attached to check secrets:read"))
	}
	identity := qrdbsdk.IdentityFromContext(ctx)
	if identity == nil {
		return &dberrors.QBError{Code: dberrors.ErrForbidden, Op: op,
			Err: errors.New("a secret reference needs an authenticated caller with secrets:read")}
	}
	err := b.authz.Authorize(tenantctx.WithTenant(ctx, tenantID), identity, backendSecretResource, backendSecretAction)
	if err == nil {
		return nil
	}
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	if errors.As(err, &rbacDenied) || errors.As(err, &abacDenied) {
		return &dberrors.QBError{Code: dberrors.ErrForbidden, Op: op,
			Err: fmt.Errorf("a secret reference needs secrets:read: %w", err)}
	}
	return unavailable(fmt.Errorf("secrets:read could not be checked: %w", err))
}

// resolve reads the secret each reference in settings names in tenantID and
// returns them keyed by the engine's credential name, for
// BackendConfig.OpenSettings. It returns nil when settings hold no reference.
// The caller must hold secrets:read. A missing secret is an invalid input, a
// denied read forbidden and an unavailable store an unavailable error.
func (b backendSecrets) resolve(ctx context.Context, tenantID string, settings map[string]string) (map[string]string, error) {
	var open map[string]string
	authorized := false
	for _, key := range sortedSettingKeys(settings) {
		credential, ok := backendSecretRefCredential(key)
		if !ok {
			continue
		}
		if !authorized {
			if err := b.authorize(ctx, tenantID, key, settings[key]); err != nil {
				return nil, err
			}
			authorized = true
		}
		data, err := requireSecretRef(ctx, b.service, tenantID, key, settings[key])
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
// transports map: a missing secret is an invalid input, a denied read is
// forbidden and a store that could not answer is unavailable.
func backendReferenceError(err error) error {
	var notFound *dberrors.ReferenceNotFoundError
	if errors.As(err, &notFound) {
		return &dberrors.QBError{Code: dberrors.ErrInvalidInput, Op: "admin.resolveBackendSecrets", Err: err}
	}
	var unavailable *dberrors.ReferenceUnavailableError
	if errors.As(err, &unavailable) {
		// A store that answered with a denial is not an outage: retrying
		// does not help, a permission or a configuration change does.
		var denial *dberrors.QBError
		if errors.As(unavailable.Err, &denial) &&
			(denial.Code == dberrors.ErrForbidden || denial.Code == dberrors.ErrCrossTenantAccess) {
			return &dberrors.QBError{Code: denial.Code, Op: "admin.resolveBackendSecrets",
				Err: fmt.Errorf("backend setting %q: reading the secret was denied: %w", unavailable.Field, unavailable.Err)}
		}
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
