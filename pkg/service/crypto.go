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

// Package service implements the unified service facade for QuicBaaS.
// This file contains the Crypto service implementation for encryption as a service.
package service

import (
	"bytes"
	"context"
	stderrors "errors"
	"strconv"
	"time"

	types "github.com/jeremyhahn/go-xkms/sdk/go"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/conv"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/metrics"
)

// =============================================================================
// Crypto Service Implementation
// =============================================================================

// cryptoService provides encryption-as-a-service operations.
// All cryptographic operations use keys managed by the CryptoManager
// without exposing key material to clients.
type cryptoService struct {
	cryptoManager interfaces.CryptoManager
	kmsManager    interfaces.KMSManager
	logger        interfaces.Logger
	metrics       *cryptoMetrics
	safetyTracker *AEADSafetyTracker
	// kmsSvc is the KMS service used for per-key authorization and audit.
	// When set together with authzEnabled, every crypto call is gated by
	// checkKeyAuthz before the underlying operation proceeds.
	kmsSvc       *kmsServiceImpl
	authzEnabled bool
}

// cryptoMetrics holds Prometheus metrics for crypto operations.
type cryptoMetrics struct {
	encryptOperationsTotal *metrics.CounterVec
	decryptOperationsTotal *metrics.CounterVec
	signOperationsTotal    *metrics.CounterVec
	verifyOperationsTotal  *metrics.CounterVec
	hmacOperationsTotal    *metrics.CounterVec
	operationDuration      *metrics.HistogramVec
	errorsByType           *metrics.CounterVec
}

// newCryptoService creates a new crypto service.
func newCryptoService(cryptoManager interfaces.CryptoManager, kmsManager interfaces.KMSManager, logger interfaces.Logger, safetyTracker *AEADSafetyTracker) *cryptoService {
	svc := &cryptoService{
		cryptoManager: cryptoManager,
		kmsManager:    kmsManager,
		logger:        logger,
		safetyTracker: safetyTracker,
	}

	// Initialize metrics
	svc.initMetrics()

	return svc
}

// checkKeyAuthz gates a crypto operation behind per-key authorization and
// emits a key-use audit event.  When kmsSvc is nil or authzEnabled is false
// the check is skipped (backward-compatible with existing deployments).
func (t *cryptoService) checkKeyAuthz(ctx context.Context, keyID, operation string) error {
	if !t.authzEnabled || t.kmsSvc == nil {
		return nil
	}
	return t.kmsSvc.checkKeyAuthz(ctx, keyID, operation)
}

// scopeKeyID resolves a caller-supplied key id under the caller's tenant,
// the same way every KMS verb does, so a crypto verb never addresses
// another tenant's key.
func scopeKeyID(ctx context.Context, keyID string) (string, error) {
	tenantID, err := prepareTenantContext(ctx)
	if err != nil {
		return "", err
	}
	return tenantScopedKeyID(tenantID, keyID), nil
}

// keyOperationError wraps a failed key operation. A key absent from the
// caller's tenant surfaces as not-found, mirroring the KMS verbs.
// KeyVersionDisabledError reports an operation refused because the key
// version it would use, or that sealed its input, is disabled.
type KeyVersionDisabledError struct {
	KeyID   string
	Version uint64
}

// Error implements the error interface.
func (e *KeyVersionDisabledError) Error() string {
	return "key " + e.KeyID + " version " + strconv.FormatUint(e.Version, 10) + " is disabled"
}

func keyOperationError(code errors.ErrorCode, op, operation string, err error) error {
	if stderrors.Is(err, kms.ErrKeyNotFound) {
		code = errors.ErrNotFound
	}
	return &errors.QBError{
		Code: code,
		Op:   op,
		Err:  &api.OperationFailedError{Operation: operation, Cause: err},
	}
}

// initMetrics initializes Prometheus metrics for crypto operations.
func (t *cryptoService) initMetrics() {
	t.metrics = &cryptoMetrics{
		encryptOperationsTotal: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "crypto",
			Name:      "encrypt_operations_total",
			Help:      "Total number of encrypt operations",
		}, []string{"key_id", "status"}),

		decryptOperationsTotal: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "crypto",
			Name:      "decrypt_operations_total",
			Help:      "Total number of decrypt operations",
		}, []string{"key_id", "status"}),

		signOperationsTotal: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "crypto",
			Name:      "sign_operations_total",
			Help:      "Total number of sign operations",
		}, []string{"key_id", "status"}),

		verifyOperationsTotal: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "crypto",
			Name:      "verify_operations_total",
			Help:      "Total number of verify operations",
		}, []string{"key_id", "status"}),

		hmacOperationsTotal: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "crypto",
			Name:      "hmac_operations_total",
			Help:      "Total number of HMAC operations",
		}, []string{"key_id", "status"}),

		operationDuration: metrics.NewHistogramVec(metrics.HistogramOpts{
			Namespace: "quicbaas",
			Subsystem: "crypto",
			Name:      "operation_duration_seconds",
			Help:      "Duration of crypto operations in seconds",
			Buckets:   []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1},
		}, []string{"operation"}),

		errorsByType: metrics.NewCounterVec(metrics.CounterOpts{
			Namespace: "quicbaas",
			Subsystem: "crypto",
			Name:      "errors_total",
			Help:      "Total crypto errors by type",
		}, []string{"error_type"}),
	}
}

// =============================================================================
// Symmetric Encryption Operations
// =============================================================================

// Encrypt encrypts plaintext data using a named encryption key.
func (t *cryptoService) Encrypt(ctx context.Context, req *EncryptRequest) (*EncryptResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("encrypt").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateEncryptRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.encryptOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "encrypt"); err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Track key usage before encryption (if tracker configured), against
	// the key's current version.
	var reserved uint64
	if t.safetyTracker != nil {
		defer t.safetyTracker.BeginKeyUse(scopedKeyID)()
		var err error
		if reserved, err = t.reserveKeyVersion(ctx, scopedKeyID, 0, 1, uint64(len(req.Plaintext))); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrEncryption,
				Op:   "crypto.Encrypt",
				Err:  err,
			}
		}
	}

	// Perform encryption
	ciphertext, err := t.cryptoManager.Encrypt(ctx, scopedKeyID, req.Plaintext, req.Context)
	if err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("encrypt_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.Encrypt", "encrypt data", err)
	}
	if t.safetyTracker != nil {
		if err := t.chargeSealedVersions(ctx, scopedKeyID, reserved, ciphertext); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrEncryption,
				Op:   "crypto.Encrypt",
				Err:  err,
			}
		}
	}
	if err := t.refuseDisabledOutputVersions(ctx, "crypto.Encrypt", req.KeyID, scopedKeyID, ciphertext); err != nil {
		return nil, err
	}

	keyVersion := t.sealedResponseVersion(ctx, scopedKeyID, ciphertext)

	resp := &EncryptResponse{
		KeyID:      req.KeyID,
		KeyVersion: keyVersion,
		Ciphertext: ciphertext,
		Nonce:      req.Nonce,
		Timestamp:  time.Now(),
	}

	t.metrics.encryptOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":      req.KeyID,
			"key_version": keyVersion,
			"data_size":   len(req.Plaintext),
		}).Debug("Encrypted data successfully")
	}

	return resp, nil
}

// keyVersion returns the current version of scopedKeyID as the KMS manager
// reports it. It returns 1 when no KMS manager is configured, the lookup
// fails, or the metadata carries no version.
func (t *cryptoService) keyVersion(ctx context.Context, scopedKeyID string) uint64 {
	var version uint64 = 1
	if t.kmsManager == nil {
		return version
	}
	keyInfo, err := t.kmsManager.GetKey(ctx, scopedKeyID)
	if err != nil {
		return version
	}
	switch info := keyInfo.(type) {
	case *kms.KeyMetadata:
		if info.Version > 0 {
			version = conv.ClampIntToUint64(info.Version)
		}
	case map[string]interface{}:
		if v, ok := info["version"].(uint64); ok {
			version = v
		}
	}
	return version
}

// sealedResponseVersion reports the key version an encrypt response carries:
// the version the ciphertexts are sealed under when they all name the same
// one, and otherwise the version this node's key metadata reports.
func (t *cryptoService) sealedResponseVersion(ctx context.Context, scopedKeyID string, ciphertexts ...[]byte) uint64 {
	var sealed uint64
	for _, ciphertext := range ciphertexts {
		version := sealedKeyVersion(ciphertext)
		if version == 0 || (sealed != 0 && version != sealed) {
			return t.keyVersion(ctx, scopedKeyID)
		}
		sealed = version
	}
	if sealed == 0 {
		return t.keyVersion(ctx, scopedKeyID)
	}
	return sealed
}

// cryptoItemFunc encrypts or decrypts one item under keyID bound to encContext.
type cryptoItemFunc func(ctx context.Context, keyID string, data, encContext []byte) ([]byte, error)

// cryptoBatchFunc encrypts or decrypts every item under keyID bound to one
// shared encContext.
type cryptoBatchFunc func(ctx context.Context, keyID string, items [][]byte, encContext []byte) ([][]byte, error)

// processBatchItems runs data[i] through the crypto manager bound to
// contexts[i]. When every context is byte-equal (all empty included) it makes
// one batch call with that context; otherwise it processes each item with its
// own context. Any item failure fails the whole batch with no partial result.
func processBatchItems(ctx context.Context, keyID string, data, contexts [][]byte, batch cryptoBatchFunc, single cryptoItemFunc) ([][]byte, error) {
	if shared, ok := sharedBatchContext(contexts); ok {
		return batch(ctx, keyID, data, shared)
	}
	results := make([][]byte, len(data))
	for i := range data {
		result, err := single(ctx, keyID, data[i], contexts[i])
		if err != nil {
			return nil, err
		}
		results[i] = result
	}
	return results, nil
}

// sharedBatchContext returns the context every item shares, and false when
// the items' contexts differ. A nil and an empty context are equal.
func sharedBatchContext(contexts [][]byte) ([]byte, bool) {
	if len(contexts) == 0 {
		return nil, true
	}
	for _, c := range contexts[1:] {
		if !bytes.Equal(c, contexts[0]) {
			return nil, false
		}
	}
	return contexts[0], true
}

// Decrypt decrypts ciphertext that was encrypted with a named key.
func (t *cryptoService) Decrypt(ctx context.Context, req *DecryptRequest) (*DecryptResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("decrypt").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateDecryptRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.decryptOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "decrypt"); err != nil {
		t.metrics.decryptOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// The backend selects the key version from the ciphertext's metadata, so
	// that is the version the response reports; an explicit version that
	// contradicts it is refused rather than echoed.
	keyVersion := req.KeyVersion
	if version, ok := kms.CiphertextKeyVersion(req.Ciphertext); ok {
		sealed := conv.ClampIntToUint64(version)
		if keyVersion != 0 && keyVersion != sealed {
			t.metrics.decryptOperationsTotal.With(req.KeyID, "invalid").Inc()
			t.metrics.errorsByType.With("validation_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrInvalidInput,
				Op:   "crypto.Decrypt",
				Err:  stderrors.New("key_version " + strconv.FormatUint(keyVersion, 10) + " does not match the ciphertext's key version " + strconv.FormatUint(sealed, 10)),
			}
		}
		keyVersion = sealed
	}
	if keyVersion == 0 {
		keyVersion = 1
	}

	if err := t.refuseDisabledVersions(ctx, "crypto.Decrypt", req.KeyID, scopedKeyID, req.Ciphertext); err != nil {
		return nil, err
	}

	// Track key usage before decryption (if tracker configured), against the
	// version the ciphertext is sealed under: a retained old version keeps
	// its own count after a rotation.
	// Note: For decryption we track the ciphertext size as an approximation
	if t.safetyTracker != nil {
		defer t.safetyTracker.BeginKeyUse(scopedKeyID)()
		chargeVersion := sealedKeyVersion(req.Ciphertext)
		if chargeVersion == 0 {
			chargeVersion = req.KeyVersion
		}
		if err := t.safetyTracker.ValidateKeyVersion(ctx, scopedKeyID, chargeVersion); err != nil {
			t.metrics.decryptOperationsTotal.With(req.KeyID, "invalid").Inc()
			t.metrics.errorsByType.With("validation_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrInvalidInput,
				Op:   "crypto.Decrypt",
				Err:  err,
			}
		}
		if err := t.safetyTracker.RecordKeyVersionUse(ctx, scopedKeyID, chargeVersion, 1, uint64(len(req.Ciphertext))); err != nil {
			t.metrics.decryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrDecryption,
				Op:   "crypto.Decrypt",
				Err:  err,
			}
		}
	}

	// Perform decryption
	plaintext, err := t.cryptoManager.Decrypt(ctx, scopedKeyID, req.Ciphertext, req.Context)
	if err != nil {
		t.metrics.decryptOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("decrypt_error").Inc()
		return nil, keyOperationError(errors.ErrDecryption, "crypto.Decrypt", "decrypt data", err)
	}

	resp := &DecryptResponse{
		KeyID:      req.KeyID,
		KeyVersion: keyVersion,
		Plaintext:  plaintext,
		Timestamp:  time.Now(),
	}

	t.metrics.decryptOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":      req.KeyID,
			"key_version": keyVersion,
			"data_size":   len(plaintext),
		}).Debug("Decrypted data successfully")
	}

	return resp, nil
}

// Rewrap re-encrypts ciphertext with the latest version of the key.
func (t *cryptoService) Rewrap(ctx context.Context, req *RewrapRequest) (*RewrapResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("rewrap").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateRewrapRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.encryptOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2). A rewrap
	// decrypts under the source key version and encrypts under the
	// destination; both are versions of the one key the request names, and a
	// per-key check names a key, not a version, so both checks run on it.
	for _, operation := range []string{"decrypt", "encrypt"} {
		if err := t.checkKeyAuthz(ctx, scopedKeyID, operation); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "authz_denied").Inc()
			t.metrics.errorsByType.With("authz_error").Inc()
			return nil, err
		}
	}

	// A rewrap opens the ciphertext under its source version: a disabled
	// source version is refused here exactly as Decrypt refuses it, so a
	// rewrap cannot carry disabled-version ciphertext onto a live version.
	if err := t.refuseDisabledVersions(ctx, "crypto.Rewrap", req.KeyID, scopedKeyID, req.Ciphertext); err != nil {
		return nil, err
	}

	// Track key usage for rewrap operation (if tracker configured): the
	// decrypt half is charged to the ciphertext's sealed version and the
	// encrypt half to the key's current version.
	var reserved uint64
	if t.safetyTracker != nil {
		defer t.safetyTracker.BeginKeyUse(scopedKeyID)()
		limitErr := func(err error) error {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return &errors.QBError{
				Code: errors.ErrEncryption,
				Op:   "crypto.Rewrap",
				Err:  err,
			}
		}
		source := sealedKeyVersion(req.Ciphertext)
		if err := t.safetyTracker.ValidateKeyVersion(ctx, scopedKeyID, source); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "invalid").Inc()
			t.metrics.errorsByType.With("validation_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrInvalidInput,
				Op:   "crypto.Rewrap",
				Err:  err,
			}
		}
		reserved = t.safetyTracker.currentKeyVersion(ctx, scopedKeyID)
		if source != 0 && source != reserved {
			if err := t.safetyTracker.RecordKeyVersionUse(ctx, scopedKeyID, source, 1, uint64(len(req.Ciphertext))); err != nil {
				return nil, limitErr(err)
			}
		}
		if err := t.safetyTracker.RecordKeyVersionUse(ctx, scopedKeyID, reserved, 1, uint64(len(req.Ciphertext))); err != nil {
			return nil, limitErr(err)
		}
	}

	// Perform rewrap
	newCiphertext, err := t.cryptoManager.Rewrap(ctx, scopedKeyID, req.Ciphertext, req.Context)
	if err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("rewrap_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.Rewrap", "rewrap data", err)
	}
	if t.safetyTracker != nil {
		if err := t.chargeSealedVersions(ctx, scopedKeyID, reserved, newCiphertext); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrEncryption,
				Op:   "crypto.Rewrap",
				Err:  err,
			}
		}
	}
	if err := t.refuseDisabledOutputVersions(ctx, "crypto.Rewrap", req.KeyID, scopedKeyID, newCiphertext); err != nil {
		return nil, err
	}

	resp := &RewrapResponse{
		KeyID:         req.KeyID,
		OldKeyVersion: 1, // Would be extracted from ciphertext metadata
		NewKeyVersion: 2, // Would be current key version
		Ciphertext:    newCiphertext,
		Nonce:         req.Nonce,
		Timestamp:     time.Now(),
	}

	t.metrics.encryptOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":          req.KeyID,
			"old_key_version": resp.OldKeyVersion,
			"new_key_version": resp.NewKeyVersion,
		}).Debug("Rewrapped data successfully")
	}

	return resp, nil
}

// =============================================================================
// Batch Operations
// =============================================================================

// EncryptBatch performs multiple encrypt operations in a single request.
func (t *cryptoService) EncryptBatch(ctx context.Context, req *EncryptBatchRequest) (*EncryptBatchResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("encrypt_batch").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateEncryptBatchRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.encryptOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "encrypt"); err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Track key usage for batch operation (if tracker configured), against
	// the key's current version.
	var reserved uint64
	if t.safetyTracker != nil {
		// Calculate total bytes in the batch
		var totalBytes uint64
		for _, item := range req.Items {
			totalBytes += uint64(len(item.Plaintext))
		}

		// Reserve one operation per item before processing the batch, so a
		// batch cannot exceed the MaxOperations single calls honour.
		defer t.safetyTracker.BeginKeyUse(scopedKeyID)()
		var err error
		if reserved, err = t.reserveKeyVersion(ctx, scopedKeyID, 0, uint64(len(req.Items)), totalBytes); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrEncryption,
				Op:   "crypto.EncryptBatch",
				Err:  err,
			}
		}
	}

	// Extract plaintexts and their per-item contexts (AAD)
	plaintexts := make([][]byte, len(req.Items))
	contexts := make([][]byte, len(req.Items))
	for i, item := range req.Items {
		plaintexts[i] = item.Plaintext
		contexts[i] = item.Context
	}

	// Perform batch encryption, binding each item to its own context
	ciphertexts, err := processBatchItems(ctx, scopedKeyID, plaintexts, contexts, t.cryptoManager.EncryptBatch, t.cryptoManager.Encrypt)
	if err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("encrypt_batch_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.EncryptBatch", "encrypt batch", err)
	}
	if t.safetyTracker != nil {
		if err := t.chargeSealedVersions(ctx, scopedKeyID, reserved, ciphertexts...); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrEncryption,
				Op:   "crypto.EncryptBatch",
				Err:  err,
			}
		}
	}
	if err := t.refuseDisabledOutputVersions(ctx, "crypto.EncryptBatch", req.KeyID, scopedKeyID, ciphertexts...); err != nil {
		return nil, err
	}

	// Build results
	results := make([]BatchEncryptResult, len(req.Items))
	for i, ciphertext := range ciphertexts {
		results[i] = BatchEncryptResult{
			Ciphertext: ciphertext,
		}
	}

	resp := &EncryptBatchResponse{
		KeyID:      req.KeyID,
		KeyVersion: t.sealedResponseVersion(ctx, scopedKeyID, ciphertexts...),
		Results:    results,
		Timestamp:  time.Now(),
	}

	t.metrics.encryptOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":     req.KeyID,
			"batch_size": len(req.Items),
		}).Debug("Encrypted batch successfully")
	}

	return resp, nil
}

// DecryptBatch performs multiple decrypt operations in a single request.
func (t *cryptoService) DecryptBatch(ctx context.Context, req *DecryptBatchRequest) (*DecryptBatchResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("decrypt_batch").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateDecryptBatchRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.decryptOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "decrypt"); err != nil {
		t.metrics.decryptOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Any item sealed under a disabled version refuses the whole batch.
	itemCiphertexts := make([][]byte, len(req.Items))
	for i, item := range req.Items {
		itemCiphertexts[i] = item.Ciphertext
	}
	if err := t.refuseDisabledVersions(ctx, "crypto.DecryptBatch", req.KeyID, scopedKeyID, itemCiphertexts...); err != nil {
		return nil, err
	}

	// Track key usage for batch operation (if tracker configured)
	if t.safetyTracker != nil {
		// Each item is charged to the version its ciphertext is sealed
		// under (0, unknown, charges the latest version tracked).
		type charge struct{ operations, bytes uint64 }
		charges := make(map[uint64]*charge)
		var order []uint64
		for _, item := range req.Items {
			version := sealedKeyVersion(item.Ciphertext)
			c, ok := charges[version]
			if !ok {
				c = &charge{}
				charges[version] = c
				order = append(order, version)
			}
			c.operations++
			c.bytes += uint64(len(item.Ciphertext))
		}

		// A version that does not exist is refused before anything is counted.
		for _, version := range order {
			if err := t.safetyTracker.ValidateKeyVersion(ctx, scopedKeyID, version); err != nil {
				t.metrics.decryptOperationsTotal.With(req.KeyID, "invalid").Inc()
				t.metrics.errorsByType.With("validation_error").Inc()
				return nil, &errors.QBError{
					Code: errors.ErrInvalidInput,
					Op:   "crypto.DecryptBatch",
					Err:  err,
				}
			}
		}

		// Reserve one operation per item before processing the batch, so a
		// batch cannot exceed the MaxOperations single calls honour.
		defer t.safetyTracker.BeginKeyUse(scopedKeyID)()
		var err error
		for _, version := range order {
			c := charges[version]
			if err = t.safetyTracker.RecordKeyVersionUse(ctx, scopedKeyID, version, c.operations, c.bytes); err != nil {
				break
			}
		}
		if err != nil {
			t.metrics.decryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrDecryption,
				Op:   "crypto.DecryptBatch",
				Err:  err,
			}
		}
	}

	// Extract ciphertexts and their per-item contexts (AAD)
	ciphertexts := make([][]byte, len(req.Items))
	contexts := make([][]byte, len(req.Items))
	for i, item := range req.Items {
		ciphertexts[i] = item.Ciphertext
		contexts[i] = item.Context
	}

	// Perform batch decryption, verifying each item against its own context
	plaintexts, err := processBatchItems(ctx, scopedKeyID, ciphertexts, contexts, t.cryptoManager.DecryptBatch, t.cryptoManager.Decrypt)
	if err != nil {
		t.metrics.decryptOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("decrypt_batch_error").Inc()
		return nil, keyOperationError(errors.ErrDecryption, "crypto.DecryptBatch", "decrypt batch", err)
	}

	// Build results
	results := make([]BatchDecryptResult, len(req.Items))
	for i, plaintext := range plaintexts {
		results[i] = BatchDecryptResult{
			Plaintext: plaintext,
		}
	}

	resp := &DecryptBatchResponse{
		KeyID:     req.KeyID,
		Results:   results,
		Timestamp: time.Now(),
	}

	t.metrics.decryptOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":     req.KeyID,
			"batch_size": len(req.Items),
		}).Debug("Decrypted batch successfully")
	}

	return resp, nil
}

// refuseDisabledVersions returns a precondition error when any ciphertext was
// sealed under a key version the KMS service has disabled. The status comes
// from replicated storage, not this node's cache, and a failed lookup refuses
// the decrypt. A ciphertext the backend cannot parse is skipped: the backend
// refuses it anyway.
func (t *cryptoService) refuseDisabledVersions(ctx context.Context, op, keyID, scopedKeyID string, ciphertexts ...[]byte) error {
	return t.refuseVersions(ctx, t.metrics.decryptOperationsTotal, op, keyID, scopedKeyID, ciphertexts...)
}

// refuseDisabledOutputVersions refuses an encrypt, rewrap or data-key result
// sealed under a disabled key version: the backend key stays usable after its
// version is disabled, and its output would be refused on decrypt.
func (t *cryptoService) refuseDisabledOutputVersions(ctx context.Context, op, keyID, scopedKeyID string, outputs ...[]byte) error {
	return t.refuseVersions(ctx, t.metrics.encryptOperationsTotal, op, keyID, scopedKeyID, outputs...)
}

// refuseVersions returns a precondition error when any ciphertext or wrapped
// key was sealed under a key version the KMS service has disabled, counting
// the refusal on counter. The status comes from replicated storage, not this
// node's cache, and a failed lookup refuses the operation. A ciphertext the
// backend cannot parse is skipped: the backend refuses it anyway.
func (t *cryptoService) refuseVersions(ctx context.Context, counter *metrics.CounterVec, op, keyID, scopedKeyID string, ciphertexts ...[]byte) error {
	if t.kmsSvc == nil {
		return nil
	}
	seen := make(map[uint64]struct{})
	for _, ciphertext := range ciphertexts {
		version, ok := kms.CiphertextKeyVersion(ciphertext)
		if !ok {
			continue
		}
		v := conv.ClampIntToUint64(version)
		if _, done := seen[v]; done {
			continue
		}
		seen[v] = struct{}{}
		status, err := t.kmsSvc.authoritativeVersionStatus(ctx, scopedKeyID, v)
		if err != nil {
			// Fail closed: a version whose status cannot be read is refused.
			counter.With(keyID, "version_status_error").Inc()
			t.metrics.errorsByType.With("version_status_error").Inc()
			return &errors.QBError{
				Code: errors.ErrStorage,
				Op:   op,
				Err:  err,
			}
		}
		if status == KeyStatusDisabled {
			counter.With(keyID, "version_disabled").Inc()
			t.metrics.errorsByType.With("version_disabled_error").Inc()
			return &errors.QBError{
				Code: errors.ErrPreconditionFailed,
				Op:   op,
				Err:  &KeyVersionDisabledError{KeyID: keyID, Version: v},
			}
		}
	}
	return nil
}

// sealedKeyVersion reports the key version a ciphertext is sealed under, 0
// when its metadata does not say.
func sealedKeyVersion(ciphertext []byte) uint64 {
	if version, ok := kms.CiphertextKeyVersion(ciphertext); ok {
		return conv.ClampIntToUint64(version)
	}
	return 0
}

// reserveKeyVersion charges operations to one version of a key's AEAD
// allowance before the backend uses it: version is the sealed version of
// the ciphertexts a decrypt opens, or 0 for an encrypt, which is charged to
// the key's current version. It returns the version charged (0 when no
// version is known).
func (t *cryptoService) reserveKeyVersion(ctx context.Context, scopedKeyID string, version, operations, bytesProcessed uint64) (uint64, error) {
	if version == 0 {
		version = t.safetyTracker.currentKeyVersion(ctx, scopedKeyID)
	}
	return version, t.safetyTracker.RecordKeyVersionUse(ctx, scopedKeyID, version, operations, bytesProcessed)
}

// chargeSealedVersions charges each ciphertext the backend produced to the
// version it is sealed under when that is not the version reserved before
// the call (a backend whose key state differs from the replicated record).
// A version over its limit refuses the call: its ciphertexts are discarded.
func (t *cryptoService) chargeSealedVersions(ctx context.Context, scopedKeyID string, reserved uint64, ciphertexts ...[]byte) error {
	if reserved == 0 {
		return nil
	}
	type charge struct{ operations, bytes uint64 }
	charges := make(map[uint64]*charge)
	var order []uint64
	for _, ciphertext := range ciphertexts {
		sealed := sealedKeyVersion(ciphertext)
		if sealed == 0 || sealed == reserved {
			continue
		}
		c, ok := charges[sealed]
		if !ok {
			c = &charge{}
			charges[sealed] = c
			order = append(order, sealed)
		}
		c.operations++
		c.bytes += uint64(len(ciphertext))
	}
	for _, version := range order {
		c := charges[version]
		if err := t.safetyTracker.RecordKeyVersionUse(ctx, scopedKeyID, version, c.operations, c.bytes); err != nil {
			return err
		}
	}
	return nil
}

// =============================================================================
// Data Key Generation (Envelope Encryption)
// =============================================================================

// GenerateDataKey generates a new data encryption key (DEK) for envelope encryption.
func (t *cryptoService) GenerateDataKey(ctx context.Context, req *GenerateDataKeyRequest) (*GenerateDataKeyResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("generate_data_key").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateGenerateDataKeyRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.encryptOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "generate_data_key"); err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Determine key size from KeyAttributes (default to 32 bytes for AES-256)
	keyBytes := keySizeFromAttributes(req.KeyAttributes)

	// Track key usage for DEK generation (if tracker configured)
	// The wrapped DEK is what gets encrypted with the KEK
	var reserved uint64
	if t.safetyTracker != nil {
		defer t.safetyTracker.BeginKeyUse(scopedKeyID)()
		if reserved, err = t.reserveKeyVersion(ctx, scopedKeyID, 0, 1, conv.ClampIntToUint64(keyBytes)); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrEncryption,
				Op:   "crypto.GenerateDataKey",
				Err:  err,
			}
		}
	}

	// Generate data key using KMS
	// KeyAttributes.CN specifies the KEK to use for wrapping
	kekAttrs := &types.KeyAttributes{CN: scopedKeyID}
	plaintext, wrapped, err := t.kmsManager.GenerateDataKey(ctx, kekAttrs, keyBytes)
	if err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("generate_data_key_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.GenerateDataKey", "generate data key", err)
	}

	// Charge the version that actually wrapped the key when the backend's
	// key state differs from the replicated record (a rotation on another
	// node not yet seen here); a version over its limit refuses the call.
	if t.safetyTracker != nil {
		if err := t.chargeSealedVersions(ctx, scopedKeyID, reserved, wrapped); err != nil {
			clear(plaintext)
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{Code: errors.ErrEncryption, Op: "crypto.GenerateDataKey", Err: err}
		}
	}
	if err := t.refuseDisabledOutputVersions(ctx, "crypto.GenerateDataKey", req.KeyID, scopedKeyID, wrapped); err != nil {
		clear(plaintext)
		return nil, err
	}

	resp := &GenerateDataKeyResponse{
		KeyID:          req.KeyID,
		Plaintext:      plaintext,
		CiphertextBlob: wrapped,
		Timestamp:      time.Now(),
	}

	t.metrics.encryptOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":   req.KeyID,
			"key_size": keyBytes,
		}).Debug("Generated data key successfully")
	}

	return resp, nil
}

// GenerateWrappedDataKey generates a new encrypted data encryption key without returning plaintext.
func (t *cryptoService) GenerateWrappedDataKey(ctx context.Context, req *GenerateWrappedDataKeyRequest) (*GenerateWrappedDataKeyResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("generate_wrapped_data_key").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateGenerateWrappedDataKeyRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.encryptOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "generate_data_key"); err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Determine key size from KeyAttributes (default to 32 bytes for AES-256)
	keyBytes := keySizeFromAttributes(req.KeyAttributes)

	// Track key usage for wrapped DEK generation (if tracker configured)
	var reserved uint64
	if t.safetyTracker != nil {
		defer t.safetyTracker.BeginKeyUse(scopedKeyID)()
		if reserved, err = t.reserveKeyVersion(ctx, scopedKeyID, 0, 1, conv.ClampIntToUint64(keyBytes)); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{
				Code: errors.ErrEncryption,
				Op:   "crypto.GenerateWrappedDataKey",
				Err:  err,
			}
		}
	}

	// Generate data key and discard plaintext
	// KeyAttributes.CN specifies the KEK to use for wrapping
	kekAttrs := &types.KeyAttributes{CN: scopedKeyID}
	_, wrapped, err := t.kmsManager.GenerateDataKey(ctx, kekAttrs, keyBytes)
	if err != nil {
		t.metrics.encryptOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("generate_wrapped_data_key_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.GenerateWrappedDataKey", "generate wrapped data key", err)
	}

	// Charge the version that actually wrapped the key when the backend's
	// key state differs from the replicated record (a rotation on another
	// node not yet seen here); a version over its limit refuses the call.
	if t.safetyTracker != nil {
		if err := t.chargeSealedVersions(ctx, scopedKeyID, reserved, wrapped); err != nil {
			t.metrics.encryptOperationsTotal.With(req.KeyID, "safety_limit_exceeded").Inc()
			t.metrics.errorsByType.With("safety_limit_error").Inc()
			return nil, &errors.QBError{Code: errors.ErrEncryption, Op: "crypto.GenerateWrappedDataKey", Err: err}
		}
	}
	if err := t.refuseDisabledOutputVersions(ctx, "crypto.GenerateWrappedDataKey", req.KeyID, scopedKeyID, wrapped); err != nil {
		return nil, err
	}

	resp := &GenerateWrappedDataKeyResponse{
		KeyID:          req.KeyID,
		CiphertextBlob: wrapped,
		Timestamp:      time.Now(),
	}

	t.metrics.encryptOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":   req.KeyID,
			"key_size": keyBytes,
		}).Debug("Generated wrapped data key successfully")
	}

	return resp, nil
}

// =============================================================================
// Signing and Verification Operations
// =============================================================================

// Sign creates a digital signature of data using a named signing key.
func (t *cryptoService) Sign(ctx context.Context, req *SignRequest) (*SignResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("sign").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateSignRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.signOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "sign"); err != nil {
		t.metrics.signOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Default to SHA-256 if not specified
	hashAlg := string(req.HashAlgorithm)
	if hashAlg == "" {
		hashAlg = "SHA256"
	}

	// Perform signing (message is not pre-hashed)
	signature, err := t.cryptoManager.Sign(ctx, scopedKeyID, req.Message, hashAlg, req.PreHashed)
	if err != nil {
		t.metrics.signOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("sign_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.Sign", "sign data", err)
	}

	resp := &SignResponse{
		KeyID:         req.KeyID,
		KeyVersion:    1,
		Signature:     signature,
		HashAlgorithm: req.HashAlgorithm,
		Timestamp:     time.Now(),
	}

	t.metrics.signOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":         req.KeyID,
			"hash_algorithm": hashAlg,
			"message_size":   len(req.Message),
		}).Debug("Signed data successfully")
	}

	return resp, nil
}

// Verify verifies a digital signature against data using a named key.
func (t *cryptoService) Verify(ctx context.Context, req *VerifyRequest) (*VerifyResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("verify").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateVerifyRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.verifyOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "verify"); err != nil {
		t.metrics.verifyOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Default to SHA-256 if not specified
	hashAlg := string(req.HashAlgorithm)
	if hashAlg == "" {
		hashAlg = "SHA256"
	}

	// Perform verification
	valid, err := t.cryptoManager.Verify(ctx, scopedKeyID, req.Message, req.Signature, hashAlg)
	if err != nil {
		t.metrics.verifyOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("verify_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.Verify", "verify signature", err)
	}

	resp := &VerifyResponse{
		KeyID:      req.KeyID,
		KeyVersion: req.KeyVersion,
		Valid:      valid,
		Timestamp:  time.Now(),
	}

	status := "success"
	if !valid {
		status = "invalid_signature"
	}
	t.metrics.verifyOperationsTotal.With(req.KeyID, status).Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":         req.KeyID,
			"hash_algorithm": hashAlg,
			"valid":          valid,
		}).Debug("Verified signature")
	}

	return resp, nil
}

// =============================================================================
// HMAC Operations
// =============================================================================

// GenerateHMAC generates an HMAC (Hash-based Message Authentication Code) of data.
func (t *cryptoService) GenerateHMAC(ctx context.Context, req *HMACRequest) (*HMACResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("generate_hmac").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateHMACRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.hmacOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "generate_mac"); err != nil {
		t.metrics.hmacOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Default to SHA-256 if not specified
	hashAlg := string(req.HashAlgorithm)
	if hashAlg == "" {
		hashAlg = "SHA256"
	}

	// Generate HMAC
	hmac, err := t.cryptoManager.GenerateHMAC(ctx, scopedKeyID, req.Message, hashAlg)
	if err != nil {
		t.metrics.hmacOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("generate_hmac_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.GenerateHMAC", "generate HMAC", err)
	}

	resp := &HMACResponse{
		KeyID:         req.KeyID,
		KeyVersion:    1,
		HMAC:          hmac,
		HashAlgorithm: req.HashAlgorithm,
		Timestamp:     time.Now(),
	}

	t.metrics.hmacOperationsTotal.With(req.KeyID, "success").Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":         req.KeyID,
			"hash_algorithm": hashAlg,
			"message_size":   len(req.Message),
		}).Debug("Generated HMAC successfully")
	}

	return resp, nil
}

// VerifyHMAC verifies an HMAC against data using a named key.
func (t *cryptoService) VerifyHMAC(ctx context.Context, req *VerifyHMACRequest) (*VerifyHMACResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("verify_hmac").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateVerifyHMACRequest(req); err != nil {
		keyID := "unknown"
		if req != nil {
			keyID = req.KeyID
		}
		t.metrics.hmacOperationsTotal.With(keyID, "invalid").Inc()
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	scopedKeyID, err := scopeKeyID(ctx, req.KeyID)
	if err != nil {
		return nil, err
	}

	// Per-key authorization check (NIST 800-53 AC-3/AC-6, AU-2).
	if err := t.checkKeyAuthz(ctx, scopedKeyID, "verify_mac"); err != nil {
		t.metrics.hmacOperationsTotal.With(req.KeyID, "authz_denied").Inc()
		t.metrics.errorsByType.With("authz_error").Inc()
		return nil, err
	}

	// Default to SHA-256 if not specified
	hashAlg := string(req.HashAlgorithm)
	if hashAlg == "" {
		hashAlg = "SHA256"
	}

	// Verify HMAC
	valid, err := t.cryptoManager.VerifyHMAC(ctx, scopedKeyID, req.Message, req.HMAC, hashAlg)
	if err != nil {
		t.metrics.hmacOperationsTotal.With(req.KeyID, "error").Inc()
		t.metrics.errorsByType.With("verify_hmac_error").Inc()
		return nil, keyOperationError(errors.ErrEncryption, "crypto.VerifyHMAC", "verify HMAC", err)
	}

	resp := &VerifyHMACResponse{
		KeyID:      req.KeyID,
		KeyVersion: req.KeyVersion,
		Valid:      valid,
		Timestamp:  time.Now(),
	}

	status := "success"
	if !valid {
		status = "invalid_hmac"
	}
	t.metrics.hmacOperationsTotal.With(req.KeyID, status).Inc()

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"key_id":         req.KeyID,
			"hash_algorithm": hashAlg,
			"valid":          valid,
		}).Debug("Verified HMAC")
	}

	return resp, nil
}

// =============================================================================
// Utility Operations
// =============================================================================

// GenerateRandom generates high-quality random bytes.
func (t *cryptoService) GenerateRandom(ctx context.Context, req *GenerateRandomRequest) (*GenerateRandomResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("generate_random").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateGenerateRandomRequest(req); err != nil {
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	// Generate random bytes
	randomBytes, err := t.cryptoManager.GenerateRandom(ctx, req.NumBytes)
	if err != nil {
		t.metrics.errorsByType.With("generate_random_error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrEncryption,
			Op:   "crypto.GenerateRandom",
			Err:  &api.OperationFailedError{Operation: "generate random bytes", Cause: err},
		}
	}

	resp := &GenerateRandomResponse{
		RandomBytes: randomBytes,
		Timestamp:   time.Now(),
	}

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"num_bytes": req.NumBytes,
		}).Debug("Generated random bytes successfully")
	}

	return resp, nil
}

// Hash computes a cryptographic hash of data.
func (t *cryptoService) Hash(ctx context.Context, req *HashRequest) (*HashResponse, error) {
	start := time.Now()
	defer func() {
		t.metrics.operationDuration.With("hash").Observe(time.Since(start).Seconds())
	}()

	// Validate request
	if err := t.validateHashRequest(req); err != nil {
		t.metrics.errorsByType.With("validation_error").Inc()
		return nil, err
	}

	// Compute hash
	hashValue, err := t.cryptoManager.Hash(ctx, req.Data, string(req.Algorithm))
	if err != nil {
		t.metrics.errorsByType.With("hash_error").Inc()
		return nil, &errors.QBError{
			Code: errors.ErrEncryption,
			Op:   "crypto.Hash",
			Err:  &api.OperationFailedError{Operation: "compute hash", Cause: err},
		}
	}

	resp := &HashResponse{
		Algorithm: req.Algorithm,
		Hash:      hashValue,
		Timestamp: time.Now(),
	}

	if t.logger != nil {
		t.logger.WithFields(map[string]interface{}{
			"algorithm": req.Algorithm,
			"data_size": len(req.Data),
		}).Debug("Computed hash successfully")
	}

	return resp, nil
}

// =============================================================================
// Validation Helpers
// =============================================================================

func (t *cryptoService) validateEncryptRequest(req *EncryptRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateEncryptRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateEncryptRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Plaintext) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateEncryptRequest",
			Err:  &api.EmptyCollectionError{Field: "plaintext"},
		}
	}
	return nil
}

func (t *cryptoService) validateDecryptRequest(req *DecryptRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateDecryptRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateDecryptRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Ciphertext) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateDecryptRequest",
			Err:  &api.EmptyCollectionError{Field: "ciphertext"},
		}
	}
	return nil
}

func (t *cryptoService) validateRewrapRequest(req *RewrapRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateRewrapRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateRewrapRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Ciphertext) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateRewrapRequest",
			Err:  &api.EmptyCollectionError{Field: "ciphertext"},
		}
	}
	return nil
}

func (t *cryptoService) validateEncryptBatchRequest(req *EncryptBatchRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateEncryptBatchRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateEncryptBatchRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Items) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateEncryptBatchRequest",
			Err:  &api.EmptyCollectionError{Field: "items"},
		}
	}
	return nil
}

func (t *cryptoService) validateDecryptBatchRequest(req *DecryptBatchRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateDecryptBatchRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateDecryptBatchRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Items) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateDecryptBatchRequest",
			Err:  &api.EmptyCollectionError{Field: "items"},
		}
	}
	return nil
}

func (t *cryptoService) validateGenerateDataKeyRequest(req *GenerateDataKeyRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateGenerateDataKeyRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateGenerateDataKeyRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	return nil
}

func (t *cryptoService) validateGenerateWrappedDataKeyRequest(req *GenerateWrappedDataKeyRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateGenerateWrappedDataKeyRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateGenerateWrappedDataKeyRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	return nil
}

func (t *cryptoService) validateSignRequest(req *SignRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateSignRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateSignRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Message) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateSignRequest",
			Err:  &api.EmptyCollectionError{Field: "message"},
		}
	}
	return nil
}

func (t *cryptoService) validateVerifyRequest(req *VerifyRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateVerifyRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateVerifyRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Message) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateVerifyRequest",
			Err:  &api.EmptyCollectionError{Field: "message"},
		}
	}
	if len(req.Signature) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateVerifyRequest",
			Err:  &api.EmptyCollectionError{Field: "signature"},
		}
	}
	return nil
}

func (t *cryptoService) validateHMACRequest(req *HMACRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateHMACRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateHMACRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Message) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateHMACRequest",
			Err:  &api.EmptyCollectionError{Field: "message"},
		}
	}
	return nil
}

func (t *cryptoService) validateVerifyHMACRequest(req *VerifyHMACRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateVerifyHMACRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.KeyID == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateVerifyHMACRequest",
			Err:  &api.RequiredFieldError{Field: "key_id"},
		}
	}
	if len(req.Message) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateVerifyHMACRequest",
			Err:  &api.EmptyCollectionError{Field: "message"},
		}
	}
	if len(req.HMAC) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateVerifyHMACRequest",
			Err:  &api.EmptyCollectionError{Field: "hmac"},
		}
	}
	return nil
}

func (t *cryptoService) validateGenerateRandomRequest(req *GenerateRandomRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateGenerateRandomRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if req.NumBytes <= 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateGenerateRandomRequest",
			Err:  &api.InvalidInputError{Message: "num_bytes must be positive"},
		}
	}
	if req.NumBytes > 1024*1024 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateGenerateRandomRequest",
			Err:  &api.InvalidInputError{Message: "num_bytes cannot exceed 1MB"},
		}
	}
	return nil
}

func (t *cryptoService) validateHashRequest(req *HashRequest) error {
	if req == nil {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateHashRequest",
			Err:  &api.NilInputError{Name: "request"},
		}
	}
	if len(req.Data) == 0 {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateHashRequest",
			Err:  &api.EmptyCollectionError{Field: "data"},
		}
	}
	if req.Algorithm == "" {
		return &errors.QBError{
			Code: errors.ErrInvalidInput,
			Op:   "crypto.validateHashRequest",
			Err:  &api.RequiredFieldError{Field: "algorithm"},
		}
	}
	return nil
}

// keySizeFromAttributes extracts the key size in bytes from KeyAttributes.
// Returns default size based on the symmetric algorithm specified.
func keySizeFromAttributes(attrs *types.KeyAttributes) int {
	if attrs == nil {
		return 32 // Default to AES-256 (32 bytes)
	}

	switch attrs.SymmetricAlgorithm {
	case types.SymmetricAES128GCM:
		return 16
	case types.SymmetricAES192GCM:
		return 24
	case types.SymmetricAES256GCM:
		return 32
	case types.SymmetricChaCha20Poly1305, types.SymmetricXChaCha20Poly1305:
		return 32
	default:
		return 32 // Default to 32 bytes (256 bits)
	}
}
