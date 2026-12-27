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
	stderrors "errors"
	"strconv"
	"time"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// keyUseSystemActor names the actor of a key use made by the daemon itself.
const keyUseSystemActor = "system"

// KeyUseLogger records each use of a KMS key in the audit log.
// Implementations must be safe for concurrent use.
type KeyUseLogger interface {
	// LogKeyUse records one use, and returns an error when it was not
	// recorded.
	LogKeyUse(ctx context.Context, use iam.KeyUse) error
}

// The production audit logger records key use.
var _ KeyUseLogger = (*iam.NodeAuditLogger)(nil)

// WithKeyUseLogger sets the logger that records each use of a key.
func WithKeyUseLogger(logger KeyUseLogger) KMSServiceOption {
	return func(k *kmsServiceImpl) {
		k.keyUseLogger = logger
	}
}

// recordKeyUse writes one key use to the audit log. scopedKeyID is the
// tenant-scoped key reference; the event names the tenant and the key's own
// ID. A write that fails is logged and does not fail the operation, as for
// the key export and import audit records.
func (k *kmsServiceImpl) recordKeyUse(ctx context.Context, scopedKeyID, operation string, version uint64, outcome iam.AuditOutcome) {
	if k.keyUseLogger == nil {
		return
	}
	use := iam.KeyUse{
		Actor:      keyUseActor(ctx),
		TenantID:   tenantctx.SystemTenantID,
		KeyID:      scopedKeyID,
		KeyVersion: version,
		Operation:  operation,
		Outcome:    outcome,
		Timestamp:  time.Now(),
	}
	_, _, use.IPAddress = extractAuditContext(ctx)
	tenantID, err := prepareTenantContext(ctx)
	if err == nil && tenantID != "" {
		use.TenantID = tenantID
		if keyID := tenantStripKeyID(tenantID, scopedKeyID); keyID != "" {
			use.KeyID = keyID
		}
	}
	// The key was used whether or not the caller still waits for the reply,
	// so a cancelled request does not cancel its audit record.
	if err := k.keyUseLogger.LogKeyUse(context.WithoutCancel(ctx), use); err != nil && k.logger != nil {
		k.logger.WithError(err).WithFields(map[string]interface{}{
			"key_id":    use.KeyID,
			"operation": operation,
			"outcome":   string(outcome),
		}).Error("failed to write key use audit log")
	}
}

// keyUseActor returns who uses a key: the authenticated subject, the daemon
// itself, or nil for a caller that is not authenticated.
func keyUseActor(ctx context.Context) *iam.AuditActor {
	if subject, ok := auth.SubjectFromContext(ctx); ok && subject.Authenticated {
		actor := &iam.AuditActor{UserID: subject.ID, Username: subject.Username, Roles: subject.Roles}
		if subject.UserID != 0 {
			actor.UserID = strconv.FormatUint(subject.UserID, 10)
		}
		return actor
	}
	if auth.IsSystemContext(ctx) {
		return &iam.AuditActor{Username: keyUseSystemActor}
	}
	return nil
}

// keyUse is one use of a key by a crypto operation, filled in as the
// operation learns more about it.
type keyUse struct {
	operation string
	// version is the key version used; 0 when it is not known.
	version uint64
	// refused marks a refusal that the operation's error does not show.
	refused bool
}

// recordKeyUse records how a crypto operation's use of a key ended.
// succeeded is false for an operation that returned no response; err is the
// error it returned.
func (t *cryptoService) recordKeyUse(ctx context.Context, scopedKeyID string, use keyUse, succeeded bool, err error) {
	if t.kmsSvc == nil || t.kmsSvc.keyUseLogger == nil {
		return
	}
	outcome := iam.AuditOutcomeFailure
	switch {
	case succeeded:
		outcome = iam.AuditOutcomeSuccess
	case use.refused || isKeyUseRefusal(err):
		outcome = iam.AuditOutcomeDenied
	}
	// Every operation but decrypt uses the current version when it names
	// none; a decrypt uses the version its ciphertext names.
	if use.version == 0 && use.operation != "decrypt" {
		if current, verr := t.currentKeyVersion(ctx, scopedKeyID); verr == nil {
			use.version = current
		}
	}
	t.kmsSvc.recordKeyUse(ctx, scopedKeyID, use.operation, use.version, outcome)
}

// isKeyUseRefusal reports whether err refuses the use of a key: the key's
// policy, a disabled key version, or the key's usage limit.
func isKeyUseRefusal(err error) bool {
	var disabled *api.KeyDisabledError
	var limit *api.AEADLimitExceededError
	if stderrors.As(err, &disabled) || stderrors.As(err, &limit) {
		return true
	}
	// A refusal can be wrapped in an error with another code.
	var qbErr *errors.QBError
	for stderrors.As(err, &qbErr) {
		if qbErr.Code == errors.ErrForbidden {
			return true
		}
		err = qbErr.Err
	}
	return false
}

// ciphertextVersion returns the key version ciphertext records, or 0 when it
// records none.
func ciphertextVersion(ciphertext []byte) uint64 {
	version, err := kms.CiphertextKeyVersion(ciphertext)
	if err != nil {
		return 0
	}
	return version
}

// batchKeyUses returns one decrypt use for each key version the batch's
// ciphertexts record.
func batchKeyUses(items []BatchDecryptItem) []keyUse {
	var uses []keyUse
	seen := make(map[uint64]struct{})
	for _, item := range items {
		version := ciphertextVersion(item.Ciphertext)
		if _, ok := seen[version]; ok {
			continue
		}
		seen[version] = struct{}{}
		uses = append(uses, keyUse{operation: "decrypt", version: version})
	}
	return uses
}
