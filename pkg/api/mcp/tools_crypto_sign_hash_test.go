//go:build mcp

package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

// TestCryptoSign_RejectsUnknownHashAlgorithm checks that quicbaas_crypto_sign
// refuses a hash_algorithm outside the supported set for every padding mode,
// pre-hashed or not, before the service is reached.
func TestCryptoSign_RejectsUnknownHashAlgorithm(t *testing.T) {
	cases := []struct {
		name string
		args map[string]interface{}
	}{
		{"PSS", pssSaltArgs(float64(20))},
		{"default padding", map[string]interface{}{
			"key_id":  "key-123",
			"message": "bWVzc2FnZSB0byBzaWdu",
		}},
		{"default padding pre_hashed", map[string]interface{}{
			"key_id":     "key-123",
			"message":    "bWVzc2FnZSB0byBzaWdu",
			"pre_hashed": true,
		}},
		{"PKCS1V15 pre_hashed", map[string]interface{}{
			"key_id":     "key-123",
			"message":    "bWVzc2FnZSB0byBzaWdu",
			"padding":    "PKCS1V15",
			"pre_hashed": true,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// No Sign expectation: reaching the service fails the test.
			mockSvc := testutil.NewMockQuicBaaS()
			l, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
			registry := &ToolRegistry{service: mockSvc, logger: l}
			registry.registerCryptoTools()

			args := tc.args
			args["hash_algorithm"] = "MD5"
			if _, ok := args["mgf1_hash"]; ok {
				args["mgf1_hash"] = "MD5"
			}

			_, err := registry.ExecuteTool(context.Background(), "quicbaas_crypto_sign", args)
			require.Error(t, err)
			var hashErr *api.UnsupportedHashAlgorithmError
			require.True(t, errors.As(err, &hashErr), "want *UnsupportedHashAlgorithmError, got %T: %v", err, err)
			assert.Equal(t, "MD5", hashErr.Algorithm)
			var qbErr *qberrors.QBError
			require.True(t, errors.As(err, &qbErr), "got %T: %v", err, err)
			assert.Equal(t, qberrors.ErrInvalidInput, qbErr.Code)
			mockSvc.AssertNotCalled(t, "Sign")
		})
	}
}
