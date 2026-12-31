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

package pluginset

import (
	stderrors "errors"
	"fmt"
	"strings"
	"testing"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

func TestNotCompiledError_AsFindsPluginAndTag(t *testing.T) {
	err := fmt.Errorf("dispatch: %w", NotCompiled("agents", "plugin_agents"))

	var nc *NotCompiledError
	if !stderrors.As(err, &nc) {
		t.Fatalf("errors.As did not find *NotCompiledError in %v", err)
	}
	if nc.Plugin != "agents" || nc.Tag != "plugin_agents" {
		t.Fatalf("got plugin %q tag %q, want agents and plugin_agents", nc.Plugin, nc.Tag)
	}
	if got := AsNotCompiled(err); got != nc {
		t.Fatalf("AsNotCompiled = %v, want %v", got, nc)
	}
}

func TestNotCompiledError_IsErrNotCompiled(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", NotCompiled("sdlc", "plugin_sdlc"))
	if !stderrors.Is(err, ErrNotCompiled) {
		t.Fatalf("errors.Is(%v, ErrNotCompiled) = false", err)
	}
	if stderrors.Is(stderrors.New("plugin not compiled in"), ErrNotCompiled) {
		t.Fatal("an unrelated error with the same text is ErrNotCompiled")
	}
}

func TestNotCompiledError_MessageNamesPluginAndTag(t *testing.T) {
	msg := NotCompiled("agents", "plugin_agents").Error()
	for _, want := range []string{`"agents"`, `"plugin_agents"`} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message %q does not name %s", msg, want)
		}
	}
}

func TestNotCompiledError_ErrorCodeIsNotImplemented(t *testing.T) {
	if got := NotCompiled("a", "t").ErrorCode(); got != qberrors.ErrNotImplemented {
		t.Fatalf("ErrorCode() = %v, want ErrNotImplemented", got)
	}
}

func TestAsNotCompiled_NilForOtherErrors(t *testing.T) {
	for _, err := range []error{nil, stderrors.New("other"), ErrNotCompiled} {
		if got := AsNotCompiled(err); got != nil {
			t.Fatalf("AsNotCompiled(%v) = %v, want nil", err, got)
		}
	}
}
