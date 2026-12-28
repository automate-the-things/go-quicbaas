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

package buildgates

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	entrypointPassphrase = "stand-in-passphrase"
	entrypointRefusal    = "Error: init: invalid member in shard 1: one keypair cannot be two members of a shard"

	// The two texts of init the entrypoint reads.
	entrypointBarrierText = "barrier initialized strategy=passphrase"
	entrypointRefusalText = "one keypair cannot be two members of a shard"
)

// standInDaemon plays quicbaasd: each call appends its command to $CALLS. init
// writes a barrier unless INIT_BARRIER is "no" and logs it as INIT_LOG, prints a
// credential and INIT_ERROR, and exits with INIT_EXIT. Any other command records its
// environment and arguments.
const standInDaemon = `#!/bin/sh
echo "$1" >>"$CALLS"
if [ "$1" = init ]; then
	echo "$*" >"$CALLS.init"
	echo "${QUICBAAS_RAFT_MEMBER_IDENTITIES:-}" >"$CALLS.identities"
	if [ "${INIT_BARRIER:-yes}" = yes ]; then
		mkdir -p "$QUICBAAS_STORAGE_DATA_DIR/seal"
		echo barrier >"$QUICBAAS_STORAGE_DATA_DIR/seal/000002.log"
		echo "INFO ${INIT_LOG:-barrier initialized strategy=passphrase} hardware_backed=false"
	fi
	echo "recovery-key-stand-in"
	[ -z "${INIT_ERROR:-}" ] || echo "$INIT_ERROR"
	exit "${INIT_EXIT:-0}"
fi
env >"$CALLS.env"
echo "$*" >"$CALLS.args"
`

type entrypointRun struct {
	t       *testing.T
	daemon  string
	dataDir string
	calls   string
}

func newEntrypointRun(t *testing.T) *entrypointRun {
	t.Helper()
	dir := t.TempDir()
	r := &entrypointRun{
		t:       t,
		daemon:  filepath.Join(dir, "quicbaasd"),
		dataDir: filepath.Join(dir, "data"),
		calls:   filepath.Join(dir, "calls"),
	}
	require.NoError(t, os.WriteFile(r.daemon, []byte(standInDaemon), 0o700))
	require.NoError(t, os.Mkdir(r.dataDir, 0o700))
	return r
}

// start runs the entrypoint as a container start does and returns its output.
func (r *entrypointRun) start(env ...string) (string, error) {
	r.t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "integration", "node-entrypoint.sh"))
	require.NoError(r.t, err)
	cmd := exec.Command("sh", script, r.daemon, "node", "--config", "/stub/quicbaas.yaml")
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"), "TMPDIR=" + r.t.TempDir(), "CALLS=" + r.calls,
		"QUICBAAS_STORAGE_DATA_DIR=" + r.dataDir,
	}, env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *entrypointRun) read(suffix string) string {
	r.t.Helper()
	b, err := os.ReadFile(r.calls + suffix)
	require.NoError(r.t, err)
	return strings.TrimSpace(string(b))
}

// An empty directory is initialised once, before the daemon starts; a restart
// keeps the barrier. The daemon gets no passphrase, and no output shows one or
// what init printed.
func TestNodeEntrypoint_InitialisesAnEmptyDataDirectoryOnce(t *testing.T) {
	r := newEntrypointRun(t)
	pass := "QUICBAAS_TEST_SEAL_PASSPHRASE=" + entrypointPassphrase

	out, err := r.start(pass)
	require.NoError(t, err, out)
	assert.Equal(t, "init\nnode", r.read(""))
	assert.Contains(t, r.read(".init"), "--config /stub/quicbaas.yaml --barrier-strategy passphrase")
	assert.Equal(t, "node --config /stub/quicbaas.yaml", r.read(".args"))

	again, err := r.start(pass)
	require.NoError(t, err, again)
	assert.Equal(t, "init\nnode\nnode", r.read(""), "a restart must not initialise again")

	for name, text := range map[string]string{"first output": out, "second output": again, "daemon environment": r.read(".env")} {
		assert.NotContains(t, text, entrypointPassphrase, name)
		assert.NotContains(t, text, "recovery-key-stand-in", name)
	}
	assert.NotContains(t, r.read(".env"), "QUICBAAS_TEST_SEAL_PASSPHRASE")
}

// Without the harness's passphrase nothing is initialised.
func TestNodeEntrypoint_NoPassphraseNoInit(t *testing.T) {
	r := newEntrypointRun(t)
	out, err := r.start()
	require.NoError(t, err, out)
	assert.Equal(t, "node", r.read(""))
}

// A cluster member's init refuses the member list it is given, after the barrier
// and before any Raft state. That refusal, with the barrier, lets the daemon
// start, and the daemon does not get the init's member list.
func TestNodeEntrypoint_ClusterMemberStopsAfterTheBarrier(t *testing.T) {
	r := newEntrypointRun(t)
	out, err := r.start("QUICBAAS_TEST_SEAL_PASSPHRASE="+entrypointPassphrase, "QUICBAAS_CERT_DIR="+r.dataDir,
		"QUICBAAS_RAFT_NODE_ID=1", "QUICBAAS_RAFT_JOIN_ADDRESSES=1=a:1,2=b:2,3=c:3",
		"INIT_EXIT=1", "INIT_ERROR="+entrypointRefusal)
	require.NoError(t, err, out)
	assert.Equal(t, "init\nnode", r.read(""))
	nobody := "spki:" + strings.Repeat("0", 64)
	assert.Equal(t, "2="+nobody+",3="+nobody, r.read(".identities"))
	assert.NotContains(t, r.read(".env"), nobody)
}

// A failed init ends the container with a message, and the daemon never starts.
// The message names each text the entrypoint did not find, so a daemon that
// words one of them another way is told apart from a barrier that was not made.
func TestNodeEntrypoint_FailedInitEndsTheContainer(t *testing.T) {
	cluster := []string{"QUICBAAS_RAFT_NODE_ID=1", "QUICBAAS_RAFT_JOIN_ADDRESSES=1=a:1,2=b:2,3=c:3"}
	for name, tc := range map[string]struct {
		env     []string
		missing []string
	}{
		"exit 1 with a barrier and another error": {
			append([]string{"INIT_EXIT=1", "INIT_ERROR=Error: init: stand-in failure"}, cluster...),
			[]string{entrypointRefusalText},
		},
		"the member refusal without a barrier": {
			append([]string{"INIT_EXIT=1", "INIT_BARRIER=no", "INIT_ERROR=" + entrypointRefusal}, cluster...),
			[]string{entrypointBarrierText},
		},
		"exit 0 without a barrier": {[]string{"INIT_BARRIER=no"}, []string{entrypointBarrierText}},
		"a changed barrier text": {
			append([]string{"INIT_EXIT=1", "INIT_LOG=barrier ready strategy=passphrase", "INIT_ERROR=" + entrypointRefusal}, cluster...),
			[]string{entrypointBarrierText},
		},
		"a changed refusal text": {
			append([]string{"INIT_EXIT=1", "INIT_ERROR=Error: init: a keypair is used twice in a shard"}, cluster...),
			[]string{entrypointRefusalText},
		},
		"both texts changed": {
			append([]string{"INIT_EXIT=1", "INIT_LOG=barrier ready", "INIT_ERROR=Error: init: a keypair is used twice"}, cluster...),
			[]string{entrypointBarrierText, entrypointRefusalText},
		},
		"another exit code with both texts": {
			append([]string{"INIT_EXIT=2", "INIT_ERROR=" + entrypointRefusal}, cluster...), nil,
		},
		"exit 1 of a node with no peers": {[]string{"INIT_EXIT=1", "INIT_ERROR=" + entrypointRefusal}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := newEntrypointRun(t)
			out, err := r.start(append(tc.env, "QUICBAAS_CERT_DIR="+r.dataDir, "QUICBAAS_TEST_SEAL_PASSPHRASE="+entrypointPassphrase)...)
			require.Error(t, err)
			assert.Equal(t, "init", r.read(""), "the daemon must not start")
			assert.Contains(t, out, "quicbaasd init did not initialise the barrier in "+r.dataDir)
			for _, text := range []string{entrypointBarrierText, entrypointRefusalText} {
				named := strings.Contains(out, "'"+text+"'")
				assert.Equal(t, slices.Contains(tc.missing, text), named, "the message on %q: %s", text, out)
			}
			assert.NotContains(t, out, "recovery-key-stand-in")
			assert.NotContains(t, out, entrypointPassphrase)
		})
	}
}
