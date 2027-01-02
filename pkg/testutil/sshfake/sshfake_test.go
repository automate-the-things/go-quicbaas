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

package sshfake

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	xkmsssh "github.com/jeremyhahn/go-xkms/sdk/go/client/ssh"
	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"
)

func newPublicKey(t *testing.T) (gossh.PublicKey, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	sshPub, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("NewPublicKey: %v", err)
	}
	return sshPub, strings.TrimSpace(string(gossh.MarshalAuthorizedKey(sshPub)))
}

func isNotFound(err error) bool {
	var nf *xkmsssh.NotFoundError
	return errors.As(err, &nf)
}

func TestClient_EveryVerbReturnsErr(t *testing.T) {
	ctx := context.Background()
	c := NewClient()
	boom := errors.New("boom")
	c.Err = boom
	pub, line := newPublicKey(t)

	keys, hosts, auth := c.Keys(), c.KnownHosts(), c.AuthorizedKeys()
	checks := map[string]error{}
	_, checks["Generate"] = keys.Generate(ctx, xkmsssh.GenerateRequest{Name: "k"})
	_, checks["Import"] = keys.Import(ctx, xkmsssh.ImportRequest{Name: "k"}, nil)
	_, checks["Get"] = keys.Get(ctx, xkmsssh.GetKeyRequest{Name: "k"})
	_, checks["List"] = keys.List(ctx, xkmsssh.ListKeysRequest{})
	checks["Delete"] = keys.Delete(ctx, xkmsssh.DeleteKeyRequest{Name: "k"})
	_, checks["ExportPublic"] = keys.ExportPublic(ctx, xkmsssh.ExportRequest{Name: "k"})
	_, checks["Signer"] = keys.Signer(ctx, xkmsssh.GetKeyRequest{Name: "k"})
	checks["KnownHosts.Add"] = hosts.Add(ctx, xkmsssh.AddKnownHostRequest{Host: "h", PublicKey: line})
	_, checks["KnownHosts.List"] = hosts.List(ctx, xkmsssh.ListKnownHostsRequest{})
	checks["KnownHosts.Remove"] = hosts.Remove(ctx, xkmsssh.RemoveKnownHostRequest{Host: "h"})
	checks["KnownHosts.Verify"] = hosts.Verify(ctx, "", "", "h", pub)
	checks["AuthorizedKeys.Add"] = auth.Add(ctx, xkmsssh.AddAuthorizedKeyRequest{Name: "a", Line: line})
	_, checks["AuthorizedKeys.Get"] = auth.Get(ctx, "", "", "a")
	_, checks["AuthorizedKeys.List"] = auth.List(ctx, xkmsssh.ListAuthorizedKeysRequest{})
	checks["AuthorizedKeys.Remove"] = auth.Remove(ctx, "", "", "a")
	_, checks["AuthorizedKeys.Emit"] = auth.Emit(ctx, xkmsssh.EmitRequest{PublicKey: line})
	_, checks["AuthorizedKeys.Verify"] = auth.Verify(ctx, "", "", pub)
	for verb, err := range checks {
		if !errors.Is(err, boom) {
			t.Errorf("%s = %v, want the injected error", verb, err)
		}
	}
	if len(c.KeysByName)+len(c.PinsByHost)+len(c.EntriesByName) != 0 {
		t.Fatal("a failing verb wrote to the store")
	}
}

func TestClient_Keys(t *testing.T) {
	ctx := context.Background()
	c := NewClient()
	keys := c.Keys()

	if _, err := keys.Get(ctx, xkmsssh.GetKeyRequest{Name: "k"}); !isNotFound(err) {
		t.Fatalf("Get of a missing key = %v", err)
	}
	if err := keys.Delete(ctx, xkmsssh.DeleteKeyRequest{Name: "k"}); !isNotFound(err) {
		t.Fatalf("Delete of a missing key = %v", err)
	}
	if _, err := keys.ExportPublic(ctx, xkmsssh.ExportRequest{Name: "k"}); !isNotFound(err) {
		t.Fatalf("ExportPublic of a missing key = %v", err)
	}

	gen, err := keys.Generate(ctx, xkmsssh.GenerateRequest{Name: "k", Owner: "alice", Algorithm: "ed25519", Comment: "c"})
	if err != nil || gen.Fingerprint != "SHA256:k" || gen.Owner != "alice" {
		t.Fatalf("Generate = %+v, %v", gen, err)
	}
	got, err := keys.Get(ctx, xkmsssh.GetKeyRequest{Name: "k"})
	if err != nil || got != gen {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	exp, err := keys.ExportPublic(ctx, xkmsssh.ExportRequest{Name: "k"})
	if err != nil || exp.Line != gen.PublicKey || exp.Fingerprint != gen.Fingerprint || exp.Algorithm != "ed25519" {
		t.Fatalf("ExportPublic = %+v, %v", exp, err)
	}

	provider := secure.NewCallbackProvider(func(context.Context, string) ([]byte, error) {
		return []byte("pass phrase"), nil
	})
	imp, err := keys.Import(ctx, xkmsssh.ImportRequest{Name: "i"}, provider)
	if err != nil || imp.Algorithm != "ed25519" || c.LastImportPassphrase != "pass phrase" {
		t.Fatalf("Import = %+v, %v, passphrase %q", imp, err, c.LastImportPassphrase)
	}
	if _, err := keys.Import(ctx, xkmsssh.ImportRequest{Name: "j"}, nil); err != nil {
		t.Fatalf("Import without a passphrase: %v", err)
	}
	failing := secure.NewCallbackProvider(func(context.Context, string) ([]byte, error) {
		return nil, errors.New("no passphrase")
	})
	if _, err := keys.Import(ctx, xkmsssh.ImportRequest{Name: "bad"}, failing); err == nil {
		t.Fatal("Import with a failing passphrase provider succeeded")
	}
	if _, ok := c.KeysByName["bad"]; ok {
		t.Fatal("a failed Import stored the key")
	}

	list, err := keys.List(ctx, xkmsssh.ListKeysRequest{})
	if err != nil || len(list) != 3 {
		t.Fatalf("List = %d keys, %v; want 3", len(list), err)
	}
	if err := keys.Delete(ctx, xkmsssh.DeleteKeyRequest{Name: "k"}); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := keys.Get(ctx, xkmsssh.GetKeyRequest{Name: "k"}); !isNotFound(err) {
		t.Fatalf("Get after Delete = %v", err)
	}
}

func TestClient_Signer(t *testing.T) {
	ctx := context.Background()
	c := NewClient()
	keys := c.Keys()

	if _, err := keys.Signer(ctx, xkmsssh.GetKeyRequest{Name: "k"}); !isNotFound(err) {
		t.Fatalf("Signer with no public key = %v", err)
	}

	pub, _ := newPublicKey(t)
	c.SignerPublicKey = pub
	s, err := keys.Signer(ctx, xkmsssh.GetKeyRequest{Name: "k"})
	if err != nil || !bytes.Equal(s.PublicKey().Marshal(), pub.Marshal()) {
		t.Fatalf("Signer = %v, %v", s, err)
	}
	sig, err := s.Sign(rand.Reader, []byte("data"))
	if err != nil || sig.Format != "ssh-ed25519" || string(sig.Blob) != "sig" {
		t.Fatalf("default Sign = %+v, %v", sig, err)
	}
	c.Signature = &gossh.Signature{Format: "custom", Blob: []byte("x")}
	if sig, _ := s.Sign(rand.Reader, nil); sig != c.Signature {
		t.Fatalf("Sign did not return the configured signature: %+v", sig)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	real, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	c.KeySigner = real
	if got, err := keys.Signer(ctx, xkmsssh.GetKeyRequest{Name: "k"}); err != nil || !bytes.Equal(got.PublicKey().Marshal(), real.PublicKey().Marshal()) {
		t.Fatalf("Signer with KeySigner = %v, %v", got, err)
	}
}

func TestClient_KnownHosts(t *testing.T) {
	ctx := context.Background()
	c := NewClient()
	hosts := c.KnownHosts()
	pub, line := newPublicKey(t)
	other, _ := newPublicKey(t)

	var missing *xkmsssh.MissingPublicKeyError
	if err := hosts.Add(ctx, xkmsssh.AddKnownHostRequest{Host: "h", PublicKey: "  "}); !errors.As(err, &missing) {
		t.Fatalf("Add without a key = %v", err)
	}
	var invalid *xkmsssh.InvalidPublicKeyError
	if err := hosts.Add(ctx, xkmsssh.AddKnownHostRequest{Host: "h", PublicKey: "not a key"}); !errors.As(err, &invalid) {
		t.Fatalf("Add with a malformed key = %v", err)
	}
	if err := hosts.Remove(ctx, xkmsssh.RemoveKnownHostRequest{Host: "h"}); !isNotFound(err) {
		t.Fatalf("Remove of a missing pin = %v", err)
	}
	if err := hosts.Verify(ctx, "", "", "h", pub); !isNotFound(err) {
		t.Fatalf("Verify of an unpinned host = %v", err)
	}

	if err := hosts.Add(ctx, xkmsssh.AddKnownHostRequest{Host: "h", PublicKey: line + " comment", Source: "tofu"}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	pin := c.PinsByHost["h"]
	if pin.Fingerprint != gossh.FingerprintSHA256(pub) || pin.Algorithm != pub.Type() || pin.PublicKey != line || pin.Source != "tofu" {
		t.Fatalf("pin = %+v", pin)
	}
	list, err := hosts.List(ctx, xkmsssh.ListKnownHostsRequest{})
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %v, %v", list, err)
	}

	cb := hosts.Callback(ctx, "", "")
	if err := cb("h", nil, pub); err != nil {
		t.Fatalf("callback with the pinned key: %v", err)
	}
	var mismatch *xkmsssh.MismatchError
	if err := cb("h", nil, other); !errors.As(err, &mismatch) || mismatch.Host != "h" {
		t.Fatalf("callback with another key = %v, want MismatchError", err)
	}

	if err := hosts.Remove(ctx, xkmsssh.RemoveKnownHostRequest{Host: "h"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := hosts.Verify(ctx, "", "", "h", pub); !isNotFound(err) {
		t.Fatalf("Verify after Remove = %v", err)
	}
}

func TestClient_AuthorizedKeys(t *testing.T) {
	ctx := context.Background()
	c := NewClient()
	auth := c.AuthorizedKeys()
	pub, line := newPublicKey(t)
	other, _ := newPublicKey(t)

	if _, err := auth.Get(ctx, "", "", "a"); !isNotFound(err) {
		t.Fatalf("Get of a missing entry = %v", err)
	}
	if err := auth.Remove(ctx, "", "", "a"); !isNotFound(err) {
		t.Fatalf("Remove of a missing entry = %v", err)
	}

	if err := auth.Add(ctx, xkmsssh.AddAuthorizedKeyRequest{Name: "broken", Line: "garbage"}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := auth.Add(ctx, xkmsssh.AddAuthorizedKeyRequest{Name: "a", Owner: "bob", Line: line, Comment: "c"}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	got, err := auth.Get(ctx, "", "", "a")
	if err != nil || got.Owner != "bob" || got.Line != line {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	list, err := auth.List(ctx, xkmsssh.ListAuthorizedKeysRequest{})
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %d entries, %v; want 2", len(list), err)
	}

	// Verify skips the unparsable entry and matches by fingerprint.
	entry, err := auth.Verify(ctx, "", "", pub)
	if err != nil || entry.Name != "a" {
		t.Fatalf("Verify of an authorized key = %+v, %v", entry, err)
	}
	if _, err := auth.Verify(ctx, "", "", other); !isNotFound(err) {
		t.Fatalf("Verify of an unauthorized key = %v", err)
	}

	if out, err := auth.Emit(ctx, xkmsssh.EmitRequest{PublicKey: line, Comment: "me"}); err != nil || out != line+" me" {
		t.Fatalf("Emit with a comment = %q, %v", out, err)
	}
	if out, err := auth.Emit(ctx, xkmsssh.EmitRequest{PublicKey: line}); err != nil || out != line {
		t.Fatalf("Emit = %q, %v", out, err)
	}

	if err := auth.Remove(ctx, "", "", "a"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := auth.Get(ctx, "", "", "a"); !isNotFound(err) {
		t.Fatalf("Get after Remove = %v", err)
	}
}

func TestClient_SessionConsoleAndClose(t *testing.T) {
	ctx := context.Background()
	c := NewClient()

	var notImpl *xkmsssh.NotImplementedError
	if _, err := c.Session().Dial(ctx, xkmsssh.SessionDialRequest{}); !errors.As(err, &notImpl) {
		t.Fatalf("Session.Dial = %v, want NotImplementedError", err)
	}
	var unsupported *xkmsssh.ConsoleUnsupportedError
	if _, err := c.Console(ctx, xkmsssh.ConsoleConnectRequest{}, xkmsssh.ConsoleConfig{}); !errors.As(err, &unsupported) {
		t.Fatalf("Console = %v, want ConsoleUnsupportedError", err)
	}
	if err := c.Close(); err != nil || !c.Closed {
		t.Fatalf("Close = %v, Closed = %v", err, c.Closed)
	}
}
