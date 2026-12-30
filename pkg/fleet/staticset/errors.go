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

package staticset

import (
	"errors"
	"io/fs"
)

// Reasons a layout or a blob is refused. LayoutError and BlobError wrap them.
var (
	// ErrUnreadable is returned when a file or a directory cannot be opened
	// or read, or is missing.
	ErrUnreadable = errors.New("cannot be read")

	// ErrNotRegular is returned when a name of the layout is a link, or is
	// not the plain file or directory the layout puts there.
	ErrNotRegular = errors.New("is a link or not a plain file or directory")

	// ErrChanged is returned when a file was replaced while it was opened.
	ErrChanged = errors.New("was replaced while it was read")

	// ErrTooLarge is returned when a file is larger than its limit.
	ErrTooLarge = errors.New("is larger than the limit")

	// ErrMalformed is returned when oci-layout or index.json is not the JSON
	// document the image layout defines.
	ErrMalformed = errors.New("is not a valid image layout document")

	// ErrUnsupportedVersion is returned when oci-layout or index.json names a
	// version this reader does not know.
	ErrUnsupportedVersion = errors.New("names an unsupported version")

	// ErrTooManyManifests is returned when index.json lists more manifests
	// than a static set can need.
	ErrTooManyManifests = errors.New("lists too many manifests")

	// ErrInvalidDigest is returned when a descriptor's digest is not one the
	// registry accepts. The digest is not repeated: it is unchecked text.
	ErrInvalidDigest = errors.New("a descriptor has no usable digest")

	// ErrSizeMismatch is returned when a blob is not as long as its
	// descriptor says.
	ErrSizeMismatch = errors.New("does not have the size its descriptor gives")

	// ErrDigestMismatch is returned when a blob's content does not have the
	// digest it is named by.
	ErrDigestMismatch = errors.New("does not match its digest")
)

// unreadableError is ErrUnreadable with the operating system's reason, so that
// a missing file is told from one the agent may not read.
type unreadableError struct{ cause error }

// unreadable returns ErrUnreadable with the reason in err. The path is left
// out: the error around it names the file by its place in the layout.
func unreadable(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return &unreadableError{cause: err}
}

// Error implements the error interface.
func (e *unreadableError) Error() string {
	return ErrUnreadable.Error() + ": " + e.cause.Error()
}

// Unwrap returns ErrUnreadable and the operating system's reason.
func (e *unreadableError) Unwrap() []error { return []error{ErrUnreadable, e.cause} }

// LayoutError reports a layout that is refused. It names the setting and,
// where one file is at fault, the file; never what the file holds.
type LayoutError struct {
	// File is oci-layout or index.json, or empty for the directory itself.
	File string
	// Reason is, or wraps, one of the reasons above.
	Reason error
}

// Error implements the error interface.
func (e *LayoutError) Error() string {
	if e.File == "" {
		return "static_units.path: the directory " + e.Reason.Error()
	}
	return "static_units.path: " + e.File + " " + e.Reason.Error()
}

// Unwrap returns the reason.
func (e *LayoutError) Unwrap() error { return e.Reason }

// BlobError reports a blob that is refused.
type BlobError struct {
	// Digest names the blob. It is empty when the reason is ErrInvalidDigest.
	Digest string
	// Reason is, or wraps, one of the reasons above.
	Reason error
}

// Error implements the error interface.
func (e *BlobError) Error() string {
	if e.Digest == "" {
		return "static_units.path: " + e.Reason.Error()
	}
	return "static_units.path: blob " + e.Digest + " " + e.Reason.Error()
}

// Unwrap returns the reason.
func (e *BlobError) Unwrap() error { return e.Reason }
