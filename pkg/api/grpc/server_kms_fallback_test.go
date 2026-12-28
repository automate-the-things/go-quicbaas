// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC

package grpc

import (
	"context"
	"math"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/kms"
)

// Without the KMS service nothing keeps the protection of a key, so a key that
// asks for it is not made.
func TestKMSServer_Fallback_ProtectedKeyIsNotMade(t *testing.T) {
	made := false
	server := NewKMSServer(&mockKMSManager{
		generateKeyFunc: func(context.Context, *xkmssdk.KeyAttributes) (interface{}, error) {
			made = true
			return &kms.KeyMetadata{}, nil
		},
		importKeyFunc: func(context.Context, string, []byte, string) (interface{}, error) {
			made = true
			return &kms.KeyMetadata{}, nil
		},
	}, newTestLogger())
	spec := &pb.KeySpec{Algorithm: pb.KeyAlgorithm_KEY_ALG_AES_256_GCM, DeletionProtection: true}

	calls := map[string]func() error{
		"generate": func() error {
			_, err := server.GenerateKey(context.Background(), &pb.GenerateKeyRequest{Name: "guarded", KeySpec: spec})
			return err
		},
		"import": func() error {
			_, err := server.ImportKey(context.Background(), &pb.ImportKeyRequest{Name: "guarded", KeySpec: spec, KeyMaterial: []byte("material")})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			made = false
			err := call()
			assert.Equal(t, codes.Unimplemented, status.Code(err))
			assert.ErrorContains(t, err, "needs the KMS service")
			assert.False(t, made, "a refused creation made a key")
		})
	}
}

// The manager cannot say whether an ordinary key was meant to be protected.
func TestKMSServer_Fallback_DeleteNeedsForce(t *testing.T) {
	touched := false
	touch := func(context.Context, string) error {
		touched = true
		return nil
	}
	server := NewKMSServer(&mockKMSManager{
		getKeyFunc:     func(context.Context, string) (interface{}, error) { return &kms.KeyMetadata{}, nil },
		disableKeyFunc: touch,
		deleteKeyFunc:  touch,
	}, newTestLogger())

	_, err := server.DeleteKey(context.Background(), &pb.DeleteKeyRequest{KeyId: "k"})
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	assert.ErrorContains(t, err, "set force to delete it")
	assert.False(t, touched, "a refused deletion must not disable or delete the key")

	_, err = server.DeleteKey(context.Background(), &pb.DeleteKeyRequest{KeyId: "k", Force: true})
	assert.NoError(t, err)
	assert.True(t, touched)
}

func TestKMSServer_DeleteKey_WindowRange(t *testing.T) {
	server := NewKMSServer(&mockKMSManager{}, newTestLogger())
	for _, days := range []int32{math.MinInt32, math.MaxInt32} {
		for _, force := range []bool{false, true} {
			_, err := server.DeleteKey(context.Background(), &pb.DeleteKeyRequest{KeyId: "k", PendingWindowDays: days, Force: force})
			assert.Equal(t, codes.Unimplemented, status.Code(err), "window %d", days)
		}
	}
}
