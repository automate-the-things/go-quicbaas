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

package quicbaas

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

// signalPackages are the Signal bridge and the modules it needs. The SDK
// links pkg/server as its embedded server, and pkg/server reaches Signal only
// through the notifier quicbaasd composes (server.SetSDLCSignalNotifierOpener),
// so a consumer of this SDK links none of them.
var signalPackages = []string{
	"github.com/jeremyhahn/go-quicbaas/pkg/signalbridge",
	"github.com/jeremyhahn/go-libsignal",
	"github.com/jeremyhahn/go-signal",
	"github.com/coder/websocket",
}

// testBuildTags is the -tags value the test binary was built with, empty for
// none.
func testBuildTags() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, setting := range info.Settings {
		if setting.Key == "-tags" {
			return setting.Value
		}
	}
	return ""
}

// TestSDK_NoSignalBridgeImport proves no SDK package links the Signal bridge:
// the SDK's non-test dependency graph carries neither it nor its modules, under
// the build tags this test was built with.
func TestSDK_NoSignalBridgeImport(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list over the SDK module")
	}
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	out, err := exec.Command(goTool, "list", "-deps", "-tags", testBuildTags(), "./...").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps ./...: %v\n%s", err, out)
	}
	for _, pkg := range strings.Fields(string(out)) {
		for _, banned := range signalPackages {
			if pkg == banned || strings.HasPrefix(pkg, banned+"/") {
				t.Errorf("SDK dependency graph carries Signal package %s", pkg)
			}
		}
	}
}
