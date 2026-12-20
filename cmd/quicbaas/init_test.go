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

// Package main provides flag-parsing and routing tests for the canonical
// 'quicbaas init' command tree.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Mock CeremonyClient
// =============================================================================

type fakeCeremonyClient struct {
	statusFunc        func(ctx context.Context) (*qrdbtransport.CeremonyStatusResponse, error)
	signCSRFunc       func(ctx context.Context, req *qrdbtransport.SignCSRInitRequest) (*qrdbtransport.SignCSRInitResponse, error)
	initializeFunc    func(ctx context.Context, req *qrdbtransport.CeremonyInitializeRequest) (*qrdbtransport.CeremonyInitializeResponse, error)
	lastInitializeReq *qrdbtransport.CeremonyInitializeRequest

	lastSignReq *qrdbtransport.SignCSRInitRequest
}

// CeremonyInitialize records the request and delegates to the injected func.
func (f *fakeCeremonyClient) CeremonyInitialize(ctx context.Context, req *qrdbtransport.CeremonyInitializeRequest) (*qrdbtransport.CeremonyInitializeResponse, error) {
	f.lastInitializeReq = cloneCeremonyInitializeReq(req)
	if f.initializeFunc != nil {
		return f.initializeFunc(ctx, req)
	}
	return &qrdbtransport.CeremonyInitializeResponse{}, nil
}

func (f *fakeCeremonyClient) CeremonyStatus(ctx context.Context) (*qrdbtransport.CeremonyStatusResponse, error) {
	if f.statusFunc != nil {
		return f.statusFunc(ctx)
	}
	return &qrdbtransport.CeremonyStatusResponse{State: "operational"}, nil
}

func (f *fakeCeremonyClient) CeremonySignCSR(ctx context.Context, req *qrdbtransport.SignCSRInitRequest) (*qrdbtransport.SignCSRInitResponse, error) {
	f.lastSignReq = cloneSignCSRInitReq(req)
	if f.signCSRFunc != nil {
		return f.signCSRFunc(ctx, req)
	}
	return &qrdbtransport.SignCSRInitResponse{
		CertPEM: "-----BEGIN CERTIFICATE-----\nsigned\n-----END CERTIFICATE-----\n",
	}, nil
}

// cloneCeremonyInitializeReq copies the request out with its PINs and
// secret: the transport zeroes the PINs when the call returns, so a fake
// that kept the request would assert on zeros.
func cloneCeremonyInitializeReq(req *qrdbtransport.CeremonyInitializeRequest) *qrdbtransport.CeremonyInitializeRequest {
	if req == nil {
		return nil
	}
	out := *req
	out.SOPin = bytes.Clone(req.SOPin)
	out.UserPin = bytes.Clone(req.UserPin)
	out.Secret = bytes.Clone(req.Secret)
	return &out
}

// cloneSignCSRInitReq copies the request out with its SO PIN, which the
// transport zeroes when the call returns.
func cloneSignCSRInitReq(req *qrdbtransport.SignCSRInitRequest) *qrdbtransport.SignCSRInitRequest {
	if req == nil {
		return nil
	}
	out := *req
	out.SOPin = bytes.Clone(req.SOPin)
	return &out
}

// withFakeCeremony installs fc as the active ceremony factory and returns
// a restore func.
func withFakeCeremony(fc *fakeCeremonyClient) func() {
	orig := ceremonyClientFactory
	ceremonyClientFactory = func() (CeremonyClient, error) { return fc, nil }
	return func() { ceremonyClientFactory = orig }
}

// resetInitFlags zeroes the package-level flag variables so a stale
// value from a prior test does not leak into the next.
func resetInitFlags() {
	initServer = ""
	initUsername = ""
	initOutputPath = ""
	tlsCert = ""
	tlsKey = ""
	initSOPin = ""
	initCSRPath = ""
	initRole = ""
	initAuthFactor = ""
	initOutputFmt = "table"
}

// writeECPEM writes a freshly generated EC PRIVATE KEY PEM file to path.
// Returned for tests that need to sign challenge nonces.
func writeECPEM(t *testing.T, path string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalECPrivateKey(priv)
	require.NoError(t, err)
	out := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	require.NoError(t, os.WriteFile(path, out, 0o600))
}

// =============================================================================
// Command tree shape
// =============================================================================

// TestNewInitCommand_Shape verifies all canonical verbs are wired.
func TestNewInitCommand_Shape(t *testing.T) {
	cmd := newInitCommand()
	require.NotNil(t, cmd)
	assert.Equal(t, "init", cmd.Use)

	expected := map[string]bool{
		"status":   false,
		"sign-csr": false,
	}
	for _, sub := range cmd.Commands() {
		if _, ok := expected[sub.Name()]; ok {
			expected[sub.Name()] = true
		}
	}
	for verb, present := range expected {
		assert.True(t, present, "expected 'init %s' subcommand", verb)
	}
}

// =============================================================================
// status
// =============================================================================

// TestInitStatus_Success verifies the happy path.
func TestInitStatus_Success(t *testing.T) {
	defer resetInitFlags()
	defer withFakeCeremony(&fakeCeremonyClient{
		statusFunc: func(ctx context.Context) (*qrdbtransport.CeremonyStatusResponse, error) {
			return &qrdbtransport.CeremonyStatusResponse{
				State:   "operational",
				SPKIPin: "sha256/abcdef",
			}, nil
		},
	})()

	cmd := newInitStatusCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)

	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "CEREMONY STATUS")
	assert.Contains(t, out.String(), "operational")
}

// =============================================================================
// sign-csr
// =============================================================================

// TestInitSignCSR_FlagValidation checks the required-flag matrix.
func TestInitSignCSR_FlagValidation(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing-username",
			args:    []string{"--so-pin", "p", "--csr", "c.csr", "--role", "r"},
			wantErr: "--username is required",
		},
		{
			name:    "missing-so-pin",
			args:    []string{"--username", "u", "--csr", "c.csr", "--role", "r"},
			wantErr: "--so-pin is required",
		},
		{
			name:    "missing-csr",
			args:    []string{"--username", "u", "--so-pin", "p", "--role", "r"},
			wantErr: "--csr is required",
		},
		{
			name:    "missing-role",
			args:    []string{"--username", "u", "--so-pin", "p", "--csr", "c.csr"},
			wantErr: "--role is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer resetInitFlags()
			cmd := newInitSignCSRCommand()
			cmd.SetArgs(tc.args)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// TestInitSignCSR_HappyPath drives the SDK call.
func TestInitSignCSR_HappyPath(t *testing.T) {
	defer resetInitFlags()
	dir := t.TempDir()
	csrPath := filepath.Join(dir, "alice.csr")
	require.NoError(t, os.WriteFile(csrPath, []byte("-----BEGIN CERTIFICATE REQUEST-----\nx\n-----END CERTIFICATE REQUEST-----\n"), 0o600))

	called := false
	fc := &fakeCeremonyClient{
		signCSRFunc: func(ctx context.Context, _ *qrdbtransport.SignCSRInitRequest) (*qrdbtransport.SignCSRInitResponse, error) {
			// The SO PIN travels only in the request's SOPin; the
			// transport scopes it to the ceremony call, so the outer
			// ctx must not carry it.
			_, ok, err := qrdbtransport.SOPINFromContext(ctx)
			assert.NoError(t, err)
			assert.False(t, ok, "the SO PIN must not be bound to the outer call context")
			called = true
			return &qrdbtransport.SignCSRInitResponse{CertPEM: "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n"}, nil
		},
	}
	defer withFakeCeremony(fc)()
	t.Cleanup(func() { assert.True(t, called, "signCSRFunc must run") })

	cmd := newInitSignCSRCommand()
	cmd.SetArgs([]string{
		"--username", "alice",
		"--so-pin", "secret",
		"--csr", csrPath,
		"--role", "officer",
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)

	require.NoError(t, cmd.Execute())
	require.NotNil(t, fc.lastSignReq)
	assert.Equal(t, "alice", fc.lastSignReq.Username)
	assert.Equal(t, "secret", string(fc.lastSignReq.SOPin))
	assert.Equal(t, "officer", fc.lastSignReq.Role)
	assert.Contains(t, fc.lastSignReq.CSRPEM, "BEGIN CERTIFICATE REQUEST")
	assert.Contains(t, out.String(), "BEGIN CERTIFICATE")
}

// =============================================================================
// enroll-external-officer
// =============================================================================

// =============================================================================
// Errors
// =============================================================================

// TestInitInvalidAuthFactorError_Message verifies the error string.
func TestInitInvalidAuthFactorError_Message(t *testing.T) {
	err := &InitInvalidAuthFactorError{Got: "bogus"}
	assert.Contains(t, err.Error(), "bogus")
}

// TestInitWriteFileError_UnwrapAndMessage verifies wrap semantics.
func TestInitWriteFileError_UnwrapAndMessage(t *testing.T) {
	inner := errors.New("disk full")
	err := &InitWriteFileError{Path: "/x", Err: inner}
	assert.Contains(t, err.Error(), "/x")
	assert.Contains(t, err.Error(), "disk full")
	assert.ErrorIs(t, err, inner)
}
