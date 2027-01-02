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

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// First boot binds the admin certificate and enrolls its login factor before
// it writes the bundle the operator collects, so a boot that stops in between
// leaves a bound, active credential nobody received. The delivery record says
// which certificate reached the operator. It is written under the first-boot
// claim once the bundle is on disk, and a re-entry that cannot issue a
// certificate reads it before it grants the administrator.

// firstBootDeliveryKey lives outside the iam/ prefix, like firstBootClaimKey,
// so no IAM prefix scan ever reads it.
const firstBootDeliveryKey = "quicbaas/first-boot/admin-credential-delivered"

// firstBootDeliveryRecord is the stored value: whose certificate was
// delivered, and its canonical SPKI thumbprint. It holds no key material.
type firstBootDeliveryRecord struct {
	UserID         uint64 `json:"user_id"`
	SPKIThumbprint string `json:"spki_thumbprint"`
}

// errFirstBootDeliveryNoThumbprint refuses a record that names no certificate.
var errFirstBootDeliveryNoThumbprint = errors.New("the delivered certificate has no thumbprint")

// errFirstBootDeliveryWriteLost reports a guarded write another writer won.
var errFirstBootDeliveryWriteLost = errors.New("the record changed while it was written")

// FirstBootDeliveryRecordError reports a failure to read or write the record
// of the delivered first-boot admin credential.
type FirstBootDeliveryRecordError struct {
	Op    string
	Cause error
}

// Error implements error.
func (e *FirstBootDeliveryRecordError) Error() string {
	msg := "server: first-boot delivery record: " + e.Op
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the cause.
func (e *FirstBootDeliveryRecordError) Unwrap() error { return e.Cause }

// recordFirstBootDelivery records that the certificate with thumbprint was
// delivered to the operator of userID, replacing the record of an earlier
// certificate. The caller holds the first-boot claim, so a guarded write that
// another writer won is an error, never a retry.
func recordFirstBootDelivery(ctx context.Context, store firstBootClaimStore, userID uint64, thumbprint string) error {
	if store == nil {
		return &FirstBootDeliveryRecordError{Op: "write record", Cause: ErrTenantStoreNotAtomic}
	}
	if thumbprint == "" {
		return &FirstBootDeliveryRecordError{Op: "write record", Cause: errFirstBootDeliveryNoThumbprint}
	}
	next, err := json.Marshal(firstBootDeliveryRecord{UserID: userID, SPKIThumbprint: thumbprint})
	if err != nil {
		return &FirstBootDeliveryRecordError{Op: "encode record", Cause: err}
	}
	current, err := readFirstBootDelivery(ctx, store)
	if err != nil {
		return err
	}
	if bytes.Equal(current, next) {
		return nil
	}
	var written bool
	if current == nil {
		written, err = store.PutIfAbsent(ctx, firstBootDeliveryKey, next)
	} else {
		written, err = store.CompareAndSwap(ctx, firstBootDeliveryKey, current, next)
	}
	if err != nil {
		return &FirstBootDeliveryRecordError{Op: "write record", Cause: err}
	}
	if !written {
		return &FirstBootDeliveryRecordError{Op: "write record", Cause: errFirstBootDeliveryWriteLost}
	}
	return nil
}

// firstBootCredentialDelivered reports whether the certificate with thumbprint
// is recorded as delivered to the operator of userID. No record, or one of
// another user or certificate, is false; a record that cannot be read or
// decoded is an error.
func firstBootCredentialDelivered(ctx context.Context, store firstBootClaimStore, userID uint64, thumbprint string) (bool, error) {
	if store == nil {
		return false, &FirstBootDeliveryRecordError{Op: "read record", Cause: ErrTenantStoreNotAtomic}
	}
	current, err := readFirstBootDelivery(ctx, store)
	if err != nil {
		return false, err
	}
	if current == nil {
		return false, nil
	}
	var record firstBootDeliveryRecord
	if err := json.Unmarshal(current, &record); err != nil {
		return false, &FirstBootDeliveryRecordError{Op: "decode record", Cause: err}
	}
	return thumbprint != "" && record.UserID == userID && record.SPKIThumbprint == thumbprint, nil
}

// readFirstBootDelivery returns the stored bytes, nil when there is no record.
func readFirstBootDelivery(ctx context.Context, store firstBootClaimStore) ([]byte, error) {
	value, err := store.Get(ctx, firstBootDeliveryKey)
	if dberrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, &FirstBootDeliveryRecordError{Op: "read record", Cause: err}
	}
	return value, nil
}
