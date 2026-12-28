// Package kmsdelete holds the refusals every path that deletes a KMS key makes
// before it changes anything. Deletion destroys the key at once, so a check
// that runs after the key is disabled, or not at all, cannot be undone.
package kmsdelete

import (
	"context"
	stderrors "errors"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

const op = "kms.DeleteKey"

// KeyGetter reads a key's metadata. The KMS manager implements it.
type KeyGetter interface {
	GetKey(ctx context.Context, keyID string) (interface{}, error)
}

// RefuseWindow refuses a deletion that asks for a pending window. No window is
// implemented, so every value but 0 is refused the same way.
func RefuseWindow(days int) error {
	if days == 0 {
		return nil
	}
	return errors.New(errors.ErrNotImplemented, op, "a pending deletion window is not implemented; the key was not deleted, omit pending_window_days to destroy it at once")
}

// RefuseProtected refuses the deletion of a key whose metadata carries
// deletion protection. Metadata that cannot be read refuses too. A key that
// does not exist is left to the delete itself, which reports it or finishes an
// interrupted deletion. A forced deletion does not call it.
func RefuseProtected(ctx context.Context, keys KeyGetter, keyID string) error {
	meta, err := lookup(ctx, keys, keyID)
	if err != nil {
		return err
	}
	if meta != nil && meta.DeletionProtection {
		return ErrProtected()
	}
	return nil
}

// lookup returns the key's metadata, nil for a key the manager does not know,
// and an error for metadata that cannot be read.
func lookup(ctx context.Context, keys KeyGetter, keyID string) (*kms.KeyMetadata, error) {
	data, err := keys.GetKey(ctx, keyID)
	if err != nil {
		if isMissing(err) {
			return nil, nil
		}
		return nil, errors.Wrap(err, lookupCode(err), op)
	}
	meta, ok := data.(*kms.KeyMetadata)
	if !ok || meta == nil {
		return nil, errors.New(errors.ErrInternal, op, "key metadata is not readable, so deletion protection cannot be checked; the key was not deleted")
	}
	return meta, nil
}

func isMissing(err error) bool {
	return stderrors.Is(err, kms.ErrKeyNotFound) || errors.IsNotFound(err)
}

// ErrProtected is the refusal of a deletion the key's protection forbids.
func ErrProtected() error {
	return errors.New(errors.ErrForbidden, op, "the key has deletion protection and was not deleted; force does not override it, and no operation takes the protection off a key")
}

// ErrUnknown is the refusal of an ordinary deletion of a key whose protection
// is not recorded.
func ErrUnknown() error {
	return errors.New(errors.ErrForbidden, op, "it is not known whether the key has deletion protection, because no record says so (it was made by an earlier release, for example); the key was not deleted, set force to delete it")
}

// lookupCode keeps the code of a classified lookup failure.
func lookupCode(err error) errors.ErrorCode {
	var qbErr *errors.QBError
	if stderrors.As(err, &qbErr) {
		return qbErr.Code
	}
	return errors.ErrInternal
}
