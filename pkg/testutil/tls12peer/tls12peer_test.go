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

package tls12peer

import (
	"crypto/tls"
	"fmt"
	"runtime"
	"testing"
)

// fatalTB records a Fatal and, like testing.T, ends the calling goroutine.
type fatalTB struct {
	testing.TB
	fatal string
}

func (f *fatalTB) Helper() {}

func (f *fatalTB) Fatal(args ...any) {
	f.fatal = fmt.Sprint(args...)
	runtime.Goexit()
}

func TestStart_RefusesAConfigurationThatIsNotTLS12(t *testing.T) {
	for name, cfg := range map[string]*tls.Config{
		"nil":     nil,
		"empty":   {},
		"TLS 1.3": {MaxVersion: tls.VersionTLS13},
	} {
		t.Run(name, func(t *testing.T) {
			tb := &fatalTB{TB: t}
			var peer *Peer
			done := make(chan struct{})
			go func() {
				defer close(done)
				peer = Start(tb, cfg)
			}()
			<-done
			if tb.fatal == "" {
				t.Error("Start did not fail the test")
			}
			if peer != nil {
				t.Errorf("Start returned a peer at %s, want none", peer.URL)
			}
		})
	}
}

func TestStart_SpeaksTLS12(t *testing.T) {
	cfg := &tls.Config{MaxVersion: tls.VersionTLS12}
	peer := Start(t, cfg)
	if len(cfg.Certificates) != 0 || len(cfg.NextProtos) != 0 {
		t.Error("Start changed the caller's configuration")
	}

	conn, err := tls.Dial("tcp", peer.URL[len("https://"):], &tls.Config{RootCAs: peer.Roots})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if got := conn.ConnectionState().Version; got != tls.VersionTLS12 {
		t.Errorf("the peer negotiated %s, want TLS 1.2", tls.VersionName(got))
	}
}
