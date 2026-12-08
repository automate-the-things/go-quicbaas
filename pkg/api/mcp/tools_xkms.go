//go:build mcp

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

package mcp

import (
	"context"
	"crypto"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	"github.com/jeremyhahn/go-xkms/sdk/go/transport"

	api "github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
	dbxkms "github.com/jeremyhahn/go-quicbaas/pkg/xkms"
)

// xkmsToolPrefix is the prefix used for all xkms-compatible MCP tool names.
const xkmsToolPrefix = "xkms."

// XKMSToolHandler is the function signature for xkms tool handlers.
type XKMSToolHandler func(ctx context.Context, args map[string]interface{}) (interface{}, error)

// ensureXKMSInitialized checks that the xkms service is initialized.
func ensureXKMSInitialized() error {
	if !xkmssdk.ServiceIsInitialized() {
		return &XKMSNotInitializedError{}
	}
	return nil
}

// pivService resolves the service-layer PIV composition service
// (Security().Auth().PIV() server half) — the single canonical path every
// transport uses. It fails closed with a typed error when the service facade
// is not wired.
func (r *ToolRegistry) pivService() (service.PIVService, error) {
	if r.service == nil {
		return nil, api.NewServiceUnavailableError("piv")
	}
	pivSvc := r.service.PIV()
	if pivSvc == nil {
		return nil, api.NewServiceUnavailableError("piv")
	}
	return pivSvc, nil
}

// fido2Service resolves the service-layer FIDO2 ceremony composition service
// (Security().Auth().FIDO2() server half). It fails closed with a typed
// error when the service facade is not wired.
func (r *ToolRegistry) fido2Service() (service.FIDO2Service, error) {
	if r.service == nil {
		return nil, api.NewServiceUnavailableError("fido2")
	}
	fido2Svc := r.service.FIDO2()
	if fido2Svc == nil {
		return nil, api.NewServiceUnavailableError("fido2")
	}
	return fido2Svc, nil
}

// initXKMSHandlers initializes the handler map for the given ToolRegistry.
// Returns a map-based dispatch table for O(1) tool name lookup.
func (r *ToolRegistry) initXKMSHandlers() map[string]XKMSToolHandler {
	return map[string]XKMSToolHandler{
		// Core key management
		"xkms.listBackends":  r.handleXKMSListBackends,
		"xkms.generateKey":   r.handleXKMSGenerateKey,
		"xkms.getKey":        r.handleXKMSGetKey,
		"xkms.deleteKey":     r.handleXKMSDeleteKey,
		"xkms.listKeys":      r.handleXKMSListKeys,
		"xkms.rotateKey":     r.handleXKMSRotateKey,
		"xkms.sign":          r.handleXKMSSign,
		"xkms.verify":        r.handleXKMSVerify,
		"xkms.encrypt":       r.handleXKMSEncrypt,
		"xkms.decrypt":       r.handleXKMSDecrypt,
		"xkms.saveCert":      r.handleXKMSSaveCert,
		"xkms.getCert":       r.handleXKMSGetCert,
		"xkms.deleteCert":    r.handleXKMSDeleteCert,
		"xkms.listCerts":     r.handleXKMSListCerts,
		"xkms.certExists":    r.handleXKMSCertExists,
		"xkms.saveCertChain": r.handleXKMSSaveCertChain,
		"xkms.getCertChain":  r.handleXKMSGetCertChain,
		"xkms.seal":          r.handleXKMSSeal,
		"xkms.unseal":        r.handleXKMSUnseal,
		"xkms.canSeal":       r.handleXKMSCanSeal,

		// PIV operations
		"xkms.piv.listSlots":   r.handleXKMSPIVListSlots,
		"xkms.piv.getCert":     r.handleXKMSPIVGetCert,
		"xkms.piv.storeCert":   r.handleXKMSPIVStoreCert,
		"xkms.piv.deleteCert":  r.handleXKMSPIVDeleteCert,
		"xkms.piv.generateKey": r.handleXKMSPIVGenerateKey,
		"xkms.piv.importCert":  r.handleXKMSPIVImportCert,
		"xkms.piv.exportCert":  r.handleXKMSPIVExportCert,
		"xkms.piv.generateCSR": r.handleXKMSPIVGenerateCSR,

		// FIDO2 / WebAuthn ceremony operations (tenant-scoped)
		"xkms.fido2.beginRegistration":    r.handleXKMSFIDO2BeginRegistration,
		"xkms.fido2.finishRegistration":   r.handleXKMSFIDO2FinishRegistration,
		"xkms.fido2.beginAddCredential":   r.handleXKMSFIDO2BeginAddCredential,
		"xkms.fido2.beginAuthentication":  r.handleXKMSFIDO2BeginAuthentication,
		"xkms.fido2.finishAuthentication": r.handleXKMSFIDO2FinishAuthentication,

		// CA operations
		"xkms.ca.getBundle":   r.handleTrustedCAGetBundle,
		"xkms.ca.getCert":     r.handleTrustedCAGetCert,
		"xkms.ca.signCSR":     r.handleTrustedCASignCSR,
		"xkms.ca.issueCert":   r.handleTrustedCAIssueCert,
		"xkms.ca.revokeCert":  r.handleTrustedCARevokeCert,
		"xkms.ca.generateCRL": r.handleTrustedCAGenerateCRL,
		"xkms.ca.isRevoked":   r.handleTrustedCAIsRevoked,
		// go-xkms TCGCAService (#1330), tools_xkms_tcg.go.
		"xkms.ca.tcg.issueEKCert": r.handleTCGCAIssueEKCert,
		"xkms.ca.tcg.issueAKCert": r.handleTCGCAIssueAKCert,
		"xkms.ca.tcg.signCSR":     r.handleTCGCASignCSR,
		"xkms.ca.tcg.enroll":      r.handleTCGCAEnroll,

		// PIN operations
		"xkms.pin.setSO":         r.handleXKMSPINSetSO,
		"xkms.pin.setUser":       r.handleXKMSPINSetUser,
		"xkms.pin.changeSO":      r.handleXKMSPINChangeSO,
		"xkms.pin.changeUser":    r.handleXKMSPINChangeUser,
		"xkms.pin.verifySO":      r.handleXKMSPINVerifySO,
		"xkms.pin.verifyUser":    r.handleXKMSPINVerifyUser,
		"xkms.pin.lockoutStatus": r.handleXKMSPINLockoutStatus,
		"xkms.pin.resetLockout":  r.handleXKMSPINResetLockout,
	}
}

// isXKMSTool returns true if the tool name is an xkms-compatible tool.
func isXKMSTool(name string) bool {
	return strings.HasPrefix(name, xkmsToolPrefix)
}

// xkmsHandlerTable returns this registry's xkms dispatch table, building
// it once per registry. It is safe for concurrent use.
func (r *ToolRegistry) xkmsHandlerTable() map[string]XKMSToolHandler {
	r.xkmsHandlersOnce.Do(func() { r.xkmsHandlers = r.initXKMSHandlers() })
	return r.xkmsHandlers
}

// executeXKMSTool dispatches an xkms tool call to the appropriate handler.
func (r *ToolRegistry) executeXKMSTool(ctx context.Context, name string, args map[string]interface{}) (interface{}, error) {
	handler, ok := r.xkmsHandlerTable()[name]
	if !ok {
		return nil, api.NewUnknownToolError(name)
	}

	return handler(ctx, args)
}

// registerXKMSTools registers all xkms-compatible MCP tool definitions.
func (r *ToolRegistry) registerXKMSTools() {
	r.registerXKMSCoreTools()
	r.registerXKMSPIVTools()
	r.registerTrustedCATools()
	r.registerTCGCATools()
	r.registerXKMSPINTools()
}

// registerXKMSCoreTools registers the core xkms key management tool definitions.
func (r *ToolRegistry) registerXKMSCoreTools() {
	r.addTool(ToolDefinition{
		Name:        "xkms.listBackends",
		Description: "List available cryptographic backends",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.generateKey",
		Description: "Generate a new cryptographic key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":     map[string]interface{}{"type": "string", "description": "Unique key identifier"},
				"backend":    map[string]interface{}{"type": "string", "description": "Backend to use (e.g., software, pkcs11, tpm2)"},
				"key_type":   map[string]interface{}{"type": "string", "description": "Key type (rsa, ecdsa, ed25519, symmetric)"},
				"key_size":   map[string]interface{}{"type": "integer", "description": "Key size in bits (for RSA)"},
				"curve":      map[string]interface{}{"type": "string", "description": "Elliptic curve (P-256, P-384, P-521)"},
				"algorithm":  map[string]interface{}{"type": "string", "description": "Algorithm specification"},
				"exportable": map[string]interface{}{"type": "boolean", "description": "Whether the key can be exported"},
			},
			"required": []string{"key_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.getKey",
		Description: "Retrieve a key by its identifier",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier"},
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the key"},
			},
			"required": []string{"key_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.deleteKey",
		Description: "Delete a cryptographic key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier"},
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the key"},
			},
			"required": []string{"key_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.listKeys",
		Description: "List all keys, optionally filtered by backend",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Filter keys by backend"},
			},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.rotateKey",
		Description: "Rotate (replace) an existing key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier to rotate"},
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the key"},
			},
			"required": []string{"key_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.sign",
		Description: "Sign data using a cryptographic key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier for signing"},
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the key"},
				"data":    map[string]interface{}{"type": "string", "description": "Base64-encoded data to sign"},
				"hash":    map[string]interface{}{"type": "string", "description": "Hash algorithm (SHA-256, SHA-384, SHA-512)"},
			},
			"required": []string{"key_id", "data"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.verify",
		Description: "Verify a signature against data",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":    map[string]interface{}{"type": "string", "description": "Key identifier for verification"},
				"backend":   map[string]interface{}{"type": "string", "description": "Backend containing the key"},
				"data":      map[string]interface{}{"type": "string", "description": "Base64-encoded original data"},
				"signature": map[string]interface{}{"type": "string", "description": "Base64-encoded signature to verify"},
				"hash":      map[string]interface{}{"type": "string", "description": "Hash algorithm used for signing"},
			},
			"required": []string{"key_id", "data", "signature"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.encrypt",
		Description: "Encrypt data using a symmetric key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":          map[string]interface{}{"type": "string", "description": "Key identifier for encryption"},
				"backend":         map[string]interface{}{"type": "string", "description": "Backend containing the key"},
				"plaintext":       map[string]interface{}{"type": "string", "description": "Base64-encoded plaintext to encrypt"},
				"additional_data": map[string]interface{}{"type": "string", "description": "Base64-encoded additional authenticated data"},
				"aad":             map[string]interface{}{"type": "string", "description": "Base64-encoded additional authenticated data (alias for additional_data)"},
			},
			"required": []string{"key_id", "plaintext"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.decrypt",
		Description: "Decrypt data using a symmetric key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":          map[string]interface{}{"type": "string", "description": "Key identifier for decryption"},
				"backend":         map[string]interface{}{"type": "string", "description": "Backend containing the key"},
				"ciphertext":      map[string]interface{}{"type": "string", "description": "Base64-encoded ciphertext"},
				"nonce":           map[string]interface{}{"type": "string", "description": "Base64-encoded nonce/IV"},
				"tag":             map[string]interface{}{"type": "string", "description": "Base64-encoded authentication tag"},
				"additional_data": map[string]interface{}{"type": "string", "description": "Base64-encoded additional authenticated data"},
				"aad":             map[string]interface{}{"type": "string", "description": "Base64-encoded additional authenticated data (alias for additional_data)"},
			},
			"required": []string{"key_id", "ciphertext"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.saveCert",
		Description: "Save a certificate for a key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":   map[string]interface{}{"type": "string", "description": "Key identifier to associate the certificate with"},
				"backend":  map[string]interface{}{"type": "string", "description": "Backend to store the certificate"},
				"cert_pem": map[string]interface{}{"type": "string", "description": "PEM-encoded certificate"},
			},
			"required": []string{"key_id", "cert_pem"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.getCert",
		Description: "Retrieve a certificate by key identifier",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier"},
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the certificate"},
			},
			"required": []string{"key_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.deleteCert",
		Description: "Delete a certificate by key identifier",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier"},
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the certificate"},
			},
			"required": []string{"key_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.listCerts",
		Description: "List all certificate identifiers",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Filter certificates by backend"},
			},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.certExists",
		Description: "Check if a certificate exists for a key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier"},
				"backend": map[string]interface{}{"type": "string", "description": "Backend to check"},
			},
			"required": []string{"key_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.saveCertChain",
		Description: "Save a certificate chain for a key",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":     map[string]interface{}{"type": "string", "description": "Key identifier"},
				"backend":    map[string]interface{}{"type": "string", "description": "Backend to store the chain"},
				"chain_pems": map[string]interface{}{"type": "array", "description": "PEM-encoded certificates in chain order", "items": map[string]interface{}{"type": "string"}},
			},
			"required": []string{"key_id", "chain_pems"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.getCertChain",
		Description: "Retrieve a certificate chain by key identifier",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier"},
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the chain"},
			},
			"required": []string{"key_id"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.seal",
		Description: "Seal (encrypt and protect) data using a backend's sealing mechanism",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Backend to use for sealing"},
				"key_id":  map[string]interface{}{"type": "string", "description": "Key identifier for sealing"},
				"data":    map[string]interface{}{"type": "string", "description": "Base64-encoded data to seal"},
				"aad":     map[string]interface{}{"type": "string", "description": "Base64-encoded additional authenticated data"},
			},
			"required": []string{"data"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.unseal",
		Description: "Unseal (decrypt and verify) previously sealed data",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend":    map[string]interface{}{"type": "string", "description": "Backend used for sealing"},
				"key_id":     map[string]interface{}{"type": "string", "description": "Key identifier used for sealing"},
				"ciphertext": map[string]interface{}{"type": "string", "description": "Base64-encoded sealed ciphertext"},
				"nonce":      map[string]interface{}{"type": "string", "description": "Base64-encoded nonce/IV"},
				"tag":        map[string]interface{}{"type": "string", "description": "Base64-encoded authentication tag"},
				"aad":        map[string]interface{}{"type": "string", "description": "Base64-encoded additional authenticated data"},
			},
			"required": []string{"ciphertext"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.canSeal",
		Description: "Check if a backend supports sealing operations",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Backend to check"},
			},
		},
	})
}

// registerXKMSPIVTools registers PIV tool definitions.
func (r *ToolRegistry) registerXKMSPIVTools() {
	r.addTool(ToolDefinition{
		Name:        "xkms.piv.listSlots",
		Description: "List PIV slots and their status",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing PIV slots"},
			},
			"required": []string{"backend"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.piv.getCert",
		Description: "Get certificate from a PIV slot",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the PIV slot"},
				"slot":    map[string]interface{}{"type": "string", "description": "PIV slot identifier (e.g., 9a, 9c, 9d, 9e)"},
				"format":  map[string]interface{}{"type": "string", "description": "Certificate format: pem or der"},
			},
			"required": []string{"backend", "slot"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.piv.storeCert",
		Description: "Store a certificate in a PIV slot",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend":     map[string]interface{}{"type": "string", "description": "Backend containing the PIV slot"},
				"slot":        map[string]interface{}{"type": "string", "description": "PIV slot identifier"},
				"certificate": map[string]interface{}{"type": "string", "description": "Base64-encoded certificate data"},
				"format":      map[string]interface{}{"type": "string", "description": "Certificate format: pem or der"},
			},
			"required": []string{"backend", "slot", "certificate", "format"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.piv.deleteCert",
		Description: "Delete a certificate from a PIV slot",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the PIV slot"},
				"slot":    map[string]interface{}{"type": "string", "description": "PIV slot identifier"},
			},
			"required": []string{"backend", "slot"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.piv.generateKey",
		Description: "Generate a key pair in a PIV slot with a self-signed certificate",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend":   map[string]interface{}{"type": "string", "description": "Backend containing the PIV slot"},
				"slot":      map[string]interface{}{"type": "string", "description": "PIV slot identifier"},
				"algorithm": map[string]interface{}{"type": "string", "description": "Key algorithm (rsa2048, rsa4096, ecdsap256, ecdsap384, ed25519)"},
				"subject":   map[string]interface{}{"type": "string", "description": "Certificate subject common name"},
			},
			"required": []string{"backend", "slot"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.piv.generateCSR",
		Description: "Generate a certificate signing request for a PIV slot",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the PIV slot"},
				"slot":    map[string]interface{}{"type": "string", "description": "PIV slot identifier"},
				"subject": map[string]interface{}{"type": "string", "description": "CSR subject common name"},
			},
			"required": []string{"backend", "slot"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.piv.importCert",
		Description: "Import a certificate into a PIV slot",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend":     map[string]interface{}{"type": "string", "description": "Backend containing the PIV slot"},
				"slot":        map[string]interface{}{"type": "string", "description": "PIV slot identifier"},
				"certificate": map[string]interface{}{"type": "string", "description": "Base64-encoded certificate data"},
				"format":      map[string]interface{}{"type": "string", "description": "Certificate format: pem or der"},
			},
			"required": []string{"backend", "slot", "certificate", "format"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.piv.exportCert",
		Description: "Export the certificate from a PIV slot",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"backend": map[string]interface{}{"type": "string", "description": "Backend containing the PIV slot"},
				"slot":    map[string]interface{}{"type": "string", "description": "PIV slot identifier"},
				"format":  map[string]interface{}{"type": "string", "description": "Certificate format: pem or der"},
			},
			"required": []string{"backend", "slot"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.fido2.beginRegistration",
		Description: "Begin a WebAuthn registration ceremony for the tenant's relying party",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id":    map[string]interface{}{"type": "string", "description": "Tenant scope; defaults to the authenticated tenant"},
				"email":        map[string]interface{}{"type": "string", "description": "Email (the login key) to register the credential for"},
				"display_name": map[string]interface{}{"type": "string", "description": "Human-readable display name"},
			},
			"required": []string{"email"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.fido2.finishRegistration",
		Description: "Finish a WebAuthn registration ceremony",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id":        map[string]interface{}{"type": "string", "description": "Tenant scope; defaults to the authenticated tenant"},
				"session_id":       map[string]interface{}{"type": "string", "description": "Session ID returned by beginRegistration"},
				"attestation_json": map[string]interface{}{"type": "string", "description": "WebAuthn PublicKeyCredential attestation JSON from the authenticator"},
			},
			"required": []string{"session_id", "attestation_json"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.fido2.beginAddCredential",
		Description: "Begin a WebAuthn ceremony that adds a passkey to the authenticated caller's own account; finish it with finishRegistration",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.fido2.beginAuthentication",
		Description: "Begin a WebAuthn authentication ceremony",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id": map[string]interface{}{"type": "string", "description": "Tenant scope; defaults to the authenticated tenant"},
				"email":     map[string]interface{}{"type": "string", "description": "Email (the login key) whose registered credentials are challenged"},
			},
			"required": []string{"email"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.fido2.finishAuthentication",
		Description: "Finish a WebAuthn authentication ceremony and mint the relying party token",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"tenant_id":      map[string]interface{}{"type": "string", "description": "Tenant scope; defaults to the authenticated tenant"},
				"session_id":     map[string]interface{}{"type": "string", "description": "Session ID returned by beginAuthentication"},
				"email":          map[string]interface{}{"type": "string", "description": "Email (the login key) whose credentials are being asserted"},
				"assertion_json": map[string]interface{}{"type": "string", "description": "WebAuthn PublicKeyCredential assertion JSON from the authenticator"},
			},
			"required": []string{"session_id", "email", "assertion_json"},
		},
	})
}

// registerTrustedCATools registers CA (Certificate Authority) tool definitions.
func (r *ToolRegistry) registerTrustedCATools() {
	r.addTool(ToolDefinition{
		Name:        "xkms.ca.getBundle",
		Description: "Get the CA certificate bundle",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"store_type": map[string]interface{}{"type": "string", "description": "Filter by store type (software, tpm2, pkcs11); the embedded CA serves one bundle and refuses any filter as invalid input"},
				"algorithm":  map[string]interface{}{"type": "string", "description": "Filter by algorithm (RSA, ECDSA, Ed25519); the embedded CA serves one bundle and refuses any filter as invalid input"},
			},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.ca.getCert",
		Description: "Get the CA certificate",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"identity": map[string]interface{}{"type": "string", "description": "CA identity: the subject common name of a certificate in the CA chain; empty for the signing CA. An unknown identity is not found"},
			},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.ca.signCSR",
		Description: "Sign a certificate signing request",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"csr_pem":       map[string]interface{}{"type": "string", "description": "PEM-encoded PKCS#10 CSR"},
				"profile":       map[string]interface{}{"type": "string", "description": "Certificate profile (server, client, idevid)"},
				"validity_days": map[string]interface{}{"type": "integer", "description": "Override default validity in days"},
<<<<<<< HEAD
				"tenant_id":     map[string]interface{}{"type": "string", "description": "Tenant to scope the operation to"},
				// Attestation proof (go-xkms SignCSRRequest): the CA verifies
				// it or refuses the request; it is never ignored.
				"attestation_format": map[string]interface{}{"type": "string", "description": "Attestation format (tpm2, yubikey-piv)"},
				"attestation_chain":  map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Base64 DER attestation certificate chain"},
				"attestation_data":   map[string]interface{}{"type": "string", "description": "Base64 attestation evidence"},
				"attestation_sig":    map[string]interface{}{"type": "string", "description": "Base64 signature over the attestation data"},
				"attestation_nonce":  map[string]interface{}{"type": "string", "description": "Base64 freshness nonce"},
=======
				"tenant_id":     map[string]interface{}{"type": "string", "description": "Tenant scope; defaults to the authenticated tenant"},
>>>>>>> origin/main
			},
			"required": []string{"csr_pem"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.ca.issueCert",
		Description: "Issue a new certificate",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"profile":       map[string]interface{}{"type": "string", "description": "Certificate profile (server, client, idevid)"},
				"common_name":   map[string]interface{}{"type": "string", "description": "Certificate common name"},
				"organization":  map[string]interface{}{"type": "string", "description": "Organization name"},
				"sans":          map[string]interface{}{"type": "array", "description": "Subject alternative names", "items": map[string]interface{}{"type": "string"}},
				"validity_days": map[string]interface{}{"type": "integer", "description": "Validity period in days"},
				"algorithm":     map[string]interface{}{"type": "string", "description": "Key algorithm: ecdsa-p256, ecdsa-p384, rsa-2048, rsa-3072, rsa-4096 or ed25519 (aliases such as rsa2048 are accepted; empty means ecdsa-p256)"},
				"tenant_id":     map[string]interface{}{"type": "string", "description": "Tenant scope; defaults to the authenticated tenant"},
			},
			"required": []string{"profile", "common_name"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.ca.revokeCert",
		Description: "Revoke a certificate by serial number",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"serial_number": map[string]interface{}{"type": "string", "description": "Certificate serial number"},
				"reason":        map[string]interface{}{"type": "integer", "description": "RFC 5280 revocation reason code"},
			},
			"required": []string{"serial_number"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.ca.generateCRL",
		Description: "Generate a certificate revocation list",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.ca.isRevoked",
		Description: "Check if a certificate is revoked",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"serial_number": map[string]interface{}{"type": "string", "description": "Certificate serial number to check"},
			},
			"required": []string{"serial_number"},
		},
	})
}

// registerXKMSPINTools registers PIN management tool definitions.
func (r *ToolRegistry) registerXKMSPINTools() {
	r.addTool(ToolDefinition{
		Name:        "xkms.pin.setSO",
		Description: "Set the Security Officer PIN",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"current_so_pin": map[string]interface{}{"type": "string", "description": "Current SO PIN (empty if not yet set)"},
				"new_so_pin":     map[string]interface{}{"type": "string", "description": "New SO PIN to set"},
			},
			"required": []string{"new_so_pin"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.pin.setUser",
		Description: "Set the user PIN using the SO PIN",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"so_pin":       map[string]interface{}{"type": "string", "description": "Security Officer PIN"},
				"new_user_pin": map[string]interface{}{"type": "string", "description": "New user PIN to set"},
			},
			"required": []string{"so_pin", "new_user_pin"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.pin.changeSO",
		Description: "Change the Security Officer PIN",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"current_so_pin": map[string]interface{}{"type": "string", "description": "Current SO PIN"},
				"new_so_pin":     map[string]interface{}{"type": "string", "description": "New SO PIN"},
			},
			"required": []string{"current_so_pin", "new_so_pin"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.pin.changeUser",
		Description: "Change the user PIN",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"current_user_pin": map[string]interface{}{"type": "string", "description": "Current user PIN"},
				"new_user_pin":     map[string]interface{}{"type": "string", "description": "New user PIN"},
			},
			"required": []string{"current_user_pin", "new_user_pin"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.pin.verifySO",
		Description: "Verify the Security Officer PIN",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"so_pin": map[string]interface{}{"type": "string", "description": "SO PIN to verify"},
			},
			"required": []string{"so_pin"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.pin.verifyUser",
		Description: "Verify the user PIN",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"user_pin": map[string]interface{}{"type": "string", "description": "User PIN to verify"},
			},
			"required": []string{"user_pin"},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.pin.lockoutStatus",
		Description: "Get the current PIN lockout status",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	})

	r.addTool(ToolDefinition{
		Name:        "xkms.pin.resetLockout",
		Description: "Reset PIN lockout using the SO PIN",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"so_pin": map[string]interface{}{"type": "string", "description": "Security Officer PIN for authorization"},
			},
			"required": []string{"so_pin"},
		},
	})
}

// =============================================================================
// Core XKMS Tool Handlers
// =============================================================================

// xkmsKeyAttrsFromArgs creates KeyAttributes from MCP arguments, injecting
// the tenant ID from the auth context for multi-tenant isolation.
func xkmsKeyAttrsFromArgs(ctx context.Context, args map[string]interface{}) *xkmssdk.KeyAttributes {
	attrs := &xkmssdk.KeyAttributes{
		CN:         getString(args, "key_id"),
		Exportable: getBool(args, "exportable"),
	}

	if backend := getString(args, "backend"); backend != "" {
		attrs.StoreType = xkmssdk.ParseStoreType(backend)
	}

	// Inject tenant ID from auth context for multi-tenant isolation
	if tenantID, ok := tenantctx.Lookup(ctx); ok {
		attrs.TenantID = tenantID
	}

	return attrs
}

// parseHashAlgorithm converts a hash algorithm string to crypto.Hash.
func parseHashAlgorithm(hashStr string) crypto.Hash {
	hashMap := map[string]crypto.Hash{
		"sha-256": crypto.SHA256,
		"sha-384": crypto.SHA384,
		"sha-512": crypto.SHA512,
		"sha256":  crypto.SHA256,
		"sha384":  crypto.SHA384,
		"sha512":  crypto.SHA512,
	}

	if h, ok := hashMap[strings.ToLower(hashStr)]; ok {
		return h
	}
	return crypto.SHA256
}

// decodeBase64Arg extracts and decodes a base64-encoded argument.
// Returns nil if the argument is missing or empty.
// Returns a Base64DecodeError if decoding fails.
func decodeBase64Arg(args map[string]interface{}, key string) ([]byte, error) {
	s := getString(args, key)
	if s == "" {
		return nil, nil
	}
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, &Base64DecodeError{Field: key, Cause: err}
	}
	return data, nil
}

// decodeAADArg extracts and decodes the additional authenticated data argument.
// Accepts both "additional_data" (canonical) and "aad" (shorthand alias) keys,
// consistent with the seal/unseal handlers that use "aad".
func decodeAADArg(args map[string]interface{}) ([]byte, error) {
	aad, err := decodeBase64Arg(args, "additional_data")
	if err != nil {
		return nil, err
	}
	if aad != nil {
		return aad, nil
	}
	return decodeBase64Arg(args, "aad")
}

// handleXKMSListBackends returns the list of available cryptographic backends.
func (r *ToolRegistry) handleXKMSListBackends(_ context.Context, _ map[string]interface{}) (interface{}, error) {
	backends := xkmssdk.ServiceBackends()
	if backends == nil {
		backends = []string{}
	}
	return marshalResult(map[string]interface{}{
		"backends": backends,
	})
}

// handleXKMSGenerateKey generates a new cryptographic key via xkms.
func (r *ToolRegistry) handleXKMSGenerateKey(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	attrs := xkmsKeyAttrsFromArgs(ctx, args)

	// Determine key algorithm from key_type and algorithm fields
	keyType := strings.ToLower(getString(args, "key_type"))
	algorithm := strings.ToLower(getString(args, "algorithm"))

	switch {
	case keyType == "rsa" || algorithm == "rsa":
		attrs.KeyAlgorithm = x509.RSA
		attrs.KeyType = xkmssdk.KeyTypeSigning
		keySize := getInt(args, "key_size")
		if keySize == 0 {
			keySize = 2048
		}
		attrs.RSAAttributes = &xkmssdk.RSAAttributes{KeySize: keySize}

	case keyType == "ecdsa" || algorithm == "ecdsa":
		attrs.KeyAlgorithm = x509.ECDSA
		attrs.KeyType = xkmssdk.KeyTypeSigning
		curve := getString(args, "curve")
		if curve == "" {
			curve = "P-256"
		}
		parsedCurve, err := xkmssdk.ParseCurve(curve)
		if err != nil {
			return nil, &XKMSInvalidCurveError{Curve: curve}
		}
		attrs.ECCAttributes = &xkmssdk.ECCAttributes{Curve: parsedCurve}

	case keyType == "ed25519" || algorithm == "ed25519":
		attrs.KeyAlgorithm = x509.Ed25519
		attrs.KeyType = xkmssdk.KeyTypeSigning

	default:
		// Default to ECDSA P-256
		attrs.KeyAlgorithm = x509.ECDSA
		attrs.KeyType = xkmssdk.KeyTypeSigning
		defaultCurve, _ := xkmssdk.ParseCurve("P-256")
		attrs.ECCAttributes = &xkmssdk.ECCAttributes{Curve: defaultCurve}
	}

	// Use the specified backend or default
	backendName := getString(args, "backend")
	var privKey crypto.PrivateKey
	var err error

	if backendName != "" {
		privKey, err = xkmssdk.ServiceGenerateKeyWithBackend(ctx, backendName, attrs)
	} else {
		privKey, err = xkmssdk.ServiceGenerateKey(ctx, attrs)
	}
	if err != nil {
		return nil, &XKMSOperationError{Operation: "generateKey", Cause: err}
	}

	// Extract public key PEM if available
	publicKeyPEM := extractPublicKeyPEM(privKey)

	return marshalResult(map[string]interface{}{
		"key_id":         keyID,
		"public_key_pem": publicKeyPEM,
	})
}

// handleXKMSGetKey retrieves key metadata by key identifier.
func (r *ToolRegistry) handleXKMSGetKey(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	attrs := xkmsKeyAttrsFromArgs(ctx, args)

	privKey, err := xkmssdk.ServiceKey(ctx, attrs)
	if err != nil {
		return nil, &XKMSOperationError{Operation: "getKey", Cause: err}
	}

	publicKeyPEM := extractPublicKeyPEM(privKey)
	backend := getString(args, "backend")

	return marshalResult(map[string]interface{}{
		"key_id":         keyID,
		"public_key_pem": publicKeyPEM,
		"backend":        backend,
	})
}

// handleXKMSDeleteKey deletes a key by its identifier.
func (r *ToolRegistry) handleXKMSDeleteKey(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	attrs := xkmsKeyAttrsFromArgs(ctx, args)

	if err := xkmssdk.ServiceDeleteKey(ctx, attrs); err != nil {
		return nil, &XKMSOperationError{Operation: "deleteKey", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"success": true,
		"message": "key deleted",
	})
}

// handleXKMSListKeys lists all keys, optionally filtered by backend.
func (r *ToolRegistry) handleXKMSListKeys(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	backend := getString(args, "backend")

	var keys []*xkmssdk.KeyAttributes
	var err error

	if backend != "" {
		keys, err = xkmssdk.ServiceListKeys(ctx, backend)
	} else {
		keys, err = xkmssdk.ServiceListKeys(ctx)
	}
	if err != nil {
		return nil, &XKMSOperationError{Operation: "listKeys", Cause: err}
	}

	keyInfos := make([]map[string]interface{}, 0, len(keys))
	for _, k := range keys {
		keyInfos = append(keyInfos, map[string]interface{}{
			"cn": k.CN,
		})
	}

	return marshalResult(map[string]interface{}{
		"keys": keyInfos,
	})
}

// handleXKMSRotateKey rotates an existing key.
func (r *ToolRegistry) handleXKMSRotateKey(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	// Build the kid string for xkmssdk.ServiceRotateKey
	kid := keyID
	if backend := getString(args, "backend"); backend != "" {
		kid = backend + ":::" + keyID
	}
	// Platform OIDC signing keys rotate only through their signing key
	// manager, which serialises rotations across the nodes sharing them.
	delegate, err := dbxkms.HostedRotationDelegate(kid)
	if err != nil {
		return nil, err
	}
	var privKey crypto.PrivateKey
	if delegate != nil {
		// The delegate's errors are typed (a busy or fenced rotation lease,
		// a tenant with no dedicated key) and reach the caller as they are.
		if privKey, err = delegate(ctx, kid); err != nil {
			return nil, err
		}
	} else {
		privKey, err = xkmssdk.ServiceRotateKey(ctx, kid)
	}
	if err != nil {
		return nil, &XKMSOperationError{Operation: "rotateKey", Cause: err}
	}

	publicKeyPEM := extractPublicKeyPEM(privKey)

	return marshalResult(map[string]interface{}{
		"key_id":         keyID,
		"public_key_pem": publicKeyPEM,
	})
}

// handleXKMSSign signs data using a cryptographic key.
func (r *ToolRegistry) handleXKMSSign(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	data, err := decodeBase64Arg(args, "data")
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, api.NewRequiredFieldError("data")
	}

	hashStr := getString(args, "hash")
	hashAlg := parseHashAlgorithm(hashStr)

	// Build the kid string
	kid := keyID
	if backend := getString(args, "backend"); backend != "" {
		kid = backend + ":::" + keyID
	}

	signature, err := xkmssdk.ServiceSign(ctx, kid, data, &xkmssdk.SignOptions{Hash: hashAlg})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "sign", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"signature": base64.StdEncoding.EncodeToString(signature),
	})
}

// handleXKMSVerify verifies a signature against data.
func (r *ToolRegistry) handleXKMSVerify(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	data, err := decodeBase64Arg(args, "data")
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, api.NewRequiredFieldError("data")
	}

	signature, err := decodeBase64Arg(args, "signature")
	if err != nil {
		return nil, err
	}
	if signature == nil {
		return nil, api.NewRequiredFieldError("signature")
	}

	hashStr := getString(args, "hash")
	hashAlg := parseHashAlgorithm(hashStr)

	// Build the kid string
	kid := keyID
	if backend := getString(args, "backend"); backend != "" {
		kid = backend + ":::" + keyID
	}

	verifyErr := xkmssdk.ServiceVerify(ctx, kid, data, signature, &xkmssdk.VerifyOpts{Hash: hashAlg})

	return marshalResult(map[string]interface{}{
		"valid": verifyErr == nil,
	})
}

// handleXKMSEncrypt encrypts data using a symmetric key.
func (r *ToolRegistry) handleXKMSEncrypt(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	plaintext, err := decodeBase64Arg(args, "plaintext")
	if err != nil {
		return nil, err
	}
	if plaintext == nil {
		return nil, api.NewRequiredFieldError("plaintext")
	}

	aad, err := decodeAADArg(args)
	if err != nil {
		return nil, err
	}

	// Build the kid string
	kid := keyID
	if backend := getString(args, "backend"); backend != "" {
		kid = backend + ":::" + keyID
	}

	opts := &xkmssdk.EncryptOptions{
		AdditionalData: aad,
	}

	encrypted, err := xkmssdk.ServiceEncrypt(ctx, kid, plaintext, opts)
	if err != nil {
		return nil, &XKMSOperationError{Operation: "encrypt", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"ciphertext": base64.StdEncoding.EncodeToString(encrypted.Ciphertext),
		"nonce":      base64.StdEncoding.EncodeToString(encrypted.Nonce),
		"tag":        base64.StdEncoding.EncodeToString(encrypted.Tag),
	})
}

// handleXKMSDecrypt decrypts data using a symmetric key.
func (r *ToolRegistry) handleXKMSDecrypt(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	ciphertext, err := decodeBase64Arg(args, "ciphertext")
	if err != nil {
		return nil, err
	}
	if ciphertext == nil {
		return nil, api.NewRequiredFieldError("ciphertext")
	}

	nonce, err := decodeBase64Arg(args, "nonce")
	if err != nil {
		return nil, err
	}

	tag, err := decodeBase64Arg(args, "tag")
	if err != nil {
		return nil, err
	}

	aad, err := decodeAADArg(args)
	if err != nil {
		return nil, err
	}

	// Build the kid string
	kid := keyID
	if backend := getString(args, "backend"); backend != "" {
		kid = backend + ":::" + keyID
	}

	opts := &xkmssdk.DecryptOptions{
		AdditionalData: aad,
	}

	encrypted := &xkmssdk.EncryptedData{
		Ciphertext: ciphertext,
		Nonce:      nonce,
		Tag:        tag,
	}

	plaintext, err := xkmssdk.ServiceDecrypt(ctx, kid, encrypted, opts)
	if err != nil {
		return nil, &XKMSOperationError{Operation: "decrypt", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"plaintext": base64.StdEncoding.EncodeToString(plaintext),
	})
}

// handleXKMSSaveCert saves a certificate by key identifier.
func (r *ToolRegistry) handleXKMSSaveCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	certPEM := getString(args, "cert_pem")
	if certPEM == "" {
		return nil, api.NewRequiredFieldError("cert_pem")
	}

	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return nil, &XKMSInvalidPEMError{Field: "cert_pem"}
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, &XKMSCertificateParseError{Cause: err}
	}

	if err := service.RequireSystemKeyStoreWriter(ctx, "saveCert"); err != nil {
		return nil, &XKMSOperationError{Operation: "saveCert", Cause: err}
	}
	if err := xkmssdk.ServiceSaveCertificateByID(ctx, keyID, cert); err != nil {
		return nil, &XKMSOperationError{Operation: "saveCert", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"success": true,
	})
}

// handleXKMSGetCert retrieves a certificate by key identifier.
func (r *ToolRegistry) handleXKMSGetCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	cert, err := r.xkmsCertificateForCaller(ctx, keyID)
	if err != nil {
		return nil, &XKMSOperationError{Operation: "getCert", Cause: err}
	}

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: cert.Raw,
	})

	return marshalResult(map[string]interface{}{
		"key_id":   keyID,
		"cert_pem": string(certPEM),
	})
}

// handleXKMSDeleteCert deletes a certificate by key identifier.
func (r *ToolRegistry) handleXKMSDeleteCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	if _, err := r.xkmsCertificateForCaller(ctx, keyID); err != nil {
		return nil, &XKMSOperationError{Operation: "deleteCert", Cause: err}
	}

	if err := xkmssdk.ServiceDeleteCertificateByID(ctx, keyID); err != nil {
		return nil, &XKMSOperationError{Operation: "deleteCert", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"success": true,
	})
}

// handleXKMSListCerts lists all certificate identifiers.
func (r *ToolRegistry) handleXKMSListCerts(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	backend := getString(args, "backend")

	var certs []string
	var err error

	if backend != "" {
		certs, err = xkmssdk.ServiceListCertificates(ctx, backend)
	} else {
		certs, err = xkmssdk.ServiceListCertificates(ctx)
	}
	if err != nil {
		return nil, &XKMSOperationError{Operation: "listCerts", Cause: err}
	}

	if certs == nil {
		certs = []string{}
	}

	return marshalResult(map[string]interface{}{
		"key_ids": certs,
	})
}

// handleXKMSCertExists checks if a certificate exists for a key.
func (r *ToolRegistry) handleXKMSCertExists(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	exists, err := xkmssdk.ServiceCertificateExistsByID(ctx, keyID)
	if err != nil {
		return nil, &XKMSOperationError{Operation: "certExists", Cause: err}
	}
	if exists {
		// A certificate the caller may not reach reads as absent; any other
		// lookup failure is returned, not reported as absence.
		_, err := r.xkmsCertificateForCaller(ctx, keyID)
		var refusal *service.CertificateTenantError
		if errors.As(err, &refusal) {
			exists = false
		} else if err != nil {
			return nil, &XKMSOperationError{Operation: "certExists", Cause: err}
		}
	}

	return marshalResult(map[string]interface{}{
		"exists": exists,
	})
}

// xkmsCertificateForCaller reads the certificate stored under keyID in the
// go-xkms key store and binds the caller to the tenant the CA issued it for
// (service.BindCertificateToCaller), as certificate revoke does. The key store
// records no tenant, so only the system tenant reaches a certificate no CA
// issued for the caller.
func (r *ToolRegistry) xkmsCertificateForCaller(ctx context.Context, keyID string) (*x509.Certificate, error) {
	cert, err := xkmssdk.ServiceCertificateByID(ctx, keyID)
	if err != nil {
		return nil, err
	}
	var certs service.CertificateService
	if r.service != nil {
		certs = r.service.Certificate()
	}
	if err := service.BindCertificateToCaller(ctx, certs, cert); err != nil {
		return nil, err
	}
	return cert, nil
}

// handleXKMSSaveCertChain saves a certificate chain for a key.
func (r *ToolRegistry) handleXKMSSaveCertChain(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	chainPEMs := getStringSlice(args, "chain_pems")
	if len(chainPEMs) == 0 {
		return nil, api.NewRequiredFieldError("chain_pems")
	}

	chain := make([]*x509.Certificate, 0, len(chainPEMs))
	for _, certPEM := range chainPEMs {
		block, _ := pem.Decode([]byte(certPEM))
		if block == nil {
			return nil, &XKMSInvalidPEMError{Field: "chain_pems"}
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, &XKMSCertificateParseError{Cause: err}
		}
		chain = append(chain, cert)
	}

	if err := service.RequireSystemKeyStoreWriter(ctx, "saveCertChain"); err != nil {
		return nil, &XKMSOperationError{Operation: "saveCertChain", Cause: err}
	}
	if err := xkmssdk.ServiceSaveCertificateChainByID(ctx, keyID, chain); err != nil {
		return nil, &XKMSOperationError{Operation: "saveCertChain", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"success": true,
	})
}

// handleXKMSGetCertChain retrieves a certificate chain by key identifier.
func (r *ToolRegistry) handleXKMSGetCertChain(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	keyID := getString(args, "key_id")
	if keyID == "" {
		return nil, api.NewRequiredFieldError("key_id")
	}

	chain, err := xkmssdk.ServiceCertificateChainByID(ctx, keyID)
	if err != nil {
		return nil, &XKMSOperationError{Operation: "getCertChain", Cause: err}
	}

	chainPEMs := make([]string, 0, len(chain))
	for _, cert := range chain {
		certPEM := pem.EncodeToMemory(&pem.Block{
			Type:  "CERTIFICATE",
			Bytes: cert.Raw,
		})
		chainPEMs = append(chainPEMs, string(certPEM))
	}

	return marshalResult(map[string]interface{}{
		"key_id":     keyID,
		"chain_pems": chainPEMs,
	})
}

// handleXKMSSeal seals data using a backend's sealing mechanism.
func (r *ToolRegistry) handleXKMSSeal(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	data, err := decodeBase64Arg(args, "data")
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, api.NewRequiredFieldError("data")
	}

	aad, err := decodeBase64Arg(args, "aad")
	if err != nil {
		return nil, err
	}

	backendName := getString(args, "backend")

	opts := &xkmssdk.SealOptions{
		AAD: aad,
	}

	var sealed *xkmssdk.SealedData
	if backendName != "" {
		sealed, err = xkmssdk.ServiceSealWithBackend(ctx, backendName, data, opts)
	} else {
		sealed, err = xkmssdk.ServiceSeal(ctx, data, opts)
	}
	if err != nil {
		return nil, &XKMSOperationError{Operation: "seal", Cause: err}
	}

	result := map[string]interface{}{
		"backend":    string(sealed.Backend),
		"ciphertext": base64.StdEncoding.EncodeToString(sealed.Ciphertext),
	}
	if len(sealed.Nonce) > 0 {
		result["nonce"] = base64.StdEncoding.EncodeToString(sealed.Nonce)
	}
	if len(sealed.Tag) > 0 {
		result["tag"] = base64.StdEncoding.EncodeToString(sealed.Tag)
	}

	return marshalResult(result)
}

// handleXKMSUnseal unseals previously sealed data.
func (r *ToolRegistry) handleXKMSUnseal(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ciphertext, err := decodeBase64Arg(args, "ciphertext")
	if err != nil {
		return nil, err
	}
	if ciphertext == nil {
		return nil, api.NewRequiredFieldError("ciphertext")
	}

	nonce, err := decodeBase64Arg(args, "nonce")
	if err != nil {
		return nil, err
	}

	tag, err := decodeBase64Arg(args, "tag")
	if err != nil {
		return nil, err
	}

	aad, err := decodeBase64Arg(args, "aad")
	if err != nil {
		return nil, err
	}

	backendName := getString(args, "backend")
	backendType := xkmssdk.BackendType(backendName)

	sealed := &xkmssdk.SealedData{
		Backend:    backendType,
		Ciphertext: ciphertext,
		Nonce:      nonce,
		Tag:        tag,
	}

	opts := &xkmssdk.UnsealOptions{
		AAD: aad,
	}

	var plaintext []byte
	if backendName != "" {
		plaintext, err = xkmssdk.ServiceUnsealWithBackend(ctx, backendName, sealed, opts)
	} else {
		plaintext, err = xkmssdk.ServiceUnseal(ctx, sealed, opts)
	}
	if err != nil {
		return nil, &XKMSOperationError{Operation: "unseal", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"plaintext": base64.StdEncoding.EncodeToString(plaintext),
	})
}

// handleXKMSCanSeal checks if a backend supports sealing operations.
func (r *ToolRegistry) handleXKMSCanSeal(_ context.Context, args map[string]interface{}) (interface{}, error) {
	backend := getString(args, "backend")

	var canSeal bool
	if backend != "" {
		canSeal = xkmssdk.ServiceCanSeal(backend)
	} else {
		canSeal = xkmssdk.ServiceCanSeal()
	}

	return marshalResult(map[string]interface{}{
		"can_seal": canSeal,
	})
}

// =============================================================================
// PIV Tool Handlers
// =============================================================================

// handleXKMSPIVListSlots lists PIV slots and their status.
func (r *ToolRegistry) handleXKMSPIVListSlots(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}
	pivSvc, err := r.pivService()
	if err != nil {
		return nil, err
	}

	backend := getString(args, "backend")
	if backend == "" {
		return nil, api.NewRequiredFieldError("backend")
	}

	resp, err := pivSvc.ListPIVSlots(ctx, &transport.ListPIVSlotsRequest{
		Backend: backend,
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "piv.listSlots", Cause: err}
	}

	return marshalResult(resp)
}

// handleXKMSPIVGetCert retrieves a certificate from a PIV slot.
func (r *ToolRegistry) handleXKMSPIVGetCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}
	pivSvc, err := r.pivService()
	if err != nil {
		return nil, err
	}

	backend := getString(args, "backend")
	if backend == "" {
		return nil, api.NewRequiredFieldError("backend")
	}

	slot := getString(args, "slot")
	if slot == "" {
		return nil, api.NewRequiredFieldError("slot")
	}

	format := getString(args, "format")
	if format == "" {
		format = "pem"
	}

	resp, err := pivSvc.GetPIVCertificate(ctx, &transport.GetPIVCertificateRequest{
		Backend: backend,
		Slot:    slot,
		Format:  format,
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "piv.getCert", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"slot":        resp.Slot,
		"certificate": base64.StdEncoding.EncodeToString(resp.Certificate),
		"format":      resp.Format,
	})
}

// handleXKMSPIVStoreCert stores a certificate in a PIV slot.
func (r *ToolRegistry) handleXKMSPIVStoreCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}
	pivSvc, err := r.pivService()
	if err != nil {
		return nil, err
	}

	backend := getString(args, "backend")
	if backend == "" {
		return nil, api.NewRequiredFieldError("backend")
	}

	slot := getString(args, "slot")
	if slot == "" {
		return nil, api.NewRequiredFieldError("slot")
	}

	certData, err := decodeBase64Arg(args, "certificate")
	if err != nil {
		return nil, err
	}
	if certData == nil {
		return nil, api.NewRequiredFieldError("certificate")
	}

	format := getString(args, "format")
	if format == "" {
		return nil, api.NewRequiredFieldError("format")
	}

	if err := pivSvc.StorePIVCertificate(ctx, &transport.StorePIVCertificateRequest{
		Backend:     backend,
		Slot:        slot,
		Certificate: certData,
		Format:      format,
	}); err != nil {
		return nil, &XKMSOperationError{Operation: "piv.storeCert", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"success": true,
	})
}

// handleXKMSPIVDeleteCert deletes a certificate from a PIV slot.
func (r *ToolRegistry) handleXKMSPIVDeleteCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}
	pivSvc, err := r.pivService()
	if err != nil {
		return nil, err
	}

	backend := getString(args, "backend")
	if backend == "" {
		return nil, api.NewRequiredFieldError("backend")
	}

	slot := getString(args, "slot")
	if slot == "" {
		return nil, api.NewRequiredFieldError("slot")
	}

	if err := pivSvc.DeletePIVCertificate(ctx, &transport.DeletePIVCertificateRequest{
		Backend: backend,
		Slot:    slot,
	}); err != nil {
		return nil, &XKMSOperationError{Operation: "piv.deleteCert", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"success": true,
	})
}

// handleXKMSPIVGenerateKey generates a key pair in a PIV slot.
func (r *ToolRegistry) handleXKMSPIVGenerateKey(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}
	pivSvc, err := r.pivService()
	if err != nil {
		return nil, err
	}

	backend := getString(args, "backend")
	if backend == "" {
		return nil, api.NewRequiredFieldError("backend")
	}

	slot := getString(args, "slot")
	if slot == "" {
		return nil, api.NewRequiredFieldError("slot")
	}

	resp, err := pivSvc.GeneratePIVKey(ctx, &transport.GeneratePIVKeyRequest{
		Backend:   backend,
		Slot:      slot,
		Algorithm: getString(args, "algorithm"),
		Subject:   getString(args, "subject"),
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "piv.generateKey", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"slot":        resp.Slot,
		"certificate": base64.StdEncoding.EncodeToString(resp.Certificate),
		"public_key":  base64.StdEncoding.EncodeToString(resp.PublicKey),
	})
}

// handleXKMSPIVGenerateCSR generates a CSR for a PIV slot key.
func (r *ToolRegistry) handleXKMSPIVGenerateCSR(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}
	pivSvc, err := r.pivService()
	if err != nil {
		return nil, err
	}

	backend := getString(args, "backend")
	if backend == "" {
		return nil, api.NewRequiredFieldError("backend")
	}

	slot := getString(args, "slot")
	if slot == "" {
		return nil, api.NewRequiredFieldError("slot")
	}

	resp, err := pivSvc.GeneratePIVCSR(ctx, &transport.GeneratePIVCSRRequest{
		Backend: backend,
		Slot:    slot,
		Subject: getString(args, "subject"),
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "piv.generateCSR", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"slot": resp.Slot,
		"csr":  base64.StdEncoding.EncodeToString(resp.CSR),
	})
}

// handleXKMSPIVImportCert imports a certificate into a PIV slot.
func (r *ToolRegistry) handleXKMSPIVImportCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}
	pivSvc, err := r.pivService()
	if err != nil {
		return nil, err
	}

	backend := getString(args, "backend")
	if backend == "" {
		return nil, api.NewRequiredFieldError("backend")
	}

	slot := getString(args, "slot")
	if slot == "" {
		return nil, api.NewRequiredFieldError("slot")
	}

	certData, err := decodeBase64Arg(args, "certificate")
	if err != nil {
		return nil, err
	}
	if certData == nil {
		return nil, api.NewRequiredFieldError("certificate")
	}

	format := getString(args, "format")
	if format == "" {
		return nil, api.NewRequiredFieldError("format")
	}

	if err := pivSvc.ImportPIVCertificate(ctx, &transport.StorePIVCertificateRequest{
		Backend:     backend,
		Slot:        slot,
		Certificate: certData,
		Format:      format,
	}); err != nil {
		return nil, &XKMSOperationError{Operation: "piv.importCert", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"success": true,
	})
}

// handleXKMSPIVExportCert exports the certificate from a PIV slot.
func (r *ToolRegistry) handleXKMSPIVExportCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}
	pivSvc, err := r.pivService()
	if err != nil {
		return nil, err
	}

	backend := getString(args, "backend")
	if backend == "" {
		return nil, api.NewRequiredFieldError("backend")
	}

	slot := getString(args, "slot")
	if slot == "" {
		return nil, api.NewRequiredFieldError("slot")
	}

	format := getString(args, "format")
	if format == "" {
		format = "pem"
	}

	resp, err := pivSvc.ExportPIVCertificate(ctx, &transport.GetPIVCertificateRequest{
		Backend: backend,
		Slot:    slot,
		Format:  format,
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "piv.exportCert", Cause: err}
	}

	return marshalResult(map[string]interface{}{
		"slot":        resp.Slot,
		"certificate": base64.StdEncoding.EncodeToString(resp.Certificate),
		"format":      resp.Format,
	})
}

// =============================================================================
// FIDO2 / WebAuthn Ceremony Tool Handlers
// =============================================================================
//
// The four ceremony verbs delegate to the service-layer FIDO2 composition
// service (Security().Auth().FIDO2() server half), which resolves the
// tenant's xkms relying-party service and forwards through go-xkms's
// canonical FIDO2 servicer adapter. The tenant scope comes from the
// tenant_id argument, falling back to the authenticated request context.
//
// Unlike REST and QUIC — where the authentication ceremony is pre-auth
// because WebAuthn IS the authentication — the MCP surface keeps ALL four
// verbs behind authorization: widening the unauthenticated MCP tool surface
// is an access-control decision (publicTools in authz.go holds only the
// documented health tools). Authenticated callers can still
// drive the full ceremony (e.g. step-up verification of an enrolled factor).

// fido2TenantFromArgs resolves the tenant scope for a FIDO2 ceremony tool
// call: an explicit tenant_id argument wins, otherwise the authenticated
// request context supplies it.
func fido2TenantFromArgs(ctx context.Context, args map[string]interface{}) string {
	if tenantID := getString(args, "tenant_id"); tenantID != "" {
		return tenantID
	}
	tenantID, _ := tenantctx.Lookup(ctx) // comma-ok: an unbound login ceremony names its tenant in the argument
	return tenantID
}

// handleXKMSFIDO2BeginRegistration starts a WebAuthn registration ceremony
// for the tenant's relying party.
func (r *ToolRegistry) handleXKMSFIDO2BeginRegistration(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	fido2Svc, err := r.fido2Service()
	if err != nil {
		return nil, err
	}

	// The login key is the email, spelled as go-xkms spells it on the wire:
	// v0.17 removed the "username" alias (go-xkms#628), so the SDK's MCP
	// transport, which forwards the go-xkms request as-is, sends "email".
	email := getString(args, "email")
	if email == "" {
		return nil, api.NewRequiredFieldError("email")
	}

	resp, err := fido2Svc.BeginRegistration(ctx, fido2TenantFromArgs(ctx, args), &transport.BeginRegistrationRequest{
		Email:       email,
		DisplayName: getString(args, "display_name"),
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "fido2.beginRegistration", Cause: err}
	}

	return marshalResult(resp)
}

// handleXKMSFIDO2FinishRegistration completes a WebAuthn registration
// ceremony.
func (r *ToolRegistry) handleXKMSFIDO2FinishRegistration(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	fido2Svc, err := r.fido2Service()
	if err != nil {
		return nil, err
	}

	sessionID := getString(args, "session_id")
	if sessionID == "" {
		return nil, api.NewRequiredFieldError("session_id")
	}

	attestationJSON := getString(args, "attestation_json")
	if attestationJSON == "" {
		return nil, api.NewRequiredFieldError("attestation_json")
	}

	resp, err := fido2Svc.FinishRegistration(ctx, fido2TenantFromArgs(ctx, args), &transport.FinishRegistrationRequest{
		SessionID:       sessionID,
		AttestationJSON: attestationJSON,
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "fido2.finishRegistration", Cause: err}
	}

	return marshalResult(resp)
}

// handleXKMSFIDO2BeginAddCredential starts a ceremony that adds a passkey to
// the authenticated caller's own account. The tool takes no arguments: the
// account comes from the caller's identity and the tenant from the request
// context, so neither can be named by the call.
func (r *ToolRegistry) handleXKMSFIDO2BeginAddCredential(ctx context.Context, _ map[string]interface{}) (interface{}, error) {
	fido2Svc, err := r.fido2Service()
	if err != nil {
		return nil, err
	}

	tenantID, _ := tenantctx.Lookup(ctx) // comma-ok: an unbound context leaves the caller's own tenant in force
	resp, err := fido2Svc.BeginAddCredential(ctx, tenantID)
	if err != nil {
		return nil, &XKMSOperationError{Operation: "fido2.beginAddCredential", Cause: err}
	}

	return marshalResult(resp)
}

// handleXKMSFIDO2BeginAuthentication starts a WebAuthn authentication
// ceremony.
func (r *ToolRegistry) handleXKMSFIDO2BeginAuthentication(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	fido2Svc, err := r.fido2Service()
	if err != nil {
		return nil, err
	}

	email := getString(args, "email")
	if email == "" {
		return nil, api.NewRequiredFieldError("email")
	}

	resp, err := fido2Svc.BeginAuthentication(ctx, fido2TenantFromArgs(ctx, args), &transport.BeginAuthenticationRequest{
		Email: email,
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "fido2.beginAuthentication", Cause: err}
	}

	return marshalResult(resp)
}

// handleXKMSFIDO2FinishAuthentication completes a WebAuthn authentication
// ceremony and returns the relying party's post-authentication token.
func (r *ToolRegistry) handleXKMSFIDO2FinishAuthentication(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	fido2Svc, err := r.fido2Service()
	if err != nil {
		return nil, err
	}

	sessionID := getString(args, "session_id")
	if sessionID == "" {
		return nil, api.NewRequiredFieldError("session_id")
	}

	email := getString(args, "email")
	if email == "" {
		return nil, api.NewRequiredFieldError("email")
	}

	assertionJSON := getString(args, "assertion_json")
	if assertionJSON == "" {
		return nil, api.NewRequiredFieldError("assertion_json")
	}

	resp, err := fido2Svc.FinishAuthentication(ctx, fido2TenantFromArgs(ctx, args), &transport.FinishAuthenticationRequest{
		SessionID:     sessionID,
		Email:         email,
		AssertionJSON: assertionJSON,
	})
	if err != nil {
		return nil, &XKMSOperationError{Operation: "fido2.finishAuthentication", Cause: err}
	}

	return marshalResult(resp)
}

// =============================================================================
// CA Tool Handlers
// =============================================================================

<<<<<<< HEAD
// trustedCAGate is the readiness check of the xkms.ca.* tools. A wired CA
// is its own handle, as on the REST /api/v1/xkms/ca/* routes, so the global
// xkms service gate applies only when none is wired.
func (r *ToolRegistry) trustedCAGate() error {
	if r.caSvc != nil {
		return nil
	}
	return ensureXKMSInitialized()
}

// trustedCA returns the go-xkms CA the xkms.ca.* tools serve, or the typed
// "operation not supported" error when the server wired none (#1330).
func (r *ToolRegistry) trustedCA(op string) (transport.CAService, error) {
	if err := r.trustedCAGate(); err != nil {
		return nil, err
	}
	if r.caSvc == nil {
		return nil, &XKMSOperationError{Operation: op, Cause: xkmssdk.ServiceErrOperationNotSupported}
	}
	return r.caSvc, nil
}

// handleTrustedCAGetBundle retrieves the CA certificate bundle.
func (r *ToolRegistry) handleTrustedCAGetBundle(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ca, err := r.trustedCA("ca.getBundle")
	if err != nil {
		return nil, err
	}
	return ca.GetCABundle(ctx, &transport.GetCABundleRequest{
		StoreType: getString(args, "store_type"),
		Algorithm: getString(args, "algorithm"),
		TenantID:  getString(args, "tenant_id"),
	})
=======
// caService resolves the xkms CA servicer behind the xkms.ca.* tools. The
// tools serve through the same pkg/api/xkmsca adapter as the REST
// /api/v1/xkms/ca/* routes, so both transports return the same results
// (go-quicbaas#1631). It fails closed when the CA is not wired.
func (r *ToolRegistry) caService() (xkmsca.Servicer, error) {
	r.caMu.RLock()
	svc := r.caSvc
	r.caMu.RUnlock()
	if svc == nil {
		return nil, api.NewServiceUnavailableError("xkms ca")
	}
	return svc, nil
}

// caResult runs one CA operation and marshals its response, wrapping a
// failure in the tool's operation name.
func caResult[T any](op string, resp T, err error) (interface{}, error) {
	if err != nil {
		return nil, &XKMSOperationError{Operation: op, Cause: err}
	}
	return marshalResult(resp)
}

// handleTrustedCAGetBundle retrieves the CA certificate bundle.
func (r *ToolRegistry) handleTrustedCAGetBundle(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ca, err := r.caService()
	if err != nil {
		return nil, err
	}
	resp, err := ca.GetCABundle(ctx, &transport.GetCABundleRequest{
		StoreType: getString(args, "store_type"),
		Algorithm: getString(args, "algorithm"),
	})
	return caResult("ca.getBundle", resp, err)
>>>>>>> origin/main
}

// handleTrustedCAGetCert retrieves the CA certificate.
func (r *ToolRegistry) handleTrustedCAGetCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
<<<<<<< HEAD
	ca, err := r.trustedCA("ca.getCert")
	if err != nil {
		return nil, err
	}
	return ca.GetCACertificate(ctx, &transport.GetCACertificateRequest{
		Identity: getString(args, "identity"),
		TenantID: getString(args, "tenant_id"),
	})
=======
	ca, err := r.caService()
	if err != nil {
		return nil, err
	}
	resp, err := ca.GetCACertificate(ctx, &transport.GetCACertificateRequest{
		Identity: getString(args, "identity"),
	})
	return caResult("ca.getCert", resp, err)
>>>>>>> origin/main
}

// handleTrustedCASignCSR signs a certificate signing request.
func (r *ToolRegistry) handleTrustedCASignCSR(ctx context.Context, args map[string]interface{}) (interface{}, error) {
<<<<<<< HEAD
	if err := r.trustedCAGate(); err != nil {
		return nil, err
	}
=======
>>>>>>> origin/main
	csrPEM := getString(args, "csr_pem")
	if csrPEM == "" {
		return nil, api.NewRequiredFieldError("csr_pem")
	}
<<<<<<< HEAD
	ca, err := r.trustedCA("ca.signCSR")
	if err != nil {
		return nil, err
	}
	req := &transport.SignCSRRequest{
		CSRPEM:            []byte(csrPEM),
		Profile:           getString(args, "profile"),
		ValidityDays:      getInt(args, "validity_days"),
		TenantID:          getString(args, "tenant_id"),
		AttestationFormat: getString(args, "attestation_format"),
	}
	// The attestation proof is carried to the CA, which verifies it or
	// refuses the request; it is never dropped. The SDK sends go-xkms's
	// JSON encoding of the request: byte fields as base64 strings.
	for _, f := range []struct {
		key string
		dst *[]byte
	}{
		{"attestation_data", &req.AttestationData},
		{"attestation_sig", &req.AttestationSig},
		{"attestation_nonce", &req.AttestationNonce},
	} {
		b, decErr := decodeBase64Arg(args, f.key)
		if decErr != nil {
			return nil, api.NewInvalidBase64Error(f.key, decErr)
		}
		*f.dst = b
	}
	for _, s := range getStringSlice(args, "attestation_chain") {
		b, decErr := base64.StdEncoding.DecodeString(s)
		if decErr != nil {
			return nil, api.NewInvalidBase64Error("attestation_chain", decErr)
		}
		req.AttestationChain = append(req.AttestationChain, b)
	}
	return ca.SignCSR(ctx, req)
=======
	ca, err := r.caService()
	if err != nil {
		return nil, err
	}
	resp, err := ca.SignCSR(ctx, &transport.SignCSRRequest{
		CSRPEM:       []byte(csrPEM),
		Profile:      getString(args, "profile"),
		ValidityDays: getInt(args, "validity_days"),
		TenantID:     getString(args, "tenant_id"),
	})
	return caResult("ca.signCSR", resp, err)
>>>>>>> origin/main
}

// handleTrustedCAIssueCert issues a new certificate.
func (r *ToolRegistry) handleTrustedCAIssueCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
<<<<<<< HEAD
	if err := r.trustedCAGate(); err != nil {
		return nil, err
	}
=======
>>>>>>> origin/main
	profile := getString(args, "profile")
	if profile == "" {
		return nil, api.NewRequiredFieldError("profile")
	}
	commonName := getString(args, "common_name")
	if commonName == "" {
		return nil, api.NewRequiredFieldError("common_name")
	}
<<<<<<< HEAD
	ca, err := r.trustedCA("ca.issueCert")
	if err != nil {
		return nil, err
	}
	return ca.IssueCertificate(ctx, &transport.IssueCertificateRequest{
		CommonName:   commonName,
		Profile:      profile,
=======
	ca, err := r.caService()
	if err != nil {
		return nil, err
	}
	resp, err := ca.IssueCertificate(ctx, &transport.IssueCertificateRequest{
		Profile:      profile,
		CommonName:   commonName,
>>>>>>> origin/main
		Organization: getString(args, "organization"),
		SANs:         getStringSlice(args, "sans"),
		ValidityDays: getInt(args, "validity_days"),
		Algorithm:    getString(args, "algorithm"),
		TenantID:     getString(args, "tenant_id"),
	})
<<<<<<< HEAD
=======
	return caResult("ca.issueCert", resp, err)
>>>>>>> origin/main
}

// handleTrustedCARevokeCert revokes a certificate by serial number.
func (r *ToolRegistry) handleTrustedCARevokeCert(ctx context.Context, args map[string]interface{}) (interface{}, error) {
<<<<<<< HEAD
	if err := r.trustedCAGate(); err != nil {
		return nil, err
	}
=======
>>>>>>> origin/main
	serialNumber := getString(args, "serial_number")
	if serialNumber == "" {
		return nil, api.NewRequiredFieldError("serial_number")
	}
<<<<<<< HEAD
	ca, err := r.trustedCA("ca.revokeCert")
	if err != nil {
		return nil, err
	}
	return ca.RevokeCertificate(ctx, &transport.RevokeCertificateRequest{
		SerialNumber: serialNumber,
		Reason:       getInt(args, "reason"),
		TenantID:     getString(args, "tenant_id"),
	})
}

// handleTrustedCAGenerateCRL generates a certificate revocation list.
func (r *ToolRegistry) handleTrustedCAGenerateCRL(ctx context.Context, args map[string]interface{}) (interface{}, error) {
	ca, err := r.trustedCA("ca.generateCRL")
	if err != nil {
		return nil, err
	}
	return ca.GenerateCRL(ctx, &transport.GenerateCRLRequest{TenantID: getString(args, "tenant_id")})
=======
	ca, err := r.caService()
	if err != nil {
		return nil, err
	}
	resp, err := ca.RevokeCertificate(ctx, &transport.RevokeCertificateRequest{
		SerialNumber: serialNumber,
		Reason:       getInt(args, "reason"),
	})
	return caResult("ca.revokeCert", resp, err)
}

// handleTrustedCAGenerateCRL generates a certificate revocation list.
func (r *ToolRegistry) handleTrustedCAGenerateCRL(ctx context.Context, _ map[string]interface{}) (interface{}, error) {
	ca, err := r.caService()
	if err != nil {
		return nil, err
	}
	resp, err := ca.GenerateCRL(ctx, &transport.GenerateCRLRequest{})
	return caResult("ca.generateCRL", resp, err)
>>>>>>> origin/main
}

// handleTrustedCAIsRevoked checks if a certificate is revoked.
func (r *ToolRegistry) handleTrustedCAIsRevoked(ctx context.Context, args map[string]interface{}) (interface{}, error) {
<<<<<<< HEAD
	if err := r.trustedCAGate(); err != nil {
		return nil, err
	}
=======
>>>>>>> origin/main
	serialNumber := getString(args, "serial_number")
	if serialNumber == "" {
		return nil, api.NewRequiredFieldError("serial_number")
	}
<<<<<<< HEAD
	ca, err := r.trustedCA("ca.isRevoked")
	if err != nil {
		return nil, err
	}
	return ca.IsRevoked(ctx, &transport.IsRevokedRequest{
		SerialNumber: serialNumber,
		TenantID:     getString(args, "tenant_id"),
	})
=======
	ca, err := r.caService()
	if err != nil {
		return nil, err
	}
	resp, err := ca.IsRevoked(ctx, &transport.IsRevokedRequest{SerialNumber: serialNumber})
	return caResult("ca.isRevoked", resp, err)
>>>>>>> origin/main
}

// =============================================================================
// PIN Tool Handlers
// =============================================================================

// handleXKMSPINSetSO sets the Security Officer PIN.
func (r *ToolRegistry) handleXKMSPINSetSO(_ context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}

	newSOPIN := getString(args, "new_so_pin")
	if newSOPIN == "" {
		return nil, api.NewRequiredFieldError("new_so_pin")
	}

	return nil, &XKMSOperationError{Operation: "pin.setSO", Cause: xkmssdk.ServiceErrOperationNotSupported}
}

// handleXKMSPINSetUser sets the user PIN using the SO PIN.
func (r *ToolRegistry) handleXKMSPINSetUser(_ context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}

	soPIN := getString(args, "so_pin")
	if soPIN == "" {
		return nil, api.NewRequiredFieldError("so_pin")
	}

	newUserPIN := getString(args, "new_user_pin")
	if newUserPIN == "" {
		return nil, api.NewRequiredFieldError("new_user_pin")
	}

	return nil, &XKMSOperationError{Operation: "pin.setUser", Cause: xkmssdk.ServiceErrOperationNotSupported}
}

// handleXKMSPINChangeSO changes the Security Officer PIN.
func (r *ToolRegistry) handleXKMSPINChangeSO(_ context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}

	currentSOPIN := getString(args, "current_so_pin")
	if currentSOPIN == "" {
		return nil, api.NewRequiredFieldError("current_so_pin")
	}

	newSOPIN := getString(args, "new_so_pin")
	if newSOPIN == "" {
		return nil, api.NewRequiredFieldError("new_so_pin")
	}

	return nil, &XKMSOperationError{Operation: "pin.changeSO", Cause: xkmssdk.ServiceErrOperationNotSupported}
}

// handleXKMSPINChangeUser changes the user PIN.
func (r *ToolRegistry) handleXKMSPINChangeUser(_ context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}

	currentUserPIN := getString(args, "current_user_pin")
	if currentUserPIN == "" {
		return nil, api.NewRequiredFieldError("current_user_pin")
	}

	newUserPIN := getString(args, "new_user_pin")
	if newUserPIN == "" {
		return nil, api.NewRequiredFieldError("new_user_pin")
	}

	return nil, &XKMSOperationError{Operation: "pin.changeUser", Cause: xkmssdk.ServiceErrOperationNotSupported}
}

// handleXKMSPINVerifySO verifies the Security Officer PIN.
func (r *ToolRegistry) handleXKMSPINVerifySO(_ context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}

	soPIN := getString(args, "so_pin")
	if soPIN == "" {
		return nil, api.NewRequiredFieldError("so_pin")
	}

	return nil, &XKMSOperationError{Operation: "pin.verifySO", Cause: xkmssdk.ServiceErrOperationNotSupported}
}

// handleXKMSPINVerifyUser verifies the user PIN.
func (r *ToolRegistry) handleXKMSPINVerifyUser(_ context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}

	userPIN := getString(args, "user_pin")
	if userPIN == "" {
		return nil, api.NewRequiredFieldError("user_pin")
	}

	return nil, &XKMSOperationError{Operation: "pin.verifyUser", Cause: xkmssdk.ServiceErrOperationNotSupported}
}

// handleXKMSPINLockoutStatus gets the current PIN lockout status.
func (r *ToolRegistry) handleXKMSPINLockoutStatus(_ context.Context, _ map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}

	return nil, &XKMSOperationError{Operation: "pin.lockoutStatus", Cause: xkmssdk.ServiceErrOperationNotSupported}
}

// handleXKMSPINResetLockout resets PIN lockout using the SO PIN.
func (r *ToolRegistry) handleXKMSPINResetLockout(_ context.Context, args map[string]interface{}) (interface{}, error) {
	if err := ensureXKMSInitialized(); err != nil {
		return nil, err
	}

	soPIN := getString(args, "so_pin")
	if soPIN == "" {
		return nil, api.NewRequiredFieldError("so_pin")
	}

	return nil, &XKMSOperationError{Operation: "pin.resetLockout", Cause: xkmssdk.ServiceErrOperationNotSupported}
}

// =============================================================================
// Helper Functions
// =============================================================================

// extractPublicKeyPEM extracts a PEM-encoded public key from a private key.
func extractPublicKeyPEM(privKey crypto.PrivateKey) string {
	if privKey == nil {
		return ""
	}

	signer, ok := privKey.(crypto.Signer)
	if !ok {
		return ""
	}

	pubKeyBytes, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return ""
	}

	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "PUBLIC KEY",
		Bytes: pubKeyBytes,
	}))
}

// =============================================================================
// XKMS Error Types
// =============================================================================

// XKMSNotInitializedError indicates the xkms service is not initialized.
type XKMSNotInitializedError struct{}

// Error implements the error interface.
func (e *XKMSNotInitializedError) Error() string {
	return "xkms service not initialized"
}

// XKMSOperationError indicates an xkms operation failed.
type XKMSOperationError struct {
	Operation string
	Cause     error
}

// Error implements the error interface.
func (e *XKMSOperationError) Error() string {
	if e.Cause != nil {
		return "xkms " + e.Operation + " failed: " + e.Cause.Error()
	}
	return "xkms " + e.Operation + " failed"
}

// Unwrap returns the underlying cause.
func (e *XKMSOperationError) Unwrap() error {
	return e.Cause
}

// XKMSInvalidCurveError indicates an invalid elliptic curve was specified.
type XKMSInvalidCurveError struct {
	Curve string
}

// Error implements the error interface.
func (e *XKMSInvalidCurveError) Error() string {
	return "invalid elliptic curve: " + e.Curve
}

// XKMSInvalidPEMError indicates invalid PEM data was provided.
type XKMSInvalidPEMError struct {
	Field string
}

// Error implements the error interface.
func (e *XKMSInvalidPEMError) Error() string {
	return "invalid PEM data in field: " + e.Field
}

// XKMSCertificateParseError indicates a certificate parsing failure.
type XKMSCertificateParseError struct {
	Cause error
}

// Error implements the error interface.
func (e *XKMSCertificateParseError) Error() string {
	if e.Cause != nil {
		return "failed to parse certificate: " + e.Cause.Error()
	}
	return "failed to parse certificate"
}

// Unwrap returns the underlying cause.
func (e *XKMSCertificateParseError) Unwrap() error {
	return e.Cause
}

// Base64DecodeError indicates a base64 decoding failure.
type Base64DecodeError struct {
	Field string
	Cause error
}

// Error implements the error interface.
func (e *Base64DecodeError) Error() string {
	return "failed to decode base64 field " + e.Field + ": " + e.Cause.Error()
}

// Unwrap returns the underlying cause.
func (e *Base64DecodeError) Unwrap() error {
	return e.Cause
}
