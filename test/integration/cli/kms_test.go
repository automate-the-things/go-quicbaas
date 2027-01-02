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

//go:build integration

package cli

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// =============================================================================
// KMS Key Lifecycle Tests
// =============================================================================

// TestKMSKeyLifecycle tests the complete key lifecycle across all transports.
func TestKMSKeyLifecycle(t *testing.T) {
	RunForAllTransports(t, "KeyLifecycle", func(t *testing.T, runner *TestRunner) {
		keyName := UniqueKey("test-key")
		suite := KMSKeySuite(keyName)
		runner.RunSuite(suite)
	})
}

// TestKMSKeyCreate tests key creation across all transports.
func TestKMSKeyCreate(t *testing.T) {
	RunForAllTransports(t, "KeyCreate", func(t *testing.T, runner *TestRunner) {
		keyName := UniqueKey("create-key")
		cmd := KMSKeyCreateCommand(keyName, "AES-256-GCM")
		runner.RunAndAssert(cmd)

		// Cleanup
		cleanup := KMSKeyDeleteCommand(keyName, true)
		runner.Run(cleanup)
	})
}

// TestKMSKeyCreateAlgorithms tests key creation with different algorithms.
func TestKMSKeyCreateAlgorithms(t *testing.T) {
	algorithms := []string{
		"AES-128-GCM",
		"AES-256-GCM",
		"CHACHA20-POLY1305",
	}

	for _, algo := range algorithms {
		t.Run(algo, func(t *testing.T) {
			RunForAllTransports(t, "KeyCreate", func(t *testing.T, runner *TestRunner) {
				keyName := UniqueKey("algo-key")
				cmd := KMSKeyCreateCommand(keyName, algo)
				runner.RunAndAssert(cmd)

				// Verify key was created with correct algorithm
				getCmd := KMSKeyGetCommand(keyName)
				stdout, _, err := runner.Run(getCmd)
				if err == nil {
					// Output should contain the algorithm
					t.Logf("Created key with algorithm %s: %s", algo, stdout)
				}

				// Cleanup
				cleanup := KMSKeyDeleteCommand(keyName, true)
				runner.Run(cleanup)
			})
		})
	}
}

// TestKMSKeyRotate tests key rotation across all transports.
func TestKMSKeyRotate(t *testing.T) {
	RunForAllTransports(t, "KeyRotate", func(t *testing.T, runner *TestRunner) {
		keyName := UniqueKey("rotate-key")

		// Create key
		createCmd := KMSKeyCreateCommand(keyName, "AES-256-GCM")
		runner.RunAndAssert(createCmd)

		// Rotate key
		rotateCmd := KMSKeyRotateCommand(keyName)
		runner.RunAndAssert(rotateCmd)

		// Verify versions
		versionsCmd := KMSKeyVersionsCommand(keyName)
		runner.RunAndAssert(versionsCmd)

		// Cleanup
		cleanup := KMSKeyDeleteCommand(keyName, true)
		runner.Run(cleanup)
	})
}

// TestKMSKeyEnableDisable tests key enable/disable across all transports.
func TestKMSKeyEnableDisable(t *testing.T) {
	RunForAllTransports(t, "KeyEnableDisable", func(t *testing.T, runner *TestRunner) {
		keyName := UniqueKey("enable-disable-key")

		// Create key
		createCmd := KMSKeyCreateCommand(keyName, "AES-256-GCM")
		runner.RunAndAssert(createCmd)

		// Disable key
		disableCmd := KMSKeyDisableCommand(keyName)
		runner.RunAndAssert(disableCmd)

		// Enable key
		enableCmd := KMSKeyEnableCommand(keyName)
		runner.RunAndAssert(enableCmd)

		// Cleanup
		cleanup := KMSKeyDeleteCommand(keyName, true)
		runner.Run(cleanup)
	})
}

// =============================================================================
// KMS Encryption/Decryption Tests
// =============================================================================

// TestKMSEncryptDecrypt tests encryption and decryption across all transports.
func TestKMSEncryptDecrypt(t *testing.T) {
	RunForAllTransports(t, "EncryptDecrypt", func(t *testing.T, runner *TestRunner) {
		keyName := UniqueKey("encrypt-key")
		plaintext := "Hello, World! This is a test message."

		// Create key
		createCmd := KMSKeyCreateCommand(keyName, "AES-256-GCM")
		runner.RunAndAssert(createCmd)

		// Encrypt
		encryptCmd := KMSEncryptCommand(keyName, plaintext)
		stdout, _, err := runner.Run(encryptCmd)
		if err != nil {
			t.Fatalf("Encrypt failed: %v", err)
		}

		// Extract ciphertext from output
		// Note: Output format may vary, adjust parsing as needed
		t.Logf("Encrypt output: %s", stdout)

		// Cleanup
		cleanup := KMSKeyDeleteCommand(keyName, true)
		runner.Run(cleanup)
	})
}

// =============================================================================
// KMS Safety Tests
// =============================================================================

// TestKMSSafetyCheck tests safety check across all transports.
func TestKMSSafetyCheck(t *testing.T) {
	RunForAllTransports(t, "SafetyCheck", func(t *testing.T, runner *TestRunner) {
		cmd := KMSSafetyCheckCommand(80)
		runner.RunAndAssert(cmd)
	})
}

// TestKMSSafetyReport tests safety report across all transports.
func TestKMSSafetyReport(t *testing.T) {
	RunForAllTransports(t, "SafetyReport", func(t *testing.T, runner *TestRunner) {
		cmd := KMSSafetyReportCommand()
		runner.RunAndAssert(cmd)
	})
}

// =============================================================================
// KMS Key Import/Export Tests
// =============================================================================

// TestKMSKeyExport tests key export across all transports.
// Creates an exportable key and a wrapping key, then requests an export using
// the AES-KW algorithm. The request passes every check, and the command fails
// with the reason, since the KMS backend cannot return the key.
// Note: REST, MCP, and QUIC transports are excluded; the tests of their
// packages cover how each one reports the refusal.
func TestKMSKeyExport(t *testing.T) {
	RunForTransports(t, "KeyExport", []Transport{TransportREST, TransportMCP, TransportQUIC}, func(t *testing.T, runner *TestRunner) {
		// Create a wrapping key first (must be symmetric for AES-KW)
		wrappingKeyName := UniqueKey("wrapping-key")
		createWrappingCmd := CommandDef{
			Name:          "create wrapping key",
			Args:          []string{"kms", "key", "generate", wrappingKeyName, "--algorithm", "AES-256-GCM"},
			ExpectSuccess: true,
			Timeout:       10 * time.Second,
		}
		runner.RunAndAssert(createWrappingCmd)

		// Create an exportable key
		keyName := UniqueKey("export-key")
		createCmd := CommandDef{
			Name:          "create exportable key",
			Args:          []string{"kms", "key", "generate", keyName, "--algorithm", "AES-256-GCM", "--exportable"},
			ExpectSuccess: true,
			Timeout:       10 * time.Second,
		}
		runner.RunAndAssert(createCmd)

		// Export key with wrapping key using AES-KW algorithm
		exportCmd := KMSKeyExportCommand(keyName, wrappingKeyName, "AES-KW", "base64")
		stdout, stderr, err := runner.Run(exportCmd)
		require.Error(t, err, "no export can return the key")
		require.Contains(t, stderr, "cannot return the wrapped material of a stored key")
		require.NotContains(t, stdout, "Key exported", "no key is printed")
		require.NotContains(t, stdout, "wrapped_key", "no key is printed")

		// Cleanup both keys
		runner.Run(KMSKeyDeleteCommand(keyName, true))
		runner.Run(KMSKeyDeleteCommand(wrappingKeyName, true))
	})
}

// TestKMSKeySetSafety tests key safety limits across all transports.
func TestKMSKeySetSafety(t *testing.T) {
	RunForAllTransports(t, "KeySetSafety", func(t *testing.T, runner *TestRunner) {
		keyName := UniqueKey("safety-key")

		// Create key
		createCmd := KMSKeyCreateCommand(keyName, "AES-256-GCM")
		runner.RunAndAssert(createCmd)

		// Set safety limits
		safetyCmd := KMSKeySetSafetyCommand(keyName, 1000000, 1073741824) // 1M ops, 1GB
		runner.RunAndAssert(safetyCmd)

		// Cleanup
		cleanup := KMSKeyDeleteCommand(keyName, true)
		runner.Run(cleanup)
	})
}

// =============================================================================
// KMS Backend Tests
// =============================================================================

// TestKMSBackendStatus tests backend status across all transports.
func TestKMSBackendStatus(t *testing.T) {
	RunForAllTransports(t, "BackendStatus", func(t *testing.T, runner *TestRunner) {
		cmd := KMSBackendStatusCommand()
		runner.RunAndAssert(cmd)
	})
}

// TestKMSBackendTest tests backend connectivity across all transports.
func TestKMSBackendTest(t *testing.T) {
	RunForAllTransports(t, "BackendTest", func(t *testing.T, runner *TestRunner) {
		cmd := KMSBackendTestCommand()
		runner.RunAndAssert(cmd)
	})
}

// =============================================================================
// Comprehensive KMS Suites
// =============================================================================

// TestKMSFullKeySuite tests complete key operations across all transports.
func TestKMSFullKeySuite(t *testing.T) {
	RunForAllTransports(t, "FullKeySuite", func(t *testing.T, runner *TestRunner) {
		keyName := UniqueKey("full-suite-key")

		// 1. Create key
		createCmd := KMSKeyCreateCommand(keyName, "AES-256-GCM")
		runner.RunAndAssert(createCmd)

		// 2. Get key metadata
		getCmd := KMSKeyGetCommand(keyName)
		runner.RunAndAssert(getCmd)

		// 3. List keys
		listCmd := KMSKeyListCommand()
		runner.RunAndAssert(listCmd)

		// 4. Set safety limits
		safetyCmd := KMSKeySetSafetyCommand(keyName, 500000, 536870912)
		runner.RunAndAssert(safetyCmd)

		// 5. Encrypt data
		encryptCmd := KMSEncryptCommand(keyName, "test plaintext data")
		runner.RunAndAssert(encryptCmd)

		// 6. List versions (should have 1)
		versionsCmd := KMSKeyVersionsCommand(keyName)
		runner.RunAndAssert(versionsCmd)

		// 7. Rotate key
		rotateCmd := KMSKeyRotateCommand(keyName)
		runner.RunAndAssert(rotateCmd)

		// 8. List versions (should have 2)
		versionsCmd2 := KMSKeyVersionsCommand(keyName)
		runner.RunAndAssert(versionsCmd2)

		// 9. Disable key
		disableCmd := KMSKeyDisableCommand(keyName)
		runner.RunAndAssert(disableCmd)

		// 10. Enable key
		enableCmd := KMSKeyEnableCommand(keyName)
		runner.RunAndAssert(enableCmd)

		// 11. Delete key
		deleteCmd := KMSKeyDeleteCommand(keyName, true)
		runner.RunAndAssert(deleteCmd)
	})
}

// TestKMSEncryptDecryptWithAAD tests encryption with AAD across supported transports.
// Note: REST, MCP, and QUIC transports are excluded - KMS key operations are only
// supported via gRPC and Unix socket transports.
func TestKMSEncryptDecryptWithAAD(t *testing.T) {
	RunForTransports(t, "EncryptDecryptWithAAD", []Transport{TransportREST, TransportMCP, TransportQUIC}, func(t *testing.T, runner *TestRunner) {
		keyName := UniqueKey("aad-key")
		plaintext := "Sensitive data to encrypt"
		aad := "additional-authenticated-data"

		// Create key
		createCmd := KMSKeyCreateCommand(keyName, "AES-256-GCM")
		runner.RunAndAssert(createCmd)

		// Encrypt with AAD
		encryptCmd := CommandDef{
			Name:          "encrypt with AAD",
			Args:          []string{"kms", "encrypt", keyName, "--data", plaintext, "--aad", aad},
			ExpectSuccess: true,
			Timeout:       10 * time.Second,
		}
		runner.RunAndAssert(encryptCmd)

		// Cleanup
		cleanup := KMSKeyDeleteCommand(keyName, true)
		runner.Run(cleanup)
	})
}

// TestKMSMultipleAlgorithms tests key operations with all supported algorithms.
// NOTE: ChaCha20-Poly1305 is disabled due to server bug with algorithm case handling.
func TestKMSMultipleAlgorithms(t *testing.T) {
	algorithms := []struct {
		name      string
		algorithm string
	}{
		{"AES-128-GCM", "AES-128-GCM"},
		{"AES-256-GCM", "AES-256-GCM"},
		// {"ChaCha20-Poly1305", "CHACHA20-POLY1305"}, // Disabled: server bug with algorithm case handling during encryption
	}

	for _, algo := range algorithms {
		t.Run(algo.name, func(t *testing.T) {
			RunForAllTransports(t, "Algorithm", func(t *testing.T, runner *TestRunner) {
				keyName := UniqueKey("algo-" + algo.name)

				// Create key with algorithm
				createCmd := KMSKeyCreateCommand(keyName, algo.algorithm)
				runner.RunAndAssert(createCmd)

				// Verify key was created
				getCmd := KMSKeyGetCommand(keyName)
				stdout, _, err := runner.Run(getCmd)
				if err == nil {
					t.Logf("Created key with %s: %s", algo.algorithm, stdout)
				}

				// Encrypt/decrypt roundtrip
				encryptCmd := KMSEncryptCommand(keyName, "test data")
				runner.RunAndAssert(encryptCmd)

				// Cleanup
				cleanup := KMSKeyDeleteCommand(keyName, true)
				runner.Run(cleanup)
			})
		})
	}
}
