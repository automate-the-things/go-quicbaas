package kmsdelete

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	stderrors "errors"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// recordPrefix is the KVStore namespace of the deletion-protection records.
// The KMS metadata store is per process, so the record keeps a key's
// protection across a restart and on every node.
const recordPrefix = "kms:delprotect:"

// RecordKey returns the KVStore key of a key's deletion-protection record.
func RecordKey(keyID string) string {
	return recordPrefix + keyID
}

// record says whether one key has deletion protection. ID is random, so the
// records of two keys that had the same name one after the other differ.
// Creating marks a record whose key was not reported as created yet: it does
// not answer for a key.
type record struct {
	ID        string `json:"id"`
	Protected *bool  `json:"protected"`
	Creating  bool   `json:"creating,omitempty"`
}

func (r record) encode() ([]byte, error) {
	return json.Marshal(r)
}

// decodeRecord reads a stored record. One that does not say what a record says
// is an error: a guess could destroy a protected key.
func decodeRecord(data []byte) (record, error) {
	var r record
	if err := json.Unmarshal(data, &r); err != nil {
		return record{}, errors.Wrap(err, errors.ErrStorage, recordOp)
	}
	if r.ID == "" || r.Protected == nil {
		return record{}, errors.New(errors.ErrStorage, recordOp, "the deletion protection record is incomplete")
	}
	return r, nil
}

const recordOp = "kms.deletionProtection"

// The compare calls a KVStore may have. The server's replicated store has all
// three.
type (
	creator interface {
		PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	}
	swapper interface {
		CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
	}
	deleter interface {
		CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
	}
)

// Records reads and writes the deletion-protection records.
//
// With a KVStore the records are stored there. Without one (embedded use) they
// are kept in Memory, so they last as long as the process: until then a
// protected key is refused, and after it the state of every key made before is
// not known, so an ordinary delete is refused and force deletes the key.
//
// On a KVStore without a compare call the comparison is a read before the
// write, so two calls at the same moment can both succeed.
type Records struct {
	KV     interfaces.KVStore
	Memory *sync.Map
}

// get returns the stored record, or nil when the key has none.
func (r Records) get(ctx context.Context, key string) ([]byte, error) {
	if r.KV == nil {
		value, ok := r.Memory.Load(key)
		if !ok {
			return nil, nil
		}
		stored, ok := value.(string)
		if !ok {
			return nil, errors.New(errors.ErrStorage, recordOp, "the deletion protection record cannot be read")
		}
		return []byte(stored), nil
	}
	data, err := r.KV.Get(ctx, key)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, nil
		}
		return nil, errors.Wrap(err, errors.ErrStorage, recordOp)
	}
	if len(data) == 0 {
		return nil, nil
	}
	return data, nil
}

func (r Records) putIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if r.KV == nil {
		_, taken := r.Memory.LoadOrStore(key, string(value))
		return !taken, nil
	}
	if c, ok := r.KV.(creator); ok {
		done, err := c.PutIfAbsent(ctx, key, value)
		return done, storageError(err)
	}
	current, err := r.get(ctx, key)
	if err != nil || current != nil {
		return false, err
	}
	return true, storageError(r.KV.Put(ctx, key, value))
}

func (r Records) swap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	if r.KV == nil {
		return r.Memory.CompareAndSwap(key, string(expected), string(next)), nil
	}
	if s, ok := r.KV.(swapper); ok {
		done, err := s.CompareAndSwap(ctx, key, expected, next)
		return done, storageError(err)
	}
	current, err := r.get(ctx, key)
	if err != nil || !bytes.Equal(current, expected) {
		return false, err
	}
	return true, storageError(r.KV.Put(ctx, key, next))
}

// remove deletes the record if it is still the expected one. A record that
// changed belongs to another key and stays.
func (r Records) remove(ctx context.Context, key string, expected []byte) error {
	if r.KV == nil {
		r.Memory.CompareAndDelete(key, string(expected))
		return nil
	}
	if d, ok := r.KV.(deleter); ok {
		_, err := d.CompareAndDelete(ctx, key, expected)
		return storageError(err)
	}
	current, err := r.get(ctx, key)
	if err != nil || !bytes.Equal(current, expected) {
		return err
	}
	if err := r.KV.Delete(ctx, key); err != nil && !errors.IsNotFound(err) {
		return storageError(err)
	}
	return nil
}

func storageError(err error) error {
	if err == nil {
		return nil
	}
	return errors.Wrap(err, errors.ErrStorage, recordOp)
}

// Protected reports whether an ordinary delete of an existing key is refused:
// the key has deletion protection, or no record says that it has none. flag is
// the protection its metadata carries.
func (r Records) Protected(ctx context.Context, keyID string, flag bool) (bool, error) {
	data, err := r.get(ctx, RecordKey(keyID))
	if err != nil {
		return false, err
	}
	if data == nil {
		return true, nil
	}
	rec, err := decodeRecord(data)
	if err != nil {
		return false, err
	}
	return flag || rec.Creating || *rec.Protected, nil
}

// Deletion is a deletion that Records allowed.
type Deletion struct {
	records Records
	key     string
	data    []byte
}

// AllowDelete refuses the deletion of a key that has deletion protection, with
// force too, and of one whose protection cannot be read. A key without a record
// needs force. A key the manager does not know is left to the delete itself,
// which reports it or finishes an interrupted deletion.
func (r Records) AllowDelete(ctx context.Context, keys KeyGetter, keyID string, force bool) (*Deletion, error) {
	meta, err := lookup(ctx, keys, keyID)
	if err != nil {
		return nil, err
	}
	if meta != nil && meta.DeletionProtection {
		return nil, ErrProtected()
	}
	d := &Deletion{records: r, key: RecordKey(keyID)}
	if d.data, err = r.get(ctx, d.key); err != nil {
		return nil, err
	}
	known := false
	if d.data != nil {
		rec, err := decodeRecord(d.data)
		if err != nil {
			return nil, err
		}
		if known = !rec.Creating; known && *rec.Protected {
			return nil, ErrProtected()
		}
	}
	if meta != nil && !known && !force {
		return nil, ErrUnknown()
	}
	return d, nil
}

// Clear removes the record AllowDelete read. Call it only after the key is
// deleted. The record of a key made since then under the same name stays.
func (d *Deletion) Clear(ctx context.Context) error {
	if d.data == nil {
		return nil
	}
	return d.records.remove(ctx, d.key, d.data)
}

// Claim is the record of a key that is being created.
type Claim struct {
	records  Records
	op       string
	key      string
	rec      record
	data     []byte // the record as this claim wrote it
	settled  []byte // the record after Settle, once Settle was tried
	previous []byte // the leftover record this claim replaced
}

// Claim writes the record of a key before the key is made, so the key is never
// there without one. The record of an existing key is not touched. One whose
// key is gone is replaced; if a creation is still running behind it, that
// creation's Settle fails and takes its key back.
func (r Records) Claim(ctx context.Context, keys KeyGetter, keyID string, protected bool, op string) (*Claim, error) {
	c := &Claim{
		records: r,
		op:      op,
		key:     RecordKey(keyID),
		rec:     record{ID: rand.Text(), Protected: &protected, Creating: true},
	}
	var err error
	if c.data, err = c.rec.encode(); err != nil {
		return nil, errors.Wrap(err, errors.ErrInternal, op)
	}
	done, err := r.putIfAbsent(ctx, c.key, c.data)
	if err != nil {
		return nil, err
	}
	if done {
		return c, nil
	}

	if c.previous, err = r.get(ctx, c.key); err != nil {
		return nil, err
	}
	if _, err := keys.GetKey(ctx, keyID); err == nil {
		return nil, errors.New(errors.ErrAlreadyExists, op, "a key with this name already exists")
	} else if !isMissing(err) {
		return nil, errors.Wrap(err, lookupCode(err), op)
	}
	if c.previous != nil {
		done, err = r.swap(ctx, c.key, c.previous, c.data)
	} else {
		done, err = r.putIfAbsent(ctx, c.key, c.data)
	}
	if err != nil {
		return nil, err
	}
	if !done {
		return nil, errors.New(errors.ErrConflict, op, "another key with this name is being created")
	}
	return c, nil
}

// Settle makes the record answer for the created key.
func (c *Claim) Settle(ctx context.Context) error {
	final := c.rec
	final.Creating = false
	next, err := final.encode()
	if err != nil {
		return errors.Wrap(err, errors.ErrInternal, c.op)
	}
	c.settled = next
	done, err := c.records.swap(ctx, c.key, c.data, next)
	if err != nil {
		return err
	}
	if !done {
		return errors.New(errors.ErrConflict, c.op, "the deletion protection record was taken over by another creation of the name")
	}
	return nil
}

// Release takes the record back. Call it only when the key was not made or is
// deleted again. A leftover record it replaced is restored.
func (c *Claim) Release(ctx context.Context) error {
	if c.previous != nil {
		done, err := c.records.swap(ctx, c.key, c.data, c.previous)
		if err != nil || done {
			return err
		}
	} else if err := c.records.remove(ctx, c.key, c.data); err != nil {
		return err
	}
	if c.settled == nil {
		return nil
	}
	return c.records.remove(ctx, c.key, c.settled)
}

// KeyDeleter deletes a key. The KMS manager implements it.
type KeyDeleter interface {
	DeleteKey(ctx context.Context, keyID string) error
}

// Rollback deletes the key this claim is for and then takes the record back.
// A key that could not be deleted is still there, so its record stays and says
// what was asked for it. The error carries cause and every cleanup that failed.
func (c *Claim) Rollback(ctx context.Context, keys KeyDeleter, keyID string, cause error) error {
	if err := keys.DeleteKey(ctx, keyID); err != nil && !isMissing(err) {
		cause = stderrors.Join(cause, err)
		if c.settled != nil {
			return cause
		}
		return stderrors.Join(cause, c.Settle(ctx))
	}
	return stderrors.Join(cause, c.Release(ctx))
}
