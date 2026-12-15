package kms

import (
	"context"
	"encoding/json"
	"errors"

	kctypes "github.com/jeremyhahn/go-xkms/sdk/go"
)

// xkmsKeyExportableRecordPrefix prefixes the record of whether a key this
// backend wrote may be exported. It sits in the same store as the ownership
// records and, like them, outside go-xkms's "keys/" prefix.
//
// The backend keeps this record itself because go-xkms cannot answer the
// question for the keys this backend writes. go-xkms stores Exportable in a
// metadata record beside a symmetric key, but only its "secret" key type lists
// that record back: this backend stores symmetric keys under the "encryption"
// key type, which go-xkms lists as a PKCS#8 key without the flag, and no
// go-xkms call reads the metadata record by key ID. go-xkms's ExportKey takes
// Exportable from the caller's attributes, so the caller has to know it.
const xkmsKeyExportableRecordPrefix = "quicbaas.xkms-key-exportable.v1/"

// xkmsKeyExportable is the content of an exportability record.
type xkmsKeyExportable struct {
	Exportable bool `json:"exportable"`
}

// xkmsKeyExportableRecord returns the exportability record key of a go-xkms
// key identity (see xkmsKeyIdentity).
func xkmsKeyExportableRecord(identity string) string {
	return xkmsKeyExportableRecordPrefix + identity
}

// recordXKMSKeyExportable writes whether the key attrs describe may be
// exported. Every key this backend creates or imports writes it before the
// key is claimed, so a record left by a deleted key under the same identity
// is overwritten before the new key resolves.
func (kb *XKMSBackend) recordXKMSKeyExportable(ctx context.Context, attrs *kctypes.KeyAttributes) error {
	identity := kb.xkmsKeyIdentity(attrs)
	value, err := json.Marshal(xkmsKeyExportable{Exportable: attrs.Exportable})
	if err != nil {
		return &XKMSKeyOwnershipError{Op: "write exportable", Name: identity, Err: err}
	}
	if err := kb.storeWrite(func() error {
		return kb.keyNames.Put(ctx, xkmsKeyExportableRecord(identity), value)
	}); err != nil {
		return &XKMSKeyOwnershipError{Op: "write exportable", Name: identity, Err: err}
	}
	return nil
}

// readXKMSKeyExportable reads the exportability record of identity. found is
// false when there is none; a record that does not decode is an error, so a
// damaged record never reads as exportable or as absent.
func (kb *XKMSBackend) readXKMSKeyExportable(ctx context.Context, identity string) (exportable, found bool, err error) {
	record := xkmsKeyExportableRecord(identity)
	ok, err := kb.keyNames.Exists(ctx, record)
	if err != nil {
		return false, false, &XKMSKeyOwnershipError{Op: "read exportable", Name: identity, Err: err}
	}
	if !ok {
		return false, false, nil
	}
	raw, err := kb.keyNames.Get(ctx, record)
	if err != nil {
		if errors.Is(err, kctypes.ErrStorageNotFound) {
			return false, false, nil
		}
		return false, false, &XKMSKeyOwnershipError{Op: "read exportable", Name: identity, Err: err}
	}
	var rec xkmsKeyExportable
	if err := json.Unmarshal(raw, &rec); err != nil {
		return false, false, &XKMSKeyOwnershipError{Op: "read exportable", Name: identity, Err: err}
	}
	return rec.Exportable, true, nil
}

// forgetXKMSKeyExportable drops the exportability record of identity. A
// missing record is not an error.
func (kb *XKMSBackend) forgetXKMSKeyExportable(ctx context.Context, identity string) error {
	if err := kb.storeWrite(func() error {
		return kb.keyNames.Delete(ctx, xkmsKeyExportableRecord(identity))
	}); err != nil && !errors.Is(err, kctypes.ErrStorageNotFound) {
		return &XKMSKeyOwnershipError{Op: "delete exportable", Name: identity, Err: err}
	}
	return nil
}
