//go:build mcp && rag

package mcp

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// =============================================================================
// Helper Function Additional Tests
// =============================================================================

func TestGetUint64_AllBranches(t *testing.T) {
	tests := []struct {
		name     string
		args     map[string]interface{}
		key      string
		expected uint64
	}{
		{"float64 value", map[string]interface{}{"key": float64(100)}, "key", 100},
		{"missing key", map[string]interface{}{}, "key", 0},
		{"zero value", map[string]interface{}{"key": float64(0)}, "key", 0},
		{"large value", map[string]interface{}{"key": float64(999999)}, "key", 999999},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := getUint64(tc.args, tc.key)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestGetBool_AllBranches(t *testing.T) {
	tests := []struct {
		name     string
		args     map[string]interface{}
		key      string
		expected bool
	}{
		{"true value", map[string]interface{}{"key": true}, "key", true},
		{"false value", map[string]interface{}{"key": false}, "key", false},
		{"missing key", map[string]interface{}{}, "key", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := getBool(tc.args, tc.key)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func TestGetString_AllBranches(t *testing.T) {
	tests := []struct {
		name     string
		args     map[string]interface{}
		key      string
		expected string
	}{
		{"string value", map[string]interface{}{"key": "value"}, "key", "value"},
		{"missing key", map[string]interface{}{}, "key", ""},
		{"empty string", map[string]interface{}{"key": ""}, "key", ""},
		{"non-string", map[string]interface{}{"key": 123}, "key", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := getString(tc.args, tc.key)
			assert.Equal(t, tc.expected, result)
		})
	}
}

// =============================================================================
// Is-Tool Function Coverage Tests (using correct tool names)
// =============================================================================

func TestIsObjectTransferTool_AllBranches(t *testing.T) {
	transferTools := []string{
		"quicbaas_object_transfer_fetch",
		"quicbaas_object_transfer_stream_fetch",
	}

	for _, name := range transferTools {
		assert.True(t, isObjectTransferTool(name), "expected %s to be object transfer tool", name)
	}

	assert.False(t, isObjectTransferTool("quicbaas_object_put"))
	assert.False(t, isObjectTransferTool("qrdb_put"))
	assert.False(t, isObjectTransferTool(""))
}

func TestIsIAMTool_AllBranches(t *testing.T) {
	iamTools := []string{
		"quicbaas_iam_whoami",
		"quicbaas_iam_create_token",
		"quicbaas_iam_revoke_token",
	}

	for _, name := range iamTools {
		assert.True(t, isIAMTool(name), "expected %s to be IAM tool", name)
	}

	assert.False(t, isIAMTool("quicbaas_kms_encrypt"))
	assert.False(t, isIAMTool("qrdb_put"))
	assert.False(t, isIAMTool(""))
}

func TestIsVectorTool_AllBranches(t *testing.T) {
	vectorTools := []string{
		"quicbaas_vector_put",
		"qrdb_vector_get",
		"qrdb_vector_delete",
		"quicbaas_vector_search",
		"quicbaas_vector_batch_put",
		"quicbaas_vector_batch_get",
		"qrdb_vector_batch_delete",
	}

	for _, name := range vectorTools {
		assert.True(t, isVectorTool(name), "expected %s to be vector tool", name)
	}

	assert.False(t, isVectorTool("quicbaas_kms_encrypt"))
	assert.False(t, isVectorTool("qrdb_put"))
	assert.False(t, isVectorTool(""))
}

func TestIsCertificateTool_AllBranches(t *testing.T) {
	certTools := []string{
		"quicbaas_certificate_issue",
		"quicbaas_certificate_sign_csr",
		"quicbaas_certificate_revoke",
		"quicbaas_certificate_verify",
		"quicbaas_certificate_get_ca",
		"quicbaas_certificate_get_tls_config",
	}

	for _, name := range certTools {
		assert.True(t, isCertificateTool(name), "expected %s to be certificate tool", name)
	}

	assert.False(t, isCertificateTool("quicbaas_kms_encrypt"))
	assert.False(t, isCertificateTool("qrdb_put"))
	assert.False(t, isCertificateTool(""))
}
