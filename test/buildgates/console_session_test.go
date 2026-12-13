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
	"regexp"
	"strings"
	"testing"
)

// tsFunctionBody returns the body of the top-level TypeScript function name in
// src: from its declaration to the first closing brace at column zero.
func tsFunctionBody(t *testing.T, src, file, name string) string {
	t.Helper()
	decl := regexp.MustCompile(`(?m)^(?:export )?(?:async )?function ` + name + `\(`)
	loc := decl.FindStringIndex(src)
	if loc == nil {
		t.Fatalf("%s declares no function %s", file, name)
	}
	rest := src[loc[1]:]
	end := strings.Index(rest, "\n}")
	if end == -1 {
		t.Fatalf("%s: function %s has no end", file, name)
	}
	return rest[:end]
}

// TestConsoleTokenFactoryReconcilesBeforeTheBearer holds the row sentence "the
// web UI reconciles the session identity before it attaches a bearer": the
// SDK client's token factory is getValidAccessToken, which reconciles the
// session identity before it reads the token, and docs/desktop-gui says so.
func TestConsoleTokenFactoryReconcilesBeforeTheBearer(t *testing.T) {
	sdk := readRepoFile(t, "cmd", "quicbaas", "frontend", "src", "stores", "sdkClient.ts")
	if !regexp.MustCompile(`const token = async \(\): Promise<string> => getValidAccessToken\(\);`).MatchString(sdk) {
		t.Error("sdkClient.ts: the SDK client's token factory is not getValidAccessToken")
	}

	const authFile = "auth.svelte.ts"
	auth := readRepoFile(t, "cmd", "quicbaas", "frontend", "src", "stores", authFile)
	for _, fn := range []string{"getValidAccessToken", "refreshAccessToken", "validateSession"} {
		body := tsFunctionBody(t, auth, authFile, fn)
		reconcile := strings.Index(body, "reconcileSessionIdentity();")
		read := strings.Index(body, "readAuthToken()")
		if reconcile == -1 {
			t.Errorf("%s: %s does not reconcile the session identity", authFile, fn)
			continue
		}
		if read != -1 && read < reconcile {
			t.Errorf("%s: %s reads the token before it reconciles the session identity", authFile, fn)
		}
	}

	doc := readRepoFile(t, "docs", "desktop-gui", "architecture.md")
	for _, want := range []string{
		"### Session identity before the bearer",
		"The web UI reconciles the session identity before it attaches a bearer.",
		"`reconcileSessionIdentity()`",
		"`getValidAccessToken`",
		"crossTabSession.test.ts",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/desktop-gui/architecture.md does not say %q", want)
		}
	}
}
