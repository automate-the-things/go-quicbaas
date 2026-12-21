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
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

func clearPINEnv(t *testing.T) {
	t.Helper()
	for _, e := range []string{soPINEnv, userPINEnv, barrierSOPINEnv, barrierPassphraseEnv} {
		t.Setenv(e, "")
	}
}

func writePINFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	return p
}

func runInitInitialize(t *testing.T, stdin string, args ...string) (*fakeCeremonyClient, error) {
	t.Helper()
	fc := &fakeCeremonyClient{}
	t.Cleanup(withFakeCeremony(fc))
	t.Cleanup(resetInitCeremonyFlags)
	resetInitCeremonyFlags()
	cmd := newInitInitializeCommand()
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(stdin))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	return fc, cmd.Execute()
}

// TestInitInitialize_PINsFromFiles is #226: both PINs reach the request with
// no secret on argv — one PIN from a file, one from stdin.
func TestInitInitialize_PINsFromFiles(t *testing.T) {
	clearPINEnv(t)
	so := writePINFile(t, "so.pin", "SO123\n")
	fc, err := runInitInitialize(t, "USR123\n", "--so-pin-file", so, "--user-pin-file", "-")
	require.NoError(t, err)
	require.NotNil(t, fc.lastInitializeReq)
	assert.Equal(t, "SO123", string(fc.lastInitializeReq.SOPin))
	assert.Equal(t, "USR123", string(fc.lastInitializeReq.UserPin))
}

// TestInitInitialize_PINsFromEnv adopts the variables quicbaasd init reads.
func TestInitInitialize_PINsFromEnv(t *testing.T) {
	clearPINEnv(t)
	t.Setenv(soPINEnv, "envso")
	t.Setenv(userPINEnv, "envuser")
	fc, err := runInitInitialize(t, "", "--so-pin", "argv")
	require.NoError(t, err)
	require.NotNil(t, fc.lastInitializeReq)
	assert.Equal(t, "envso", string(fc.lastInitializeReq.SOPin), "env wins over argv")
	assert.Equal(t, "envuser", string(fc.lastInitializeReq.UserPin))
}

// TestInitInitialize_OneStdinClaim refuses two secrets on the one stdin.
func TestInitInitialize_OneStdinClaim(t *testing.T) {
	clearPINEnv(t)
	fc, err := runInitInitialize(t, "pp\n",
		"--so-pin-file", "-", "--user-pin-file", "-")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "both read standard input")
	assert.Nil(t, fc.lastInitializeReq)
}

// TestResolvePINs_PassphraseStdinClaimsStdin: a verb that takes both a
// passphrase and PINs refuses a PIN file of "-" once --passphrase-stdin has
// claimed standard input.
func TestResolvePINs_PassphraseStdinClaimsStdin(t *testing.T) {
	clearPINEnv(t)
	cmd := &cobra.Command{Use: "t"}
	var pp, so, user string
	addPassphraseFlags(cmd, &pp, "passphrase")
	addPINFlags(cmd, "", soPINInput(&so), userPINInput(&user))
	require.NoError(t, cmd.Flags().Set(passphraseStdinFlag, "true"))
	require.NoError(t, cmd.Flags().Set(soPINFileFlag, "-"))
	user = "u"
	cmd.SetIn(strings.NewReader("pp\n"))
	_, release, err := resolvePINs(cmd, "t", soPINInput(&so), userPINInput(&user))
	require.Error(t, err)
	assert.NotPanics(t, release)
	assert.Contains(t, err.Error(), "both read standard input")
}

func TestInitInitialize_EmptyPINFile(t *testing.T) {
	clearPINEnv(t)
	fc, err := runInitInitialize(t, "",
		"--so-pin-file", writePINFile(t, "e", ""), "--user-pin", "u")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--so-pin-file is empty")
	assert.Nil(t, fc.lastInitializeReq)
}

// TestInitInitialize_EmptyPINFilePathIsRefused: a typed --so-pin-file with an
// empty path is an operator error, not a request to fall back to the
// environment or argv.
func TestInitInitialize_EmptyPINFilePathIsRefused(t *testing.T) {
	clearPINEnv(t)
	t.Setenv(soPINEnv, "envso")
	fc, err := runInitInitialize(t, "",
		"--so-pin-file", "", "--user-pin", "u")
	require.Error(t, err)
	var qbErr *dberrors.QBError
	require.ErrorAs(t, err, &qbErr)
	assert.Equal(t, dberrors.ErrInvalidInput, qbErr.Code)
	assert.Contains(t, err.Error(), "--so-pin-file is empty")
	assert.Nil(t, fc.lastInitializeReq, "initialize was sent despite the empty --so-pin-file")
}

// TestResolvePINs_NoGlobalHoldsAPIN checks that the PIN is handed only to
// the request literal: no package global keeps a string copy of it after the
// command, whether it came from a file, stdin or argv.
func TestResolvePINs_NoGlobalHoldsAPIN(t *testing.T) {
	clearPINEnv(t)

	fc, err := runInitInitialize(t, "USR123\n",
		"--so-pin-file", writePINFile(t, "so.pin", "SO123\n"), "--user-pin-file", "-")
	require.NoError(t, err)
	require.NotNil(t, fc.lastInitializeReq)
	assert.Equal(t, "SO123", string(fc.lastInitializeReq.SOPin))
	assert.Equal(t, "USR123", string(fc.lastInitializeReq.UserPin))
	assert.Empty(t, initSOPin, "a package global still holds the SO PIN")
	assert.Empty(t, initUserPin, "a package global still holds the user PIN")

	fc, err = runInitInitialize(t, "", "--so-pin", "argvso", "--user-pin", "argvuser")
	require.NoError(t, err)
	require.NotNil(t, fc.lastInitializeReq)
	assert.Equal(t, "argvso", string(fc.lastInitializeReq.SOPin))
	assert.Equal(t, "argvuser", string(fc.lastInitializeReq.UserPin))
	assert.Empty(t, initSOPin, "the argv SO PIN is still held by its global")
	assert.Empty(t, initUserPin, "the argv user PIN is still held by its global")
}

// TestResolvePINs_ReleaseWipesThePINs checks that resolvePINs returns the
// PINs in protected memory, clears the argv targets, and that release()
// destroys the protected buffers; with no source an input has no PIN, and a
// failed resolve still clears the targets.
func TestResolvePINs_ReleaseWipesThePINs(t *testing.T) {
	clearPINEnv(t)
	defer resetBarrierFlags()

	cmd := &cobra.Command{Use: "t"}
	var so, user string
	addPINFlags(cmd, "", soPINInput(&so), userPINInput(&user))
	require.NoError(t, cmd.Flags().Set(soPINFileFlag, writePINFile(t, "so", "S1\n")))
	require.NoError(t, cmd.Flags().Set(userPINFileFlag, "-"))
	cmd.SetIn(strings.NewReader("U1\n"))
	pins, release, err := resolvePINs(cmd, "t", soPINInput(&so), userPINInput(&user))
	require.NoError(t, err)
	assert.True(t, pins.has(0) && pins.has(1))
	assert.Equal(t, "S1", string(pins.field(0)))
	assert.Equal(t, "U1", string(pins.field(1)))
	assert.True(t, so == "" && user == "", "an argv target still holds a PIN")
	release()
	assert.True(t, pins[0].Size() == 0 && pins[1].Size() == 0, "release left a PIN in protected memory")

	// No source: the input has no PIN.
	cmd2 := &cobra.Command{Use: "t"}
	addPINFlags(cmd2, "", soPINInput(&so))
	pins2, release2, err := resolvePINs(cmd2, "t", soPINInput(&so))
	require.NoError(t, err)
	defer release2()
	assert.False(t, pins2.has(0))
	assert.Equal(t, "", string(pins2.field(0)))

	// Failure: the SO PIN resolves, the user PIN file is empty.
	cmd3 := &cobra.Command{Use: "t"}
	addPINFlags(cmd3, "", soPINInput(&so), userPINInput(&user))
	require.NoError(t, cmd3.Flags().Set(soPINFileFlag, writePINFile(t, "so3", "S0\n")))
	require.NoError(t, cmd3.Flags().Set(userPINFileFlag, writePINFile(t, "user3", "")))
	so = "argvso"
	_, release3, err := resolvePINs(cmd3, "t", soPINInput(&so), userPINInput(&user))
	require.Error(t, err)
	assert.NotPanics(t, release3)
	assert.True(t, so == "" && user == "", "a failed resolve left a PIN in an argv target")
}

// TestPINVerbs_HaveFileFlags holds every PIN-bearing verb to the non-argv
// surface (#226): each PIN flag has its -file sibling.
func TestPINVerbs_HaveFileFlags(t *testing.T) {
	for name, c := range map[string]*cobra.Command{
		"barrier recovery generate": newBarrierRecoveryGenerateCommand(),
		"init initialize":           newInitInitializeCommand(),
		"init sign-csr":             newInitSignCSRCommand(),
	} {
		for _, pin := range []string{soPINFlag, userPINFlag} {
			if c.Flags().Lookup(pin) == nil {
				continue
			}
			assert.NotNil(t, c.Flags().Lookup(pin+"-file"), "%s: --%s has no -file path", name, pin)
		}
		assert.NotContains(t, c.Long, "--so-pin \"", name)
		assert.NotContains(t, c.Long, "--so-pin SO", name)
	}
}

// TestResolvePINs_GoQrdbRequestPINFieldsAreSecrets pins the upstream seam
// resolvedPINs.field exists for: every go-qrdb request PIN field the CLI
// fills is the transport's wipeable Secret, which each transport zeroes
// when the call returns. If go-qrdb changes that type, resolvedPINs.field
// must follow it.
func TestResolvePINs_GoQrdbRequestPINFieldsAreSecrets(t *testing.T) {
	secretType := reflect.TypeOf(qrdbtransport.Secret(nil))
	cases := []struct {
		req    any
		fields []string
	}{
		{qrdbtransport.BarrierGenerateRecoveryKeysRequest{}, []string{"SOPin"}},
		{qrdbtransport.SignCSRInitRequest{}, []string{"SOPin"}},
		{qrdbtransport.CeremonyInitializeRequest{}, []string{"SOPin", "UserPin"}},
	}
	for _, c := range cases {
		rt := reflect.TypeOf(c.req)
		for _, name := range c.fields {
			f, ok := rt.FieldByName(name)
			require.True(t, ok, "%s has no field %s", rt.Name(), name)
			assert.Equal(t, secretType, f.Type,
				"%s.%s is no longer the wipeable transport Secret; resolvedPINs.field must follow the new type", rt.Name(), name)
		}
	}
}
