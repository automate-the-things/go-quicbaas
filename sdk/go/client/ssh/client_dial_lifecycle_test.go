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

package ssh

import (
	"context"
	stderrors "errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	xkmssession "github.com/jeremyhahn/go-xkms/pkg/ssh/session"
)

// switchableHostKey is a server host key whose key the test can switch while
// a connection is open. A switch takes effect after the next signature, so the
// key exchange in flight finishes with one key and the one after it presents
// the new key; a kex is never torn between two keys.
type switchableHostKey struct {
	mu      sync.Mutex
	current gossh.Signer
	next    gossh.Signer
}

func (s *switchableHostKey) PublicKey() gossh.PublicKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current.PublicKey()
}

func (s *switchableHostKey) Sign(r io.Reader, data []byte) (*gossh.Signature, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sig, err := s.current.Sign(r, data)
	if s.next != nil {
		s.current, s.next = s.next, nil
	}
	return sig, err
}

// switchTo makes the key exchange after the next one present k.
func (s *switchableHostKey) switchTo(k gossh.Signer) {
	s.mu.Lock()
	s.next = k
	s.mu.Unlock()
}

// startRekeyingSSHServer is startSSHServer with the lowest rekey threshold
// x/crypto allows, so a few commands force a key re-exchange after Dial has
// returned.
func startRekeyingSSHServer(t *testing.T, hostKey gossh.Signer, userPub gossh.PublicKey) int {
	t.Helper()
	cfg := &gossh.ServerConfig{
		Config: gossh.Config{RekeyThreshold: 256},
		PublicKeyCallback: func(_ gossh.ConnMetadata, k gossh.PublicKey) (*gossh.Permissions, error) {
			if string(k.Marshal()) == string(userPub.Marshal()) {
				return nil, nil
			}
			return nil, stderrors.New("unknown key")
		},
	}
	cfg.AddHostKey(hostKey)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveSSHConn(c, cfg)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// runWhoami runs one command on sess with its own deadline, so a session the
// client has closed fails the call rather than hanging the test.
func runWhoami(sess Session) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stdout, _, err := sess.Run(ctx, "whoami")
	return string(stdout), err
}

// TestSessionDialRekeyChecksSwitchedHostKey proves that a key re-exchange
// after Dial has returned checks a changed host key against the pins:
// same-key rekeys keep the session working, a rekey to a re-pinned key passes
// (so the check reaches the pins through the session's context, not the
// dial's cancelled one), and a rekey to an unpinned key closes the session.
// Since x/crypto v0.60.0 the client calls HostKeyCallback on a rekey only
// when the server presents a host key other than the one last accepted, so a
// count of pin reads across same-key rekeys proves nothing.
func TestSessionDialRekeyChecksSwitchedHostKey(t *testing.T) {
	keyA, keyB, keyC, user := newSigner(t), newSigner(t), newSigner(t), newSigner(t)
	host := &switchableHostKey{current: keyA}
	port := startRekeyingSSHServer(t, host, user.PublicKey())
	tr := &dialTransport{user: user, pins: []*Pin{pinFor("127.0.0.1", keyA.PublicKey())}}

	sess, err := NewClient(tr).Session().Dial(context.Background(), SessionDialRequest{
		KeyName: "laptop", Host: "127.0.0.1", Port: port, User: "git", TimeoutSeconds: 5,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// Same-key rekeys: the session keeps working.
	for i := 0; i < 10; i++ {
		out, err := runWhoami(sess)
		if err != nil {
			t.Fatalf("Run %d under the dialled key: %v", i, err)
		}
		if out != "ran: whoami" {
			t.Fatalf("Run %d under the dialled key: stdout = %q", i, out)
		}
	}

	// A rekey to a re-pinned key reads the pins again and passes.
	before := tr.pinReads()
	tr.setPins(pinFor("127.0.0.1", keyB.PublicKey()))
	host.switchTo(keyB)
	for i := 0; i < 30 && tr.pinReads() == before; i++ {
		out, err := runWhoami(sess)
		if err != nil {
			t.Fatalf("Run %d across the rekey to the re-pinned key: %v", i, err)
		}
		if out != "ran: whoami" {
			t.Fatalf("Run %d across the rekey to the re-pinned key: stdout = %q", i, out)
		}
	}
	if tr.pinReads() == before {
		t.Fatal("no rekey to the re-pinned host key reached the pins")
	}
	if out, err := runWhoami(sess); err != nil || out != "ran: whoami" {
		t.Fatalf("Run after the rekey to the re-pinned key = %q, %v; want it to pass", out, err)
	}

	// A rekey to an unpinned key reads the pins and is refused.
	before = tr.pinReads()
	host.switchTo(keyC)
	refused := false
	for i := 0; i < 30; i++ {
		if _, err := runWhoami(sess); err != nil {
			refused = true
			break
		}
	}
	if !refused {
		t.Fatal("the session kept running after the server switched to an unpinned host key")
	}
	if tr.pinReads() == before {
		t.Fatal("the rekey to the unpinned host key did not read the pins")
	}
	if out, err := runWhoami(sess); err == nil {
		t.Fatalf("Run after the refused rekey = %q, want an error", out)
	}
}

// TestSessionDialCancellationStopsStalledHandshake proves that cancelling
// Dial stops it while a peer that accepted TCP withholds its SSH banner,
// rather than waiting out the dial timeout.
func TestSessionDialCancellationStopsStalledHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var held []net.Conn
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range held {
			_ = c.Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	host, user := newSigner(t), newSigner(t)
	tr := &dialTransport{user: user, pins: []*Pin{pinFor("127.0.0.1", host.PublicKey())}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(200*time.Millisecond, cancel)

	start := time.Now()
	_, err = NewClient(tr).Session().Dial(ctx, SessionDialRequest{
		KeyName: "laptop", Host: "127.0.0.1", Port: port, User: "git", TimeoutSeconds: 60,
	})
	if err == nil {
		t.Fatal("Dial succeeded against a peer that sent no banner")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Dial took %s after cancellation", elapsed)
	}
	var te *xkmssession.TimeoutError
	if !stderrors.As(err, &te) {
		t.Fatalf("Dial error = %v (%T), want a *session.TimeoutError", err, err)
	}
}
