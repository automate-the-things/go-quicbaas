// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
//  1. GNU Affero General Public License v3.0 (AGPL-3.0)
//     See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
//  2. Commercial License
//     Contact licensing@automatethethings.com for commercial licensing options.

package signalbridge

import (
	"context"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-libsignal/pkg/keys/identity"
	"github.com/jeremyhahn/go-libsignal/pkg/protocol"
	"github.com/jeremyhahn/go-libsignal/pkg/state/store"
	"github.com/jeremyhahn/go-signal/pkg/messages"
)

// TestLibSignalAdapter_GenerateIdentityKeyPair produces a 64-byte
// serialized keypair and registers it in the identity store.
func TestLibSignalAdapter_GenerateIdentityKeyPair(t *testing.T) {
	a := NewLibSignalAdapter()
	mat, err := a.GenerateIdentityKeyPair()
	if fipsOnlyRefused(t, err) {
		return
	}
	if err != nil {
		t.Fatalf("gen: %v", err)
	}
	if len(mat.Serialized) != 64 {
		t.Fatalf("serialized len: %d", len(mat.Serialized))
	}
	if len(mat.PublicSerialized) != 33 { // DjbType prefix + 32 bytes
		t.Fatalf("public len: %d", len(mat.PublicSerialized))
	}
}

// TestLibSignalAdapter_LoadIdentityKeyPair_BadInput rejects sizes
// other than 64 bytes.
func TestLibSignalAdapter_LoadIdentityKeyPair_BadInput(t *testing.T) {
	a := NewLibSignalAdapter()
	if err := a.LoadIdentityKeyPair(make([]byte, 10), 1); err == nil {
		t.Fatalf("expected error")
	}
}

// TestLibSignalAdapter_LoadIdentityKeyPair_RoundTrip verifies a
// generated keypair can be serialized out and loaded back.
func TestLibSignalAdapter_LoadIdentityKeyPair_RoundTrip(t *testing.T) {
	a := NewLibSignalAdapter()
	mat, err := a.GenerateIdentityKeyPair()
	if fipsOnlyRefused(t, err) {
		return
	}
	if err != nil {
		t.Fatalf("gen: %v", err)
	}
	b := NewLibSignalAdapter()
	if err := b.LoadIdentityKeyPair(mat.Serialized, 12345); err != nil {
		t.Fatalf("load: %v", err)
	}
}

// TestLibSignalAdapter_GeneratePreKeyBundle produces upload material.
func TestLibSignalAdapter_GeneratePreKeyBundle(t *testing.T) {
	a := NewLibSignalAdapter()
	if _, err := a.GenerateIdentityKeyPair(); fipsOnlyRefused(t, err) {
		return
	} else if err != nil {
		t.Fatalf("gen: %v", err)
	}
	bundle, err := a.GeneratePreKeyBundle(SignalAccount{ACI: "x"}, 5, 2)
	if err != nil {
		t.Fatalf("bundle: %v", err)
	}
	if len(bundle.OneTimePreKeys) != 5 {
		t.Fatalf("onetime: %d", len(bundle.OneTimePreKeys))
	}
	if len(bundle.KyberPreKeys) != 2 {
		t.Fatalf("kyber: %d", len(bundle.KyberPreKeys))
	}
	if len(bundle.SignedPreKeySig) != 64 {
		t.Fatalf("signed sig: %d", len(bundle.SignedPreKeySig))
	}
}

// TestLibSignalAdapter_GeneratePreKeyBundle_NoIdentity rejects when
// no identity keypair has been loaded.
func TestLibSignalAdapter_GeneratePreKeyBundle_NoIdentity(t *testing.T) {
	a := NewLibSignalAdapter()
	if _, err := a.GeneratePreKeyBundle(SignalAccount{}, 1, 1); err == nil {
		t.Fatalf("expected error")
	}
}

// TestLibSignalAdapter_SessionReset clears state without error.
func TestLibSignalAdapter_SessionReset(t *testing.T) {
	a := NewLibSignalAdapter()
	if err := a.ResetSession(SignalAccount{}, "peer", 1); err != nil {
		t.Fatalf("reset: %v", err)
	}
}

// TestLibSignalAdapter_Encrypt_NoIdentity rejects when identity not
// yet loaded.
func TestLibSignalAdapter_Encrypt_NoIdentity(t *testing.T) {
	a := NewLibSignalAdapter()
	_, err := a.Encrypt(context.Background(), SignalAccount{}, OutboundMessage{ConversationID: "peer"}, nil)
	if err == nil {
		t.Fatalf("expected error")
	}
}

// TestLibSignalAdapter_Encrypt_SessionReset emits a plaintext
// session-reset marker envelope without touching crypto.
func TestLibSignalAdapter_Encrypt_SessionReset(t *testing.T) {
	a := NewLibSignalAdapter()
	if _, err := a.GenerateIdentityKeyPair(); fipsOnlyRefused(t, err) {
		return
	} else if err != nil {
		t.Fatalf("gen: %v", err)
	}
	envs, err := a.Encrypt(context.Background(), SignalAccount{}, OutboundMessage{
		ConversationID:   "peer",
		SessionResetFlag: true,
	}, nil)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if len(envs) != 1 || envs[0].DestinationACI != "peer" {
		t.Fatalf("unexpected: %+v", envs)
	}
}

// TestNewLibSignalAdapter_Serializer exposes the JSON serializer.
func TestNewLibSignalAdapter_Serializer(t *testing.T) {
	a := NewLibSignalAdapter()
	if a.Serializer() == nil {
		t.Fatal("nil serializer")
	}
}

// ACI values are canonical Signal ServiceId UUIDs. libsignal rejects address
// names that are not valid ServiceId strings when it serializes the session,
// so a round trip must use well-formed UUIDs.
const (
	aliceACI = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	bobACI   = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
)

// bundlePair is two adapters with identities, and Bob's bundle as Alice
// fetches it.
type bundlePair struct {
	alice, bob *LibSignalAdapter
	fetched    PreKeyBundleFetch
}

// newBundlePair builds a bundlePair whose bundle keys are exactly the bytes
// GeneratePreKeyBundle returns. It returns nil when FIPS-only mode refuses the
// protocol.
func newBundlePair(t *testing.T) *bundlePair {
	t.Helper()
	alice, bob := NewLibSignalAdapter(), NewLibSignalAdapter()
	if _, err := alice.GenerateIdentityKeyPair(); fipsOnlyRefused(t, err) {
		return nil
	} else if err != nil {
		t.Fatalf("alice id: %v", err)
	}
	if _, err := bob.GenerateIdentityKeyPair(); err != nil {
		t.Fatalf("bob id: %v", err)
	}
	up, err := bob.GeneratePreKeyBundle(SignalAccount{ACI: bobACI}, 5, 2)
	if err != nil {
		t.Fatalf("bob bundle: %v", err)
	}
	return &bundlePair{alice: alice, bob: bob, fetched: PreKeyBundleFetch{
		RecipientACI:    bobACI,
		DeviceID:        1,
		RegistrationID:  77,
		IdentityKey:     up.IdentityKey,
		SignedPreKeyID:  up.SignedPreKeyID,
		SignedPreKeyPub: up.SignedPreKeyPub,
		SignedPreKeySig: up.SignedPreKeySig,
		PreKeyID:        up.OneTimePreKeys[0].ID,
		PreKeyPub:       up.OneTimePreKeys[0].Public,
		KyberPreKeyID:   up.KyberPreKeys[0].ID,
		KyberPreKeyPub:  up.KyberPreKeys[0].Public,
		KyberPreKeySig:  up.KyberPreKeys[0].Signature,
	}}
}

// encrypt has Alice send "hello bob" with bundle as the fetched bundle.
func (p *bundlePair) encrypt(bundle PreKeyBundleFetch) ([]OutboundEnvelope, error) {
	return p.alice.Encrypt(context.Background(), SignalAccount{ACI: aliceACI, DeviceID: 1}, OutboundMessage{
		ConversationID: bobACI,
		Body:           "hello bob",
		Timestamp:      12345,
	}, func(string, uint32) (PreKeyBundleFetch, error) { return bundle, nil })
}

// roundTrip has Alice encrypt to the fetched bundle and Bob recover the text.
func (p *bundlePair) roundTrip(t *testing.T) {
	t.Helper()
	envs, err := p.encrypt(p.fetched)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if len(envs) != 1 {
		t.Fatalf("want 1 envelope got %d", len(envs))
	}
	msg, err := p.bob.Decrypt(context.Background(), SignalAccount{ACI: bobACI, DeviceID: 1}, InboundEnvelope{
		ID:             1,
		Type:           envs[0].EnvelopeType,
		SourceACI:      aliceACI,
		SourceDeviceID: 1,
		Content:        envs[0].Content,
		Timestamp:      envs[0].Timestamp,
	})
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if msg.Body != "hello bob" {
		t.Fatalf("body: %q", msg.Body)
	}

	// Bob's answer runs in the established session. The server's envelope
	// names such a message with its own ciphertext type.
	answers, err := p.bob.Encrypt(context.Background(), SignalAccount{ACI: bobACI, DeviceID: 1}, OutboundMessage{
		ConversationID: aliceACI,
		Body:           "hello alice",
		Timestamp:      12346,
	}, nil)
	if err != nil {
		t.Fatalf("encrypt answer: %v", err)
	}
	if len(answers) != 1 || answers[0].EnvelopeType != int32(protocol.WHISPER_TYPE) {
		t.Fatalf("answer = %+v, want one session message", answers)
	}
	answer, err := p.alice.Decrypt(context.Background(), SignalAccount{ACI: aliceACI, DeviceID: 1}, InboundEnvelope{
		ID:             2,
		Type:           int32(messages.EnvelopeTypeCiphertext),
		SourceACI:      bobACI,
		SourceDeviceID: 1,
		Content:        answers[0].Content,
		Timestamp:      answers[0].Timestamp,
	})
	if err != nil {
		t.Fatalf("decrypt answer: %v", err)
	}
	if answer.Body != "hello alice" {
		t.Fatalf("answer body: %q", answer.Body)
	}
}

// TestLibSignalAdapter_EncryptAcceptsSerializedBundleKeys exercises a full
// Signal Protocol exchange between two adapters: Alice fetches Bob's bundle,
// with the keys in the serialized form Bob published, encrypts a message, and
// Bob recovers the plaintext.
func TestLibSignalAdapter_EncryptAcceptsSerializedBundleKeys(t *testing.T) {
	p := newBundlePair(t)
	if p == nil {
		return
	}
	p.roundTrip(t)

	// Bob drops a one-time pre-key when a session uses it, so a pre-key that
	// is still stored was skipped.
	held, err := p.bob.preKeyStore.ContainsPreKey(p.fetched.PreKeyID)
	if err != nil {
		t.Fatalf("contains prekey: %v", err)
	}
	if held {
		t.Fatal("the session did not use the one-time pre-key")
	}
}

// TestLibSignalAdapter_EncryptWithoutOneTimePreKey covers a recipient whose
// one-time pre-keys are used up: the bundle has none, and the session is built
// without it.
func TestLibSignalAdapter_EncryptWithoutOneTimePreKey(t *testing.T) {
	p := newBundlePair(t)
	if p == nil {
		return
	}
	p.fetched.PreKeyID = 0
	p.fetched.PreKeyPub = nil
	p.roundTrip(t)
}

// TestLibSignalAdapter_EncryptRejectsMalformedBundleKeys asserts that each
// Curve25519 key of a fetched bundle must be the type byte and 32 key bytes.
func TestLibSignalAdapter_EncryptRejectsMalformedBundleKeys(t *testing.T) {
	p := newBundlePair(t)
	if p == nil {
		return
	}
	keys := map[string]func(*PreKeyBundleFetch) *[]byte{
		"identity key":    func(b *PreKeyBundleFetch) *[]byte { return &b.IdentityKey },
		"signed prekey":   func(b *PreKeyBundleFetch) *[]byte { return &b.SignedPreKeyPub },
		"one-time prekey": func(b *PreKeyBundleFetch) *[]byte { return &b.PreKeyPub },
	}
	malformed := map[string]func([]byte) []byte{
		"no type byte": func(k []byte) []byte { return k[1:] },
		"wrong type":   func(k []byte) []byte { return append([]byte{0x06}, k[1:]...) },
		"too long":     func(k []byte) []byte { return append(append([]byte{}, k...), 0) },
	}
	for keyName, field := range keys {
		for faultName, corrupt := range malformed {
			t.Run(keyName+"/"+faultName, func(t *testing.T) {
				bad := p.fetched
				key := field(&bad)
				*key = corrupt(*key)
				_, err := p.encrypt(bad)
				if !IsKind(err, ErrKindProtocol) {
					t.Fatalf("want a protocol error, got %v", err)
				}
				if !strings.Contains(err.Error(), keyName) {
					t.Fatalf("error does not name the %s: %v", keyName, err)
				}
			})
		}
	}
}

// newTestIdentityKey produces a deterministic *identity.Key from a
// single seed byte. Different seeds produce different fingerprints
// because identity.Key.Fingerprint hex-encodes the serialized public
// key bytes.
func newTestIdentityKey(seed byte) *identity.Key {
	var pub [32]byte
	for i := range pub {
		pub[i] = seed + byte(i)
	}
	k := identity.NewKeyFromBytes(pub, 0)
	return &k
}

// TestSaveIdentity_NewIdentity_ReturnsNew asserts that the first save
// for a protocol address returns IdentityChangeNewOrUnchanged (the
// "new" half of the upstream NewOrUnchanged enum value).
func TestSaveIdentity_NewIdentity_ReturnsNew(t *testing.T) {
	s := newInMemIdentityStore(nil, 1)
	addr := protocol.NewSignalAddress("alice", 1)

	got, err := s.SaveIdentity(addr, newTestIdentityKey(0x10))
	if err != nil {
		t.Fatalf("SaveIdentity: %v", err)
	}

	if got != store.IdentityChangeNewOrUnchanged {
		t.Fatalf("first save: got %d, want IdentityChangeNewOrUnchanged (%d)", got, store.IdentityChangeNewOrUnchanged)
	}
}

// TestSaveIdentity_SameIdentity_ReturnsNone asserts that re-saving an
// identity with the same fingerprint returns
// IdentityChangeNewOrUnchanged (the "unchanged" half of the enum
// value). A different *identity.Key pointer with identical key bytes
// must compare equal so this exercises the fingerprint path, not
// pointer identity.
func TestSaveIdentity_SameIdentity_ReturnsNone(t *testing.T) {
	s := newInMemIdentityStore(nil, 1)
	addr := protocol.NewSignalAddress("alice", 1)

	if got, err := s.SaveIdentity(addr, newTestIdentityKey(0x10)); err != nil || got != store.IdentityChangeNewOrUnchanged {
		t.Fatalf("first save: got %d err %v, want IdentityChangeNewOrUnchanged", got, err)
	}

	got, err := s.SaveIdentity(addr, newTestIdentityKey(0x10))
	if err != nil {
		t.Fatalf("SaveIdentity: %v", err)
	}
	if got != store.IdentityChangeNewOrUnchanged {
		t.Fatalf("resave same key: got %d, want IdentityChangeNewOrUnchanged", got)
	}
}

// TestSaveIdentity_RotatedKey_ReturnsReplacedExisting asserts that
// saving a different identity key for an address that already has a
// trusted key returns IdentityChangeReplacedExisting and that the new
// key replaces the prior one in the store.
func TestSaveIdentity_RotatedKey_ReturnsReplacedExisting(t *testing.T) {
	s := newInMemIdentityStore(nil, 1)
	addr := protocol.NewSignalAddress("alice", 1)

	original := newTestIdentityKey(0x10)
	rotated := newTestIdentityKey(0x20)

	if got, err := s.SaveIdentity(addr, original); err != nil || got != store.IdentityChangeNewOrUnchanged {
		t.Fatalf("first save: got %d err %v, want IdentityChangeNewOrUnchanged", got, err)
	}

	got, err := s.SaveIdentity(addr, rotated)
	if err != nil {
		t.Fatalf("SaveIdentity: %v", err)
	}
	if got != store.IdentityChangeReplacedExisting {
		t.Fatalf("rotated save: got %d, want IdentityChangeReplacedExisting (%d)", got, store.IdentityChangeReplacedExisting)
	}

	stored, err := s.GetIdentity(addr)
	if err != nil {
		t.Fatalf("GetIdentity: %v", err)
	}
	if stored.Fingerprint() != rotated.Fingerprint() {
		t.Fatalf("stored fingerprint = %s, want %s (rotated key)", stored.Fingerprint(), rotated.Fingerprint())
	}
}
