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

package unix

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	sdlcclient "github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// unixSDLCClientVerbs lists every method of the SDLC SDK interface, sorted.
func unixSDLCClientVerbs() []string {
	typ := reflect.TypeOf((*sdlcclient.Client)(nil)).Elem()
	verbs := make([]string, 0, typ.NumMethod())
	for i := 0; i < typ.NumMethod(); i++ {
		verbs = append(verbs, typ.Method(i).Name)
	}
	sort.Strings(verbs)
	return verbs
}

// TestUnixSDLCParity proves the Unix transport routes every verb the SDLC SDK
// declares: with no server listening each fails on the socket or on its
// request type, never as an unknown method. An undeclared verb is refused.
func TestUnixSDLCParity(t *testing.T) {
	tr := newWiredTransport(t)
	defer func() { _ = tr.Close() }()

	verbs := unixSDLCClientVerbs()
	if len(verbs) == 0 {
		t.Fatal("the SDLC SDK interface declares no verbs")
	}
	request := func(verb string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := tr.Request(ctx, "quicbaas.SDLC", verb, nil)
		return err
	}
	for _, verb := range verbs {
		err := request(verb)
		if err == nil {
			t.Errorf("sdlc.%s: expected an error, no server is listening", verb)
			continue
		}
		if refusedAsUnsupported(err) {
			t.Errorf("the Unix transport does not route sdlc.%s: %v", verb, err)
		}
	}

	if err := request("NoSuchVerb"); err == nil || !refusedAsUnsupported(err) {
		t.Fatalf("sdlc.NoSuchVerb was not refused as unsupported: %v", err)
	}
}
