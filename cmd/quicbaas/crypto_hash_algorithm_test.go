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

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/service"
)

// knownHashNames pairs every hash name the crypto commands accept with the
// algorithm the client must receive for it.
var knownHashNames = []struct {
	name string
	want service.HashAlgorithm
}{
	{"SHA256", service.HashAlgSHA256},
	{"SHA384", service.HashAlgSHA384},
	{"SHA512", service.HashAlgSHA512},
	{"SHA3-256", service.HashAlgSHA3_256},
	{"SHA3-384", service.HashAlgSHA3_384},
	{"SHA3-512", service.HashAlgSHA3_512},
	{"BLAKE2B-256", service.HashAlgBLAKE2b256},
	{"BLAKE2B-512", service.HashAlgBLAKE2b512},
}

// hashCommandCases lists the crypto commands that take --algorithm, each with
// its other required arguments.
var hashCommandCases = []struct {
	name string
	cmd  func() *cobra.Command
	args []string
}{
	{"sign", newCryptoSignCommand, []string{"signing-key", "--data", "message"}},
	{"verify", newCryptoVerifyCommand, []string{"signing-key", "--data", "message",
		"--signature", base64.StdEncoding.EncodeToString([]byte("signature"))}},
	{"hash", newCryptoHashCommand, []string{"--data", "message"}},
}

// runHashCommand runs cmd with algorithm. It returns the hash algorithm the
// client received, whether a client was built, and the command's error; the
// client answers every call with a "reached the client" error.
func runHashCommand(t *testing.T, cmd *cobra.Command, args []string, algorithm string) (service.HashAlgorithm, bool, error) {
	t.Helper()
	origFactory := cryptoClientFactory
	defer func() { cryptoClientFactory = origFactory }()

	var got service.HashAlgorithm
	built := false
	cryptoClientFactory = func() (CryptoClient, error) {
		built = true
		reached := errors.NotImplemented("crypto.test", "reached the client")
		return &MockCryptoClient{
			KMSSignFunc: func(_ context.Context, req *service.SignRequest) (*service.SignResponse, error) {
				got = req.HashAlgorithm
				return nil, reached
			},
			KMSVerifyFunc: func(_ context.Context, req *service.VerifyRequest) (*service.VerifyResponse, error) {
				got = req.HashAlgorithm
				return nil, reached
			},
			KMSHashFunc: func(_ context.Context, req *service.HashRequest) (*service.HashResponse, error) {
				got = req.Algorithm
				return nil, reached
			},
		}, nil
	}

	cmd.SetArgs(append(append([]string{}, args...), "--algorithm", algorithm))
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	return got, built, err
}

// TestCryptoCommands_RefuseUnknownHash checks that sign, verify and hash
// refuse an unknown --algorithm before any client is built, all with the same
// text, which lists the known names.
func TestCryptoCommands_RefuseUnknownHash(t *testing.T) {
	for _, algorithm := range []string{"SHA1", ""} {
		var texts []string
		for _, tc := range hashCommandCases {
			t.Run(tc.name+"/"+algorithm, func(t *testing.T) {
				_, built, err := runHashCommand(t, tc.cmd(), tc.args, algorithm)
				require.Error(t, err)
				assert.False(t, built, "no client may be built for an unknown hash")
				assert.Contains(t, err.Error(), `unsupported hash algorithm "`+algorithm+`"`)
				for _, known := range knownHashNames {
					assert.Contains(t, err.Error(), known.name)
				}
				texts = append(texts, err.Error())
			})
		}
		for _, text := range texts {
			assert.Equal(t, texts[0], text, "the commands must share one text")
		}
	}
}

// TestCryptoCommands_AcceptKnownHash checks that each known name, in any
// case, reaches the client of each command as its own algorithm.
func TestCryptoCommands_AcceptKnownHash(t *testing.T) {
	for _, tc := range hashCommandCases {
		for _, known := range knownHashNames {
			for _, algorithm := range []string{known.name, strings.ToLower(known.name)} {
				t.Run(tc.name+"/"+algorithm, func(t *testing.T) {
					got, built, err := runHashCommand(t, tc.cmd(), tc.args, algorithm)
					require.Error(t, err)
					assert.Contains(t, err.Error(), "reached the client")
					assert.True(t, built)
					assert.Equal(t, known.want, got)
				})
			}
		}
	}
}

// TestCryptoCommands_HelpNamesKnownHashes checks that the --algorithm help of
// each command names every hash the command accepts.
func TestCryptoCommands_HelpNamesKnownHashes(t *testing.T) {
	for _, tc := range hashCommandCases {
		t.Run(tc.name, func(t *testing.T) {
			flag := tc.cmd().Flags().Lookup("algorithm")
			require.NotNil(t, flag)
			for _, known := range knownHashNames {
				assert.Contains(t, flag.Usage, known.name)
			}
		})
	}
}
