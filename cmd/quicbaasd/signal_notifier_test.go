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
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/server"
)

// denyEveryone is a node authorizer and role resolver that allows no one.
type denyEveryone struct{}

func (denyEveryone) Authorize(context.Context, *qrdbsdk.Identity, string, string) error {
	return &qrdbsdk.PermissionDeniedError{}
}

func (denyEveryone) RecipientRoles(context.Context, string, string) ([]string, error) {
	return nil, nil
}

// TestSignalNotifier_ComposedInTheDaemon proves the daemon composes the first
// responder's Signal notifier: the opener pkg/server holds is the real one,
// which refuses a state directory with no registered account.
func TestSignalNotifier_ComposedInTheDaemon(t *testing.T) {
	composed := server.SetSDLCSignalNotifierOpener(nil)
	t.Cleanup(func() { server.SetSDLCSignalNotifierOpener(composed) })
	if composed == nil {
		t.Fatal("the daemon composes no Signal notifier")
	}
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout", Component: "test"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.SDLCFirstResponderSignal{GoSignalURL: "https://signal.example", StatePath: t.TempDir()}
	notifier, err := composed(context.Background(), cfg, denyEveryone{}, denyEveryone{}, logger.NewAdapter(log))
	if err == nil || !strings.Contains(err.Error(), "quicbaas signalbridge register") {
		t.Fatalf("err = %v, want a refusal naming `quicbaas signalbridge register`", err)
	}
	if notifier != nil {
		t.Fatalf("notifier = %v beside the refusal, want none", notifier)
	}
}

// TestSignalNotifier_LinkedWithoutABuildTag proves the daemon built with no
// tag, as the release binaries are for Signal, links the notifier.
func TestSignalNotifier_LinkedWithoutABuildTag(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list over the daemon")
	}
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	out, err := exec.Command(goTool, "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps .: %v\n%s", err, out)
	}
	const notifier = "github.com/jeremyhahn/go-quicbaas/pkg/signalbridge/firstresponder"
	if !slices.Contains(strings.Fields(string(out)), notifier) {
		t.Fatalf("the untagged daemon does not link %s", notifier)
	}
}
