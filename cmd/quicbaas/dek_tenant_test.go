// Copyright (c) 2026 Jeremy Hahn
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

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

// fakeTenantDEKClient implements the six tenant keyring methods and records
// each request; any other call panics on the nil embedded interface.
type fakeTenantDEKClient struct {
	quicbaas.QRDBDEKClient

	resp *qrdbtransport.TenantDEKStatusResponse
	err  error

	calls       []string
	tenantIDs   []string
	retireReqs  []*qrdbtransport.TenantDEKRetireRequest
	encryptReqs []*qrdbtransport.TenantDEKEncryptRequest
	decryptReqs []*qrdbtransport.TenantDEKDecryptRequest
	rewrapReqs  []*qrdbtransport.TenantDEKRewrapRequest
	plaintext   []byte
}

func (f *fakeTenantDEKClient) TenantDEKStatus(_ context.Context, req *qrdbtransport.TenantDEKRequest) (*qrdbtransport.TenantDEKStatusResponse, error) {
	f.calls = append(f.calls, "status")
	f.tenantIDs = append(f.tenantIDs, req.TenantID)
	return f.resp, f.err
}

func (f *fakeTenantDEKClient) TenantDEKRotate(_ context.Context, req *qrdbtransport.TenantDEKRequest) (*qrdbtransport.TenantDEKStatusResponse, error) {
	f.calls = append(f.calls, "rotate")
	f.tenantIDs = append(f.tenantIDs, req.TenantID)
	return f.resp, f.err
}

func (f *fakeTenantDEKClient) TenantDEKRetire(_ context.Context, req *qrdbtransport.TenantDEKRetireRequest) (*qrdbtransport.TenantDEKStatusResponse, error) {
	f.calls = append(f.calls, "retire")
	f.tenantIDs = append(f.tenantIDs, req.TenantID)
	f.retireReqs = append(f.retireReqs, req)
	return f.resp, f.err
}

func (f *fakeTenantDEKClient) TenantDEKEncrypt(_ context.Context, req *qrdbtransport.TenantDEKEncryptRequest) (*qrdbtransport.TenantDEKEncryptResponse, error) {
	f.calls = append(f.calls, "encrypt")
	f.tenantIDs = append(f.tenantIDs, req.TenantID)
	// Record a copy, as a real client's serialized request is: the CLI
	// wipes its plaintext once the call returns.
	sent := *req
	sent.Plaintext = append([]byte(nil), req.Plaintext...)
	f.encryptReqs = append(f.encryptReqs, &sent)
	if f.err != nil {
		return nil, f.err
	}
	return &qrdbtransport.TenantDEKEncryptResponse{Ciphertext: append([]byte("ct:"), req.Plaintext...), Version: 2}, nil
}

func (f *fakeTenantDEKClient) TenantDEKDecrypt(_ context.Context, req *qrdbtransport.TenantDEKDecryptRequest) (*qrdbtransport.TenantDEKDecryptResponse, error) {
	f.calls = append(f.calls, "decrypt")
	f.tenantIDs = append(f.tenantIDs, req.TenantID)
	f.decryptReqs = append(f.decryptReqs, req)
	if f.err != nil {
		return nil, f.err
	}
	if f.plaintext != nil {
		return &qrdbtransport.TenantDEKDecryptResponse{Plaintext: f.plaintext, Version: 1}, nil
	}
	return &qrdbtransport.TenantDEKDecryptResponse{Plaintext: []byte("card 4111"), Version: 1}, nil
}

func (f *fakeTenantDEKClient) TenantDEKRewrap(_ context.Context, req *qrdbtransport.TenantDEKRewrapRequest) (*qrdbtransport.TenantDEKRewrapResponse, error) {
	f.calls = append(f.calls, "rewrap")
	f.tenantIDs = append(f.tenantIDs, req.TenantID)
	f.rewrapReqs = append(f.rewrapReqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return &qrdbtransport.TenantDEKRewrapResponse{Ciphertext: []byte("ct2"), FromVersion: 1, ToVersion: 2}, nil
}

// TestDEKTenant_DataVerbs covers encrypt, decrypt and rewrap: the request
// each sends, its printed result, and its refusals and failures.
func TestDEKTenant_DataVerbs(t *testing.T) {
	clientErr := errors.New("keyring unavailable")
	ct := base64.StdEncoding.EncodeToString([]byte("ct:x"))

	tests := []struct {
		name      string
		args      []string
		clientErr error
		wantCalls []string
		wantErr   string
		check     func(t *testing.T, out string, fc *fakeTenantDEKClient)
		// stdin, when set, is fed to the command as its standard input.
		stdin *string
		// argsFn, when set, builds args from a per-test temporary directory.
		argsFn   func(t *testing.T, dir string) []string
		checkErr func(t *testing.T, err error)
	}{
		{
			name:      "encrypt --plaintext-stdin seals exactly the bytes read from stdin",
			args:      []string{"encrypt", "--plaintext-stdin"},
			stdin:     dekTenantStdin("card 4111"),
			wantCalls: []string{"encrypt"},
			check: func(t *testing.T, out string, fc *fakeTenantDEKClient) {
				require.Len(t, fc.encryptReqs, 1)
				assert.Equal(t, []byte("card 4111"), fc.encryptReqs[0].Plaintext)
				assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("ct:card 4111"))+"\n", out)
			},
		},
		{
			name: "encrypt --plaintext-file seals exactly the bytes of the file",
			argsFn: func(t *testing.T, dir string) []string {
				p := filepath.Join(dir, "p")
				require.NoError(t, os.WriteFile(p, []byte("card 4111"), 0o600))
				return []string{"encrypt", "--plaintext-file", p}
			},
			wantCalls: []string{"encrypt"},
			check: func(t *testing.T, out string, fc *fakeTenantDEKClient) {
				require.Len(t, fc.encryptReqs, 1)
				assert.Equal(t, []byte("card 4111"), fc.encryptReqs[0].Plaintext)
				assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("ct:card 4111"))+"\n", out)
			},
		},
		{
			name:    "encrypt refuses --plaintext together with --plaintext-stdin",
			args:    []string{"encrypt", "--plaintext", "x", "--plaintext-stdin"},
			stdin:   dekTenantStdin("y"),
			wantErr: "plaintext-stdin",
			checkErr: func(t *testing.T, err error) {
				assert.Contains(t, err.Error(), "[plaintext plaintext-stdin]")
			},
		},
		{
			name:    "encrypt with no plaintext source is refused as required",
			args:    []string{"encrypt", "--aad", "order-42"},
			wantErr: "is required",
		},
		{
			name: "encrypt with a missing --plaintext-file fails before any call",
			argsFn: func(t *testing.T, dir string) []string {
				return []string{"encrypt", "--plaintext-file", filepath.Join(dir, "missing")}
			},
			wantErr: "cannot be read",
			checkErr: func(t *testing.T, err error) {
				var flagErr *DEKFlagInvalidError
				require.ErrorAs(t, err, &flagErr)
				assert.Equal(t, "plaintext-file", flagErr.Flag)
			},
		},
		{
			name:      "encrypt sends plaintext and aad and prints base64 ciphertext",
			args:      []string{"encrypt", "--plaintext", "card 4111", "--aad", "order-42"},
			wantCalls: []string{"encrypt"},
			check: func(t *testing.T, out string, fc *fakeTenantDEKClient) {
				require.Len(t, fc.encryptReqs, 1)
				assert.Equal(t, []byte("card 4111"), fc.encryptReqs[0].Plaintext)
				assert.Equal(t, []byte("order-42"), fc.encryptReqs[0].AAD)
				assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("ct:card 4111"))+"\n", out)
			},
		},
		{
			name:      "encrypt prints json with version",
			args:      []string{"encrypt", "--plaintext", "x", "--output", "json"},
			wantCalls: []string{"encrypt"},
			check: func(t *testing.T, out string, fc *fakeTenantDEKClient) {
				assert.Empty(t, fc.encryptReqs[0].AAD, "no --aad sends no associated data")
				var got map[string]any
				require.NoError(t, json.Unmarshal([]byte(out), &got))
				assert.Equal(t, ct, got["ciphertext"])
				assert.EqualValues(t, 2, got["version"])
			},
		},
		{
			name:      "encrypt accepts empty plaintext when given",
			args:      []string{"encrypt", "--plaintext", ""},
			wantCalls: []string{"encrypt"},
		},
		{
			name:    "encrypt without --plaintext fails before any call",
			args:    []string{"encrypt"},
			wantErr: "plaintext",
		},
		{
			name:      "decrypt sends decoded ciphertext and prints plaintext",
			args:      []string{"decrypt", "--ciphertext", ct, "--aad", "order-42"},
			wantCalls: []string{"decrypt"},
			check: func(t *testing.T, out string, fc *fakeTenantDEKClient) {
				require.Len(t, fc.decryptReqs, 1)
				assert.Equal(t, []byte("ct:x"), fc.decryptReqs[0].Ciphertext)
				assert.Equal(t, []byte("order-42"), fc.decryptReqs[0].AAD)
				assert.Equal(t, "card 4111", out)
			},
		},
		{
			name:      "decrypt prints yaml",
			args:      []string{"decrypt", "--ciphertext", ct, "--output", "yaml"},
			wantCalls: []string{"decrypt"},
			check: func(t *testing.T, out string, _ *fakeTenantDEKClient) {
				assert.Contains(t, out, "plaintext: card 4111")
				assert.Contains(t, out, "version: 1")
			},
		},
		{
			name:    "decrypt without --ciphertext fails before any call",
			args:    []string{"decrypt"},
			wantErr: "ciphertext",
		},
		{
			name:    "decrypt with non-base64 ciphertext fails before any call",
			args:    []string{"decrypt", "--ciphertext", "not base64!"},
			wantErr: "base64",
		},
		{
			name:      "rewrap sends decoded ciphertext and prints the new one",
			args:      []string{"rewrap", "--ciphertext", ct, "--output", "json"},
			wantCalls: []string{"rewrap"},
			check: func(t *testing.T, out string, fc *fakeTenantDEKClient) {
				require.Len(t, fc.rewrapReqs, 1)
				assert.Equal(t, []byte("ct:x"), fc.rewrapReqs[0].Ciphertext)
				var got map[string]any
				require.NoError(t, json.Unmarshal([]byte(out), &got))
				assert.Equal(t, base64.StdEncoding.EncodeToString([]byte("ct2")), got["ciphertext"])
				assert.EqualValues(t, 1, got["from_version"])
				assert.EqualValues(t, 2, got["to_version"])
			},
		},
		{
			name:    "rewrap with non-base64 ciphertext fails before any call",
			args:    []string{"rewrap", "--ciphertext", "%%%"},
			wantErr: "base64",
		},
		{
			name:      "encrypt client error surfaces wrapped",
			args:      []string{"encrypt", "--plaintext", "x"},
			clientErr: clientErr,
			wantCalls: []string{"encrypt"},
			wantErr:   "dek tenant encrypt: keyring unavailable",
		},
		{
			name:      "decrypt client error surfaces wrapped",
			args:      []string{"decrypt", "--ciphertext", ct},
			clientErr: clientErr,
			wantCalls: []string{"decrypt"},
			wantErr:   "dek tenant decrypt: keyring unavailable",
		},
		{
			name:      "rewrap client error surfaces wrapped",
			args:      []string{"rewrap", "--ciphertext", ct},
			clientErr: clientErr,
			wantCalls: []string{"rewrap"},
			wantErr:   "dek tenant rewrap: keyring unavailable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeTenantDEKClient{err: tc.clientErr}
			withFakeTenantDEK(t, fc, nil)

			args := tc.args
			if tc.argsFn != nil {
				args = tc.argsFn(t, t.TempDir())
			}
			var (
				out string
				err error
			)
			if tc.stdin != nil {
				out, err = runDEKTenantCLIWithStdin(t, *tc.stdin, args...)
			} else {
				out, err = runDEKTenantCLI(t, args...)
			}
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				if tc.clientErr != nil {
					assert.ErrorIs(t, err, tc.clientErr)
				}
				if tc.checkErr != nil {
					tc.checkErr(t, err)
				}
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantCalls, fc.calls)
			for _, id := range fc.tenantIDs {
				assert.Empty(t, id, "the CLI must never name a tenant")
			}
			if tc.check != nil {
				tc.check(t, out, fc)
			}
		})
	}
}

func TestDEKTenant_DataVerbsFactoryError(t *testing.T) {
	factoryErr := errors.New("no active context")
	for _, args := range [][]string{
		{"encrypt", "--plaintext", "x"},
		{"decrypt", "--ciphertext", "eA=="},
		{"rewrap", "--ciphertext", "eA=="},
	} {
		t.Run(args[0], func(t *testing.T) {
			withFakeTenantDEK(t, &fakeTenantDEKClient{}, factoryErr)
			_, err := runDEKTenantCLI(t, args...)
			require.Error(t, err)
			assert.ErrorIs(t, err, factoryErr)
		})
	}
}

// TestDEKTenant_DecryptPreservesBytes round-trips arbitrary plaintext bytes
// through encrypt --plaintext-file and decrypt: the default and table output
// is the plaintext exactly, with no newline added, and JSON and YAML carry
// non-UTF-8 plaintext base64-encoded with encoding "base64".
func TestDEKTenant_DecryptPreservesBytes(t *testing.T) {
	type openedDoc struct {
		Plaintext string `json:"plaintext" yaml:"plaintext"`
		Encoding  string `json:"encoding" yaml:"encoding"`
		Version   uint64 `json:"version" yaml:"version"`
	}
	inputs := []struct {
		name   string
		data   []byte
		binary bool
	}{
		{name: "non-utf8", data: []byte{0xff, 0x00, 'a'}, binary: true},
		{name: "trailing-newline", data: []byte("line\n")},
		{name: "utf8-crlf-newlines", data: []byte("café\r\n\n")},
	}
	outputs := []string{"default", "table", "json", "yaml"}

	for _, in := range inputs {
		for _, output := range outputs {
			t.Run(in.name+"/"+output, func(t *testing.T) {
				fc := &fakeTenantDEKClient{}
				withFakeTenantDEK(t, fc, nil)

				path := filepath.Join(t.TempDir(), "p")
				require.NoError(t, os.WriteFile(path, in.data, 0o600))
				_, err := runDEKTenantCLI(t, "encrypt", "--plaintext-file", path)
				require.NoError(t, err)
				require.Len(t, fc.encryptReqs, 1)
				sent := append([]byte(nil), fc.encryptReqs[0].Plaintext...)
				require.Equal(t, in.data, sent)

				fc.plaintext = sent
				ct := base64.StdEncoding.EncodeToString(append([]byte("ct:"), in.data...))
				args := []string{"decrypt", "--ciphertext", ct}
				if output != "default" {
					args = append(args, "--output", output)
				}
				out, err := runDEKTenantCLI(t, args...)
				require.NoError(t, err)

				switch output {
				case "default", "table":
					assert.Equal(t, in.data, []byte(out))
					return
				}
				var doc openedDoc
				if output == "json" {
					require.NoError(t, json.Unmarshal([]byte(out), &doc))
				} else {
					require.NoError(t, yaml.Unmarshal([]byte(out), &doc))
				}
				assert.Equal(t, uint64(1), doc.Version)
				if in.binary {
					assert.Equal(t, "base64", doc.Encoding)
					got, err := base64.StdEncoding.DecodeString(doc.Plaintext)
					require.NoError(t, err)
					assert.Equal(t, in.data, got)
					return
				}
				assert.Empty(t, doc.Encoding)
				assert.Equal(t, string(in.data), doc.Plaintext)
			})
		}
	}
}

// TestDEKTenant_InvalidOutputMakesNoCall pins that an invalid --output is
// refused before the service is called, so a rotate or retire never runs
// only to fail at printing.
func TestDEKTenant_InvalidOutputMakesNoCall(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "status", args: []string{"status"}},
		{name: "rotate", args: []string{"rotate"}},
		{name: "retire", args: []string{"retire", "--version", "2"}},
		{name: "encrypt", args: []string{"encrypt", "--plaintext", "x"}},
		{name: "decrypt", args: []string{"decrypt", "--ciphertext", "Y3Q6eA=="}},
		{name: "rewrap", args: []string{"rewrap", "--ciphertext", "Y3Q6eA=="}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeTenantDEKClient{resp: tenantDEKResp(1)}
			withFakeTenantDEK(t, fc, nil)

			_, err := runDEKTenantCLI(t, append(tc.args, "--output", "bogus")...)
			require.Error(t, err)
			assert.Empty(t, fc.calls)
		})
	}
}

// TestDEKTenant_EmbeddedRefusesCiphertextVerbs pins that encrypt and rewrap
// refuse the embedded transport, whose keyring is discarded on exit, before
// any client is built.
func TestDEKTenant_EmbeddedRefusesCiphertextVerbs(t *testing.T) {
	origTransport := transport
	transport = "embedded"
	t.Cleanup(func() { transport = origTransport })

	origFactory := sdkTenantDEKClientFactory
	sdkTenantDEKClientFactory = func() (quicbaas.QRDBDEKClient, error) {
		t.Error("the client factory must not run on the embedded transport")
		return nil, nil
	}
	t.Cleanup(func() { sdkTenantDEKClientFactory = origFactory })

	cases := []struct {
		verb string
		args []string
	}{
		{verb: "encrypt", args: []string{"encrypt", "--plaintext", "x"}},
		{verb: "rewrap", args: []string{"rewrap", "--ciphertext", "Y3Q6eA=="}},
	}
	for _, tc := range cases {
		t.Run(tc.verb, func(t *testing.T) {
			_, err := runDEKTenantCLI(t, tc.args...)
			var refused *DEKTenantEmbeddedRefusedError
			require.True(t, errors.As(err, &refused), "got %v", err)
			assert.Equal(t, tc.verb, refused.Verb)
		})
	}
}

// TestDEKTenant_CiphertextSources pins that decrypt and rewrap take a
// ciphertext too long for the command line from a file or stdin.
func TestDEKTenant_CiphertextSources(t *testing.T) {
	ct := bytes.Repeat([]byte{0xa5}, 200000)
	encoded := base64.StdEncoding.EncodeToString(ct) + "\n"
	writeCT := func(t *testing.T) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "ct")
		require.NoError(t, os.WriteFile(path, []byte(encoded), 0o600))
		return path
	}

	t.Run("decrypt --ciphertext-file sends the file's ciphertext", func(t *testing.T) {
		fc := &fakeTenantDEKClient{plaintext: []byte("p")}
		withFakeTenantDEK(t, fc, nil)
		_, err := runDEKTenantCLI(t, "decrypt", "--ciphertext-file", writeCT(t))
		require.NoError(t, err)
		require.Len(t, fc.decryptReqs, 1)
		assert.Equal(t, ct, fc.decryptReqs[0].Ciphertext)
	})

	t.Run("rewrap --ciphertext-stdin sends the stdin ciphertext", func(t *testing.T) {
		fc := &fakeTenantDEKClient{}
		withFakeTenantDEK(t, fc, nil)
		_, err := runDEKTenantCLIWithStdin(t, encoded, "rewrap", "--ciphertext-stdin")
		require.NoError(t, err)
		require.Len(t, fc.rewrapReqs, 1)
		assert.Equal(t, ct, fc.rewrapReqs[0].Ciphertext)
	})

	t.Run("two ciphertext sources are refused", func(t *testing.T) {
		fc := &fakeTenantDEKClient{}
		withFakeTenantDEK(t, fc, nil)
		_, err := runDEKTenantCLI(t, "decrypt", "--ciphertext", "Y3Q6eA==", "--ciphertext-file", writeCT(t))
		require.Error(t, err)
		assert.Empty(t, fc.calls)
	})

	t.Run("no ciphertext source is refused and names every flag", func(t *testing.T) {
		fc := &fakeTenantDEKClient{}
		withFakeTenantDEK(t, fc, nil)
		_, err := runDEKTenantCLI(t, "rewrap")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--ciphertext-file")
		assert.Empty(t, fc.calls)
	})

	t.Run("a missing --ciphertext-file is refused", func(t *testing.T) {
		fc := &fakeTenantDEKClient{}
		withFakeTenantDEK(t, fc, nil)
		_, err := runDEKTenantCLI(t, "decrypt", "--ciphertext-file", filepath.Join(t.TempDir(), "missing"))
		require.Error(t, err)
		assert.Empty(t, fc.calls)
	})
}

func withFakeTenantDEK(t *testing.T, fc *fakeTenantDEKClient, factoryErr error) {
	t.Helper()
	origFactory := sdkTenantDEKClientFactory
	origTimeout := globalTimeout
	origOutput := dekOutputFmt

	sdkTenantDEKClientFactory = func() (quicbaas.QRDBDEKClient, error) {
		if factoryErr != nil {
			return nil, factoryErr
		}
		return fc, nil
	}
	if globalTimeout == 0 {
		globalTimeout = 5 * time.Second
	}

	t.Cleanup(func() {
		sdkTenantDEKClientFactory = origFactory
		globalTimeout = origTimeout
		dekOutputFmt = origOutput
		dekTenantRetireVersion = 0
		dekTenantPlaintext = ""
		dekTenantPlaintextStdin = false
		dekTenantPlaintextFile = ""
		dekTenantCiphertext = ""
		dekTenantCiphertextStdin = false
		dekTenantCiphertextFile = ""
		dekTenantAAD = ""
	})
}

func runDEKTenantCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newDEKCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs(append([]string{"tenant"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

// runDEKTenantCLIWithStdin is runDEKTenantCLI with stdin as the command's
// standard input.
func runDEKTenantCLIWithStdin(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	cmd := newDEKCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(append([]string{"tenant"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

// TestDEKTenantDecrypt_WipesPlaintextAfterPrinting checks decrypt prints the
// plaintext and then zeroes the response's plaintext bytes.
func TestDEKTenantDecrypt_WipesPlaintextAfterPrinting(t *testing.T) {
	plaintext := []byte("card 4111 1111")
	fc := &fakeTenantDEKClient{plaintext: plaintext}
	withFakeTenantDEK(t, fc, nil)

	out, err := runDEKTenantCLI(t, "decrypt", "--ciphertext", "Y3Q6eA==")
	require.NoError(t, err)
	assert.Contains(t, out, "card 4111 1111")
	assert.Equal(t, make([]byte, len(plaintext)), plaintext,
		"the plaintext must be wiped after it is printed")
}

// dekTenantStdin returns a pointer to s, for a table case's stdin.
func dekTenantStdin(s string) *string { return &s }

func tenantDEKResp(current uint64) *qrdbtransport.TenantDEKStatusResponse {
	created := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	retired := created.Add(time.Hour)
	resp := &qrdbtransport.TenantDEKStatusResponse{
		TenantID:       "acme",
		Algorithm:      "AES-256-GCM",
		CurrentVersion: current,
	}
	for v := uint64(1); v <= current; v++ {
		ver := qrdbtransport.TenantDEKVersion{Version: v, CreatedAt: created}
		if v < current {
			ver.RetiredAt = &retired
		}
		resp.Versions = append(resp.Versions, ver)
	}
	return resp
}

func TestDEKTenant_Verbs(t *testing.T) {
	clientErr := errors.New("keyring unavailable")
	factoryErr := errors.New("no active context")

	tests := []struct {
		name       string
		args       []string
		resp       *qrdbtransport.TenantDEKStatusResponse
		clientErr  error
		factoryErr error
		wantCalls  []string
		wantErr    string
		check      func(t *testing.T, out string, fc *fakeTenantDEKClient)
	}{
		{
			name:      "status prints json with tenant and versions",
			args:      []string{"status", "--output", "json"},
			resp:      tenantDEKResp(2),
			wantCalls: []string{"status"},
			check: func(t *testing.T, out string, _ *fakeTenantDEKClient) {
				var got qrdbtransport.TenantDEKStatusResponse
				require.NoError(t, json.Unmarshal([]byte(out), &got))
				assert.Equal(t, "acme", got.TenantID)
				assert.Equal(t, uint64(2), got.CurrentVersion)
				require.Len(t, got.Versions, 2)
				assert.NotNil(t, got.Versions[0].RetiredAt)
				assert.Nil(t, got.Versions[1].RetiredAt)
			},
		},
		{
			name:      "status prints the table",
			args:      []string{"status"},
			resp:      tenantDEKResp(2),
			wantCalls: []string{"status"},
			check: func(t *testing.T, out string, _ *fakeTenantDEKClient) {
				assert.Contains(t, out, "acme")
				assert.Contains(t, out, "AES-256-GCM")
				assert.Contains(t, out, "2026-11-01T01:00:00Z")
				assert.Contains(t, out, "-")
			},
		},
		{
			name:      "rotate prints the new current version",
			args:      []string{"rotate", "--output", "yaml"},
			resp:      tenantDEKResp(3),
			wantCalls: []string{"rotate"},
			check: func(t *testing.T, out string, _ *fakeTenantDEKClient) {
				assert.Contains(t, out, "currentversion: 3")
			},
		},
		{
			name:      "retire sends the version",
			args:      []string{"retire", "--version", "3"},
			resp:      tenantDEKResp(4),
			wantCalls: []string{"retire"},
			check: func(t *testing.T, _ string, fc *fakeTenantDEKClient) {
				require.Len(t, fc.retireReqs, 1)
				assert.Equal(t, uint64(3), fc.retireReqs[0].Version)
			},
		},
		{
			name:    "retire without --version fails before any call",
			args:    []string{"retire"},
			wantErr: "version",
		},
		{
			name:    "retire with --version 0 fails before any call",
			args:    []string{"retire", "--version", "0"},
			wantErr: "version",
		},
		{
			name:      "client error surfaces wrapped",
			args:      []string{"rotate"},
			clientErr: clientErr,
			wantCalls: []string{"rotate"},
			wantErr:   "dek tenant rotate: keyring unavailable",
		},
		{
			name:       "factory error surfaces",
			args:       []string{"status"},
			factoryErr: factoryErr,
			wantErr:    "no active context",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeTenantDEKClient{resp: tc.resp, err: tc.clientErr}
			withFakeTenantDEK(t, fc, tc.factoryErr)

			out, err := runDEKTenantCLI(t, tc.args...)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				if tc.clientErr != nil {
					assert.ErrorIs(t, err, tc.clientErr)
				}
				if tc.factoryErr != nil {
					assert.ErrorIs(t, err, tc.factoryErr)
				}
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantCalls, fc.calls)
			for _, id := range fc.tenantIDs {
				assert.Empty(t, id, "the CLI must never name a tenant")
			}
			if tc.check != nil {
				tc.check(t, out, fc)
			}
		})
	}
}

func TestDEKTenant_VerbTree(t *testing.T) {
	cmd := newDEKTenantCommand()
	require.Equal(t, "tenant", cmd.Use)
	got := map[string]bool{}
	for _, c := range cmd.Commands() {
		got[c.Name()] = true
	}
	assert.Equal(t, map[string]bool{"status": true, "rotate": true, "retire": true, "encrypt": true, "decrypt": true, "rewrap": true}, got)
	assert.Nil(t, cmd.PersistentFlags().Lookup("tenant"))
}
