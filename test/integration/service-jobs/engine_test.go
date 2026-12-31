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

package servicejobs

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// engineScript is the container engine the node finds on its PATH. It keeps
// a directory per container and starts no process: a container is running
// until the second its plan gives, then exited with the code its plan gives.
// It records every command, and how many containers of a job were running
// when each of them started. A command it does not know fails, so a new use
// of the engine shows here rather than passing unseen.
const engineScript = `#!/bin/sh
S='@STATE@'
echo "$*" >> "$S/commands"
missing() { echo "Error: No such container: $1" >&2; exit 1; }
status() {
	[ -d "$S/containers/$1" ] || missing "$1"
	state=exited
	code=$(cat "$S/containers/$1/code")
	if [ "$(date +%s)" -lt "$(cat "$S/containers/$1/ends")" ]; then state=running; code=0; fi
}
last=
for a in "$@"; do last=$a; done
case "$1 $2" in
"version "*) exit 0 ;;
"pull "*) exit 0 ;;
"image inspect") echo "sha256:stub-image"; exit 0 ;;
"container inspect")
	status "$last"
	case "$4" in
	"{{.Id}}") echo "$last" ;;
	"{{.State.Status}} {{.State.ExitCode}}") echo "$state $code" ;;
	*) echo "stub engine: unknown format $4" >&2; exit 64 ;;
	esac
	exit 0 ;;
"inspect --format")
	status "$last"
	case "$3" in
	"{{.Image}}") echo "sha256:stub-image" ;;
	"{{.State.Running}}") if [ "$state" = running ]; then echo true; else echo false; fi ;;
	*) echo "stub engine: unknown format $3" >&2; exit 64 ;;
	esac
	exit 0 ;;
"stop "*)
	status "$last"
	if [ "$state" = running ]; then echo 137 > "$S/containers/$last/code"; echo 0 > "$S/containers/$last/ends"; fi
	exit 0 ;;
"rm "*)
	[ -d "$S/containers/$last" ] || missing "$last"
	rm -rf "$S/containers/$last"
	exit 0 ;;
"run "*) ;;
*) echo "stub engine: unknown command $*" >&2; exit 64 ;;
esac

name=
job=
while [ $# -gt 0 ]; do
	case "$1" in
	--name) name=$2; shift ;;
	--label) shift ;;
	registry.example.internal/*) job=${1#registry.example.internal/}; job=${job%%@*} ;;
	esac
	shift
done
if [ -z "$name" ] || [ ! -f "$S/plans/$job" ]; then echo "stub engine: no plan for job '$job'" >&2; exit 64; fi
n=1
until mkdir "$S/launches/$job.$n" 2>/dev/null; do
	n=$((n+1))
	[ "$n" -le 1000 ] || exit 64
done
plan=$(sed -n "${n}p" "$S/plans/$job")
[ -n "$plan" ] || plan=$(tail -n 1 "$S/plans/$job")
new="$S/launches/$job.$n/container"
mkdir "$new"
echo "$job" > "$new/job"
echo "${plan#* }" > "$new/code"
echo $(( $(date +%s) + ${plan% *} )) > "$new/ends"
mv "$new" "$S/containers/$name"
active=0
for c in "$S"/containers/*; do
	[ "$(cat "$c/job" 2>/dev/null)" = "$job" ] || continue
	[ "$(date +%s)" -lt "$(cat "$c/ends")" ] && active=$((active+1))
done
echo "$active" >> "$S/active/$job"
echo "$name"
`

// stubEngine is the state directory engineScript works on.
type stubEngine struct{ state string }

// installStubEngine writes the engine under dir as the command docker and
// puts it first on this process's PATH, before the node looks for one.
func installStubEngine(dir string) (*stubEngine, error) {
	e := &stubEngine{state: filepath.Join(dir, "engine")}
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{bin, e.path("containers"), e.path("launches"), e.path("plans"), e.path("active")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	script := strings.ReplaceAll(engineScript, "@STATE@", e.state)
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o700); err != nil { //nolint:gosec // the node executes it
		return nil, err
	}
	return e, os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func (e *stubEngine) path(elem ...string) string {
	return filepath.Join(append([]string{e.state}, elem...)...)
}

// instance is how one container of a job behaves: it runs for seconds, then
// exits with code.
type instance struct{ seconds, code int }

// plan sets how the containers of job behave in the order they start; the
// last entry repeats.
func (e *stubEngine) plan(t *testing.T, job string, instances ...instance) {
	t.Helper()
	var b strings.Builder
	for _, in := range instances {
		fmt.Fprintf(&b, "%d %d\n", in.seconds, in.code)
	}
	require.NoError(t, os.WriteFile(e.path("plans", job), []byte(b.String()), 0o600))
}

// active answers, for each container of job started so far, how many of the
// job's containers were running once it had started.
func (e *stubEngine) active(t *testing.T, job string) []int {
	t.Helper()
	data, err := os.ReadFile(e.path("active", job))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var out []int
	for _, line := range strings.Fields(string(data)) {
		n, err := strconv.Atoi(line)
		require.NoError(t, err)
		out = append(out, n)
	}
	return out
}
