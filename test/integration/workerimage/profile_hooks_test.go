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

//go:build integration

package workerimage_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	softwarefactoryworker "github.com/jeremyhahn/go-quicbaas/deployments/agents/software-factory-worker"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// hooksDockerfile is a small image of what the hooks run on. Its gitleaks is a
// STAND-IN, in this test only: the real one would be a download CI does not
// already make for these tests. It reports the shape of token the credentials
// probe plants, and the probe of the built worker image (make
// test-worker-image) runs the real scanner.
const hooksDockerfile = `FROM alpine:3.21
RUN apk add --no-cache bash coreutils git jq
COPY --chmod=0755 <<'STAND_IN' /usr/local/bin/gitleaks
#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in --report-path) report=$2;; --log-opts=*) opts=${1#--log-opts=};; esac
  shift
done
git log -p $opts | grep -q 'gh[p]_[0-9a-f]\{36\}' || exit 0
echo '[{"File":"src/notes.txt","StartLine":1,"RuleID":"stand-in"}]' > "$report"
exit 1
STAND_IN
RUN git config --system transfer.credentialsInUrl die
RUN mkdir -p /etc/quicbaas/gitleaks && touch /etc/quicbaas/gitleaks/gitleaks.toml /etc/quicbaas/gitleaks/.gitleaksignore
`

// hookInstructions are the worker image's own instructions that install the
// hooks, from the first script to the check of git's system configuration.
func hookInstructions(t *testing.T) string {
	t.Helper()
	const first = "COPY --chown=root:root --chmod=0555 <<'END_COMMON' "
	const last = "    if git config --system --get core.hooksPath; then exit 1; fi\n"
	dockerfile := string(softwarefactoryworker.Dockerfile)
	require.Equal(t, 1, strings.Count(dockerfile, first))
	require.Equal(t, 1, strings.Count(dockerfile, last))
	_, rest, _ := strings.Cut(dockerfile, first)
	block, _, found := strings.Cut(rest, last)
	require.True(t, found, "the hooks' instructions end before they start")
	return first + block + last
}

// TestWorkerImage_ProfileHooksHold installs the hooks as the worker image does
// and runs the image gate's own probes of them in a real container, as a uid
// that is not root: a protected-path edit, a commit with a planted credential,
// an unformatted edit and a bug fix's edit of a base test are each refused, and
// the uid cannot change the hooks. The control runs as root, where the
// read-only probe must fail.
func TestWorkerImage_ProfileHooksHold(t *testing.T) {
	rt := engine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	const local = "quicbaas-worker-image-it:profile-hooks"
	id, err := rt.BuildImage(ctx, &orchestration.ImageBuildSpec{
		Dockerfile: []byte(hooksDockerfile + hookInstructions(t)), Tags: []string{local}})
	require.NoError(t, err, dockerOutput(err))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		rt.ReleaseImage(ctx, id)
	})
	removeImages(t, local)

	run := func(t *testing.T, user, script string) *orchestration.ExecResult {
		t.Helper()
		result, err := rt.RunImage(ctx, &orchestration.ImageRunSpec{
			Image: id, User: user, NetworkNone: true, Env: map[string]string{"HOME": "/tmp"},
			Command: []string{"sh", "-lec", script},
		})
		require.NoError(t, err)
		return result
	}

	probes := map[string]string{}
	for _, probe := range softwarefactoryworker.Probes() {
		probes[probe.Name] = probe.Script
	}
	const readOnly = "the worker's uid cannot change its hooks"
	names := []string{
		"the protected-paths hook refuses a change to a protected path",
		"the credentials hook refuses a planted credential",
		"the format-lint hook refuses an unformatted change and a lint failure",
		"the tests-locked hook refuses a bug fix that edits a base test",
		readOnly,
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			require.NotEmpty(t, probes[name], "the image gate has no such probe")
			result := run(t, "1001:1001", probes[name])
			require.Zero(t, result.ExitCode, "%s%s", result.Stdout, result.Stderr)
		})
	}
	t.Run("root can change the hooks", func(t *testing.T) {
		result := run(t, "0:0", probes[readOnly])
		require.NotZero(t, result.ExitCode)
		require.Contains(t, result.Stdout, "uid 0 can write ")
	})
}
