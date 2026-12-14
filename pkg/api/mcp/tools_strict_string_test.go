//go:build mcp

package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
)

func TestGetStrictString(t *testing.T) {
	args := map[string]interface{}{
		"null":   nil,
		"string": "PSS",
		"number": float64(123),
		"array":  []interface{}{"PSS"},
	}

	v, err := getStrictString(args, "absent")
	require.NoError(t, err)
	assert.Equal(t, "", v)

	v, err = getStrictString(args, "null")
	require.NoError(t, err)
	assert.Equal(t, "", v)

	v, err = getStrictString(args, "string")
	require.NoError(t, err)
	assert.Equal(t, "PSS", v)

	for _, key := range []string{"number", "array"} {
		v, err = getStrictString(args, key)
		require.Error(t, err, key)
		assert.Equal(t, "", v, key)
		var argErr *strictStringArgError
		require.True(t, errors.As(err, &argErr), key)
		assert.Equal(t, key, argErr.Arg)
		assert.Equal(t, qberrors.ErrInvalidInput, argErr.ErrorCode())
	}
}

func TestCryptoSign_RejectsNonStringArguments(t *testing.T) {
	cases := []struct {
		name string
		key  string
		val  interface{}
	}{
		{"padding array", "padding", []interface{}{"PSS"}},
		{"mgf1_hash number", "mgf1_hash", float64(123)},
		{"hash_algorithm bool", "hash_algorithm", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// No Sign expectation: reaching the service fails the test.
			mockSvc := testutil.NewMockQuicBaaS()
			l, _ := logger.New(logger.LogConfig{Level: "error", Output: "stdout"})
			registry := &ToolRegistry{service: mockSvc, logger: l}
			registry.registerCryptoTools()

			args := pssSaltArgs(float64(20))
			args[tc.key] = tc.val

			_, err := registry.ExecuteTool(context.Background(), "quicbaas_crypto_sign", args)
			require.Error(t, err)
			var argErr *strictStringArgError
			require.True(t, errors.As(err, &argErr), "want *strictStringArgError, got %T: %v", err, err)
			assert.Equal(t, tc.key, argErr.Arg)
			assert.Equal(t, qberrors.ErrInvalidInput, argErr.ErrorCode())
			mockSvc.AssertNotCalled(t, "Sign")
		})
	}
}
