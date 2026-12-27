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

// Package staticset reads the static set of a node: the package of units the
// node starts before the store is reachable. The set is a directory in the OCI
// image layout, in the node's own image.
//
// Source reads the directory and proves that each blob is the one its digest
// names. It does not check a signature: what it returns is not yet trusted.
package staticset

import (
	"encoding/json"
	"io"
	"os"
	"path"
	"slices"

	imgspecv1 "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/jeremyhahn/go-quicbaas/pkg/ociregistry"
)

const (
	// maxLayoutFileBytes bounds oci-layout, which holds one version field.
	maxLayoutFileBytes = 4 << 10

	// maxDocumentBytes bounds index.json and each blob, which are read into
	// memory whole. It is the registry's own limit for a manifest, so a
	// package that could be pushed can be read here.
	maxDocumentBytes = 4 << 20

	// maxIndexManifests bounds how many blobs Open reads. A set holds its
	// package manifest, its signatures and one image for each container unit;
	// a node runs far fewer units than this before it reaches the store.
	maxIndexManifests = 256

	// indexSchemaVersion is the one schema version of an OCI image index.
	indexSchemaVersion = 2
)

// Source is an open image layout. Close releases it.
type Source struct {
	root  *os.Root
	index imgspecv1.Index
}

// Open opens the image layout in the directory dir, reads oci-layout and
// index.json, and checks each manifest index.json lists against its digest and
// size. No link inside the directory is followed, and no name outside it is
// read. A refusal is a *LayoutError or a *BlobError.
func Open(dir string) (*Source, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, &LayoutError{Reason: unreadable(err)}
	}
	s := &Source{root: root}
	if err := s.load(); err != nil {
		_ = root.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the directory. The source reads nothing after it.
func (s *Source) Close() error { return s.root.Close() }

// Manifests returns the descriptors index.json lists, in its order.
func (s *Source) Manifests() []imgspecv1.Descriptor {
	return slices.Clone(s.index.Manifests)
}

// ReadBlob returns the content of the blob desc names, once its size and its
// digest are checked. The bytes returned are the bytes checked. Only the
// digest and the size of desc are used: content embedded in a descriptor and
// its URLs are never read.
func (s *Source) ReadBlob(desc imgspecv1.Descriptor) ([]byte, error) {
	digest := desc.Digest.String()
	algorithm, encoded, err := ociregistry.ParseDigest(digest)
	if err != nil {
		return nil, &BlobError{Reason: ErrInvalidDigest}
	}
	if desc.Size > maxDocumentBytes {
		return nil, &BlobError{Digest: digest, Reason: ErrTooLarge}
	}
	content, err := s.read(path.Join(imgspecv1.ImageBlobsDir, algorithm, encoded), maxDocumentBytes)
	if err != nil {
		return nil, &BlobError{Digest: digest, Reason: err}
	}
	if int64(len(content)) != desc.Size {
		return nil, &BlobError{Digest: digest, Reason: ErrSizeMismatch}
	}
	if got, err := ociregistry.ComputeDigest(algorithm, content); err != nil || got != digest {
		return nil, &BlobError{Digest: digest, Reason: ErrDigestMismatch}
	}
	return content, nil
}

// load reads the two files of the layout and checks the blobs index.json
// lists.
func (s *Source) load() error {
	var layout imgspecv1.ImageLayout
	if err := s.readJSON(imgspecv1.ImageLayoutFile, maxLayoutFileBytes, &layout); err != nil {
		return err
	}
	if layout.Version != imgspecv1.ImageLayoutVersion {
		return &LayoutError{File: imgspecv1.ImageLayoutFile, Reason: ErrUnsupportedVersion}
	}
	if err := s.readJSON(imgspecv1.ImageIndexFile, maxDocumentBytes, &s.index); err != nil {
		return err
	}
	if s.index.SchemaVersion != indexSchemaVersion {
		return &LayoutError{File: imgspecv1.ImageIndexFile, Reason: ErrUnsupportedVersion}
	}
	if len(s.index.Manifests) > maxIndexManifests {
		return &LayoutError{File: imgspecv1.ImageIndexFile, Reason: ErrTooManyManifests}
	}
	for _, desc := range s.index.Manifests {
		if _, err := s.ReadBlob(desc); err != nil {
			return err
		}
	}
	return nil
}

// readJSON decodes the file name of the layout into into. The decoder's own
// error is dropped, since it can quote the file.
func (s *Source) readJSON(name string, limit int64, into any) error {
	content, err := s.read(name, limit)
	if err != nil {
		return &LayoutError{File: name, Reason: err}
	}
	if err := json.Unmarshal(content, into); err != nil {
		return &LayoutError{File: name, Reason: ErrMalformed}
	}
	return nil
}

// read returns the content of the plain file name, at most limit bytes long.
// Its error is, or wraps, one of the package's reasons.
func (s *Source) read(name string, limit int64) ([]byte, error) {
	f, err := s.open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	// One byte more than the limit tells a file that is too large from one
	// that ends at it, whatever size the file system reports.
	content, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, unreadable(err)
	}
	if int64(len(content)) > limit {
		return nil, ErrTooLarge
	}
	return content, nil
}

// open opens the plain file name, a slash-separated path below the root. The
// root keeps every name inside the directory but follows a link that stays in
// it, so each element is checked first, and the file opened must be the file
// checked.
func (s *Source) open(name string) (*os.File, error) {
	for i, c := range name {
		if c != '/' {
			continue
		}
		info, err := s.root.Lstat(name[:i])
		if err != nil {
			return nil, unreadable(err)
		}
		if !info.IsDir() {
			return nil, ErrNotRegular
		}
	}
	checked, err := s.root.Lstat(name)
	if err != nil {
		return nil, unreadable(err)
	}
	if !checked.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	f, err := s.root.Open(name)
	if err != nil {
		return nil, unreadable(err)
	}
	if opened, err := f.Stat(); err != nil || !os.SameFile(checked, opened) {
		_ = f.Close()
		return nil, ErrChanged
	}
	return f, nil
}
