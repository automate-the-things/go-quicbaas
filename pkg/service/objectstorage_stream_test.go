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

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// trickleReader yields its content a few bytes per Read, the way a
// network body arrives, and records the largest read it served.
type trickleReader struct {
	data []byte
	step int
}

func (r *trickleReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := r.step
	if n > len(p) {
		n = len(p)
	}
	if n > len(r.data) {
		n = len(r.data)
	}
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

func TestPutObjectStream_StoresTheStreamedBytes(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	data := bytes.Repeat([]byte("streamed object bytes "), 200)
	sum := sha256.Sum256(data)

	resp, err := svc.(PutObjectStreamer).PutObjectStream(ctx, &PutObjectStreamRequest{
		PutObjectRequest: PutObjectRequest{Key: "test:streamed", ContentType: "application/octet-stream", Checksum: sum[:]},
		Body:             &trickleReader{data: data, step: 7},
		Size:             int64(len(data)),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(len(data)), resp.Size)
	assert.Equal(t, sum[:], resp.Checksum)

	got, err := svc.GetObject(ctx, &GetObjectRequest{Key: "test:streamed"})
	require.NoError(t, err)
	assert.Equal(t, data, got.Value)
}

// TestPutObjectStream_RefusesABodyOfTheWrongSize checks that a body shorter
// or longer than the declared size is refused and leaves no object.
func TestPutObjectStream_RefusesABodyOfTheWrongSize(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	data := []byte("twelve bytes")
	for _, size := range []int64{int64(len(data)) - 1, int64(len(data)) + 1} {
		_, err := svc.(PutObjectStreamer).PutObjectStream(ctx, &PutObjectStreamRequest{
			PutObjectRequest: PutObjectRequest{Key: "test:sized"},
			Body:             bytes.NewReader(data),
			Size:             size,
		})
		var mismatch *StreamSizeMismatchError
		require.True(t, errors.As(err, &mismatch), "size %d: %v", size, err)
		var qbErr *dberrors.QBError
		require.True(t, errors.As(err, &qbErr))
		assert.Equal(t, dberrors.ErrInvalidInput, qbErr.Code)

		_, err = svc.GetObject(ctx, &GetObjectRequest{Key: "test:sized"})
		require.Error(t, err, "size %d: a refused stream left an object", size)
	}
}

// TestPutObjectStream_RefusesAChecksumMismatch checks that a streamed body
// whose SHA-256 is not the request's checksum leaves no object.
func TestPutObjectStream_RefusesAChecksumMismatch(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	data := []byte("checksummed")
	wrong := sha256.Sum256([]byte("other"))
	_, err := svc.(PutObjectStreamer).PutObjectStream(ctx, &PutObjectStreamRequest{
		PutObjectRequest: PutObjectRequest{Key: "test:checked", Checksum: wrong[:]},
		Body:             bytes.NewReader(data),
		Size:             int64(len(data)),
	})
	require.Error(t, err)
	_, err = svc.GetObject(ctx, &GetObjectRequest{Key: "test:checked"})
	require.Error(t, err, "a refused stream left an object")
}

// TestPutObjectStream_VerifyGuardsTheKey checks that Verify runs once the
// whole body is read and that a body it refuses never becomes visible
// under the key: the object stored there before is still served.
func TestPutObjectStream_VerifyGuardsTheKey(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	stored := []byte("the verified bytes")
	_, err := svc.PutObject(ctx, &PutObjectRequest{Key: "test:guarded", Value: stored})
	require.NoError(t, err)

	errRefused := errors.New("refused by verify")
	forged := []byte("bytes that fail verify")
	body := &trickleReader{data: forged, step: 5}
	_, err = svc.(PutObjectStreamer).PutObjectStream(ctx, &PutObjectStreamRequest{
		PutObjectRequest: PutObjectRequest{Key: "test:guarded"},
		Body:             body,
		Size:             int64(len(forged)),
		Verify: func() error {
			assert.Empty(t, body.data, "verify ran before the body was read in full")
			return errRefused
		},
	})
	require.ErrorIs(t, err, errRefused)
	got, err := svc.GetObject(ctx, &GetObjectRequest{Key: "test:guarded"})
	require.NoError(t, err)
	assert.Equal(t, stored, got.Value, "a refused stream replaced the stored object")

	verified := []byte("bytes that pass verify")
	_, err = svc.(PutObjectStreamer).PutObjectStream(ctx, &PutObjectStreamRequest{
		PutObjectRequest: PutObjectRequest{Key: "test:guarded"},
		Body:             bytes.NewReader(verified),
		Size:             int64(len(verified)),
		Verify:           func() error { return nil },
	})
	require.NoError(t, err)
	got, err = svc.GetObject(ctx, &GetObjectRequest{Key: "test:guarded"})
	require.NoError(t, err)
	assert.Equal(t, verified, got.Value)
}

func TestPutObjectStreamRequest_Validate(t *testing.T) {
	body := bytes.NewReader([]byte("x"))
	for name, req := range map[string]*PutObjectStreamRequest{
		"nil":     nil,
		"no key":  {Body: body, Size: 1},
		"no body": {PutObjectRequest: PutObjectRequest{Key: "test:k"}, Size: 1},
		"empty":   {PutObjectRequest: PutObjectRequest{Key: "test:k"}, Body: body},
	} {
		err := req.Validate()
		var qbErr *dberrors.QBError
		require.True(t, errors.As(err, &qbErr), name)
		assert.Equal(t, dberrors.ErrInvalidInput, qbErr.Code, name)
	}
	require.NoError(t, (&PutObjectStreamRequest{PutObjectRequest: PutObjectRequest{Key: "test:k"}, Body: body, Size: 1}).Validate())
}

// readBackReader reads its content from the object service when it is
// first read, the way the registry streams a blob from chunks it staged
// as objects.
type readBackReader struct {
	ctx context.Context
	svc ObjectStorageService
	key string
	r   io.Reader
}

func (r *readBackReader) Read(p []byte) (int, error) {
	if r.r == nil {
		got, err := r.svc.GetObject(r.ctx, &GetObjectRequest{Key: r.key})
		if err != nil {
			return 0, err
		}
		r.r = bytes.NewReader(got.Value)
	}
	return r.r.Read(p)
}

// TestPutObjectStream_BodyMayReadTheService checks that a streamed body is
// read with no lock of the service held: a body that reads an object of
// the same service, here the very key being replaced, is stored.
func TestPutObjectStream_BodyMayReadTheService(t *testing.T) {
	svc, _, _, _ := createObjstoreTestService(t)
	ctx := tenantctx.WithSystem(context.Background())
	data := []byte("first version")
	_, err := svc.PutObject(ctx, &PutObjectRequest{Key: "test:again", Value: data})
	require.NoError(t, err)

	_, err = svc.(PutObjectStreamer).PutObjectStream(ctx, &PutObjectStreamRequest{
		PutObjectRequest: PutObjectRequest{Key: "test:again"},
		Body:             &readBackReader{ctx: ctx, svc: svc, key: "test:again"},
		Size:             int64(len(data)),
	})
	require.NoError(t, err)
	got, err := svc.GetObject(ctx, &GetObjectRequest{Key: "test:again"})
	require.NoError(t, err)
	assert.Equal(t, data, got.Value)
}
