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

package catalog

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"

	"github.com/vmihailenco/msgpack/v5"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/objectstore"
)

var (
	// ErrObjectNotEncrypted is returned when a store that encrypts reads data
	// that does not carry its frame.
	ErrObjectNotEncrypted = errors.New("stored object is not encrypted")

	// ErrObjectFrameInvalid is returned when an encrypted object's frame
	// cannot be read or names another encryption key than the store's.
	ErrObjectFrameInvalid = errors.New("encrypted object frame is invalid")

	// ErrObjectKeyMismatch is returned when an encrypted object was sealed
	// under another object key than the one it is read by.
	ErrObjectKeyMismatch = errors.New("encrypted object belongs to another key")
)

// encryptedObjectMagic opens every encrypted object. Its last byte is the
// version of the frame.
var encryptedObjectMagic = []byte("QBENCOB\x01")

// lengthPrefixSize is the size of a big-endian uint32 length prefix.
const lengthPrefixSize = 4

// encryptingStore encrypts every object before it reaches the backend's own
// store and decrypts it on the way back.
//
// A stored object is
//
//	magic || len(header) || header || ciphertext
//
// where header is the LocationEncryption that decrypts the ciphertext. The
// sealed plaintext is len(key) || key || data, so data copied from one object
// key to another is refused on read.
type encryptingStore struct {
	inner   objectstore.Store
	manager EncryptionManager
	keyID   string
}

var _ objectstore.Store = (*encryptingStore)(nil)

// PutWithContext encrypts data and stores it. Nothing reaches the backend
// before all of data has been read and encrypted.
func (s *encryptingStore) PutWithContext(ctx context.Context, key string, data io.Reader) error {
	if uint64(len(key)) > math.MaxUint32 {
		return NewEncryptionError("object key too long", ErrObjectFrameInvalid)
	}
	var plain bytes.Buffer
	writeLengthPrefixed(&plain, []byte(key))
	if data != nil {
		if _, err := io.Copy(&plain, data); err != nil {
			return NewEncryptionError("read object", err)
		}
	}

	res, err := s.manager.Encrypt(ctx, plain.Bytes(), &config.ObjectStoreEncryption{
		Enabled:    true,
		Enforce:    true,
		DefaultKey: s.keyID,
		Algorithm:  config.DefaultEncryptionAlgo,
	})
	if err != nil {
		return err
	}
	// A result that could not be read back must not be written.
	if res == nil || !s.usable(res.Encryption) {
		return NewEncryptionError("incomplete result", ErrObjectFrameInvalid)
	}
	header, err := msgpack.Marshal(res.Encryption)
	if err != nil {
		return NewEncryptionError("encode header", err)
	}

	var framed bytes.Buffer
	framed.Write(encryptedObjectMagic)
	writeLengthPrefixed(&framed, header)
	framed.Write(res.Ciphertext)
	return s.inner.PutWithContext(ctx, key, &framed)
}

// GetWithContext reads an object and returns its decrypted data. All of the
// object is authenticated before any of it is returned.
func (s *encryptingStore) GetWithContext(ctx context.Context, key string) (_ io.ReadCloser, err error) {
	stored, err := s.inner.GetWithContext(ctx, key)
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(stored)
	if err = errors.Join(err, stored.Close()); err != nil {
		return nil, NewDecryptionError("read object", err)
	}

	framed, ok := bytes.CutPrefix(raw, encryptedObjectMagic)
	if !ok {
		return nil, NewDecryptionError("read frame", ErrObjectNotEncrypted)
	}
	header, ciphertext, ok := cutLengthPrefixed(framed)
	if !ok {
		return nil, NewDecryptionError("read frame", ErrObjectFrameInvalid)
	}
	// A nil header would make Decrypt return the bytes as they are.
	var enc *LocationEncryption
	if err := msgpack.Unmarshal(header, &enc); err != nil {
		return nil, NewDecryptionError("decode header", errors.Join(ErrObjectFrameInvalid, err))
	}
	if !s.usable(enc) {
		return nil, NewDecryptionError("read header", ErrObjectFrameInvalid)
	}

	plain, err := s.manager.Decrypt(ctx, ciphertext, enc)
	if err != nil {
		return nil, err
	}
	sealedKey, data, ok := cutLengthPrefixed(plain)
	if !ok {
		return nil, NewDecryptionError("read sealed key", ErrObjectFrameInvalid)
	}
	if string(sealedKey) != key {
		return nil, NewDecryptionError("check sealed key", ErrObjectKeyMismatch)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// DeleteWithContext deletes an object.
func (s *encryptingStore) DeleteWithContext(ctx context.Context, key string) error {
	return s.inner.DeleteWithContext(ctx, key)
}

// ListWithContext lists the object keys under prefix. Keys are not encrypted.
func (s *encryptingStore) ListWithContext(ctx context.Context, prefix string) ([]string, error) {
	return s.inner.ListWithContext(ctx, prefix)
}

// Close closes the backend's own store, when it can be closed.
func (s *encryptingStore) Close() error {
	if closer, ok := s.inner.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}

// usable reports whether enc can decrypt an object of this store: it names the
// store's key and carries the wrapped data key. Without a wrapped key the KMS
// would be asked for a new data key instead of the object's own.
func (s *encryptingStore) usable(enc *LocationEncryption) bool {
	return enc != nil && enc.KeyID == s.keyID && len(enc.WrappedKey) > 0 && len(enc.Nonce) > 0
}

// writeLengthPrefixed writes len(b) and b.
func writeLengthPrefixed(w *bytes.Buffer, b []byte) {
	w.Write(binary.BigEndian.AppendUint32(nil, uint32(len(b))))
	w.Write(b)
}

// cutLengthPrefixed splits b into the bytes its length prefix covers and the
// rest. It reports false when b is shorter than it says.
func cutLengthPrefixed(b []byte) (head, rest []byte, ok bool) {
	if len(b) < lengthPrefixSize {
		return nil, nil, false
	}
	size := uint64(binary.BigEndian.Uint32(b))
	b = b[lengthPrefixSize:]
	if size > uint64(len(b)) {
		return nil, nil, false
	}
	return b[:size], b[size:], true
}
