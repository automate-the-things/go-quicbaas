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
	"crypto/fips140"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	signalapi "github.com/jeremyhahn/go-signal/pkg/api/rest"
	"github.com/jeremyhahn/go-signal/pkg/messages"
	signalws "github.com/jeremyhahn/go-signal/pkg/websocket"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
)

// newTransport wires an HTTPTransport against an httptest server.
func newTransport(t *testing.T, h http.Handler) (*HTTPTransport, *httptest.Server) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	return trustingTransport(t, srv), srv
}

// trustingTransport returns an HTTPTransport to srv that trusts srv's
// certificate.
func trustingTransport(t *testing.T, srv *httptest.Server) *HTTPTransport {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	tr, err := NewHTTPTransport(HTTPTransportConfig{
		BaseURL:         srv.URL,
		TLSClientConfig: &tls.Config{RootCAs: pool},
		Logger:          noopLogger{},
	})
	if err != nil {
		t.Fatalf("NewHTTPTransport: %v", err)
	}
	return tr
}

// wsRequestFrame builds a JSON-encoded go-signal websocket request frame
// carrying content as a base64 body — the exact shape the transport's
// drainInbound expects from a JSON-emitting client.
func wsRequestFrame(t *testing.T, verb, path string, content []byte) []byte {
	t.Helper()
	msg := &signalws.WebSocketMessage{
		Type: "request",
		Request: &signalws.WebSocketRequest{
			ID:   1,
			Verb: verb,
			Path: path,
			Body: base64.StdEncoding.EncodeToString(content),
		},
	}
	data, err := signalws.MarshalFrame(msg, signalws.FrameFormatJSON)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	return data
}

// testServerGUID is the server GUID of the envelope testEnvelope returns.
const testServerGUID = "0f8fad5b-d9cb-469f-a165-70867728950e"

// testEnvelope returns an envelope as the go-signal server stores it.
func testEnvelope(content string) *messages.Envelope {
	return &messages.Envelope{
		ID:                1,
		Type:              messages.EnvelopeTypePrekeyBundle,
		SourceUUID:        "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		SourceDevice:      2,
		DestinationUUID:   "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
		DestinationDevice: 1,
		Timestamp:         1700000000001,
		ServerTimestamp:   1700000000002,
		Content:           []byte(content),
		ServerGUID:        testServerGUID,
		Urgent:            true,
		Story:             true,
	}
}

// envelopeJSON renders env as the server does before it encodes the body.
func envelopeJSON(t *testing.T, env *messages.Envelope) []byte {
	t.Helper()
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	return data
}

// firstInbound returns the first envelope tr delivers from its server. The
// second result is false when the FIPS-only refusal ended the test.
func firstInbound(t *testing.T, tr *HTTPTransport) (InboundEnvelope, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, closeFn, err := tr.OpenInbound(ctx, SignalAccount{ACI: "aci", Password: "pw"})
	if fipsOnlyRefused(t, err) {
		return InboundEnvelope{}, false
	}
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = closeFn() }()
	select {
	case env, ok := <-ch:
		if !ok {
			t.Fatal("channel closed before delivering an envelope")
		}
		return env, true
	case <-ctx.Done():
		t.Fatal("no envelope delivered")
	}
	return InboundEnvelope{}, false
}

// newWSServer starts an httptest server that upgrades to a websocket and
// writes the supplied frames once, then blocks until the client closes the
// connection so the delivered envelope stays readable.
func newWSServer(t *testing.T, frames ...[]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("ws accept: %v", err)
			return
		}
		ctx := r.Context()
		for _, frame := range frames {
			if err := conn.Write(ctx, websocket.MessageText, frame); err != nil {
				return
			}
		}
		_, _, _ = conn.Read(ctx)
		_ = conn.Close(websocket.StatusNormalClosure, "done")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestNewHTTPTransport_Validation rejects empty BaseURL, nil Logger, and
// a malformed URL, and accepts a valid config with a default timeout.
func TestNewHTTPTransport_Validation(t *testing.T) {
	if _, err := NewHTTPTransport(HTTPTransportConfig{Logger: noopLogger{}}); !IsKind(err, ErrKindInvalidInput) {
		t.Fatalf("empty BaseURL: want invalid_input, got %v", err)
	}
	if _, err := NewHTTPTransport(HTTPTransportConfig{BaseURL: "https://x"}); !IsKind(err, ErrKindInvalidInput) {
		t.Fatalf("nil Logger: want invalid_input, got %v", err)
	}
	if _, err := NewHTTPTransport(HTTPTransportConfig{BaseURL: "://bad", Logger: noopLogger{}}); !IsKind(err, ErrKindInvalidInput) {
		t.Fatalf("bad URL: want invalid_input, got %v", err)
	}
	for _, plain := range []string{"http://x", "HTTP://x", "ws://x", "x:8080", "//x", "https://"} {
		if _, err := NewHTTPTransport(HTTPTransportConfig{BaseURL: plain, Logger: noopLogger{}}); !IsKind(err, ErrKindInvalidInput) {
			t.Fatalf("BaseURL %q: want invalid_input, got %v", plain, err)
		}
	}
	tr, err := NewHTTPTransport(HTTPTransportConfig{BaseURL: "https://x", Logger: noopLogger{}})
	if err != nil {
		t.Fatalf("valid config: %v", err)
	}
	if tr.httpClient.Timeout == 0 {
		t.Fatalf("expected default timeout to be applied")
	}
}

// TestHTTPTransport_CreateVerificationSession returns the session ID and
// surfaces a transport error on a 500.
func TestHTTPTransport_CreateVerificationSession(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/verification/session" || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "sess-42"})
	}))
	id, err := tr.CreateVerificationSession(context.Background(), "+15551234567")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if id != "sess-42" {
		t.Fatalf("id = %q, want sess-42", id)
	}
}

func TestHTTPTransport_CreateVerificationSession_Error(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	if _, err := tr.CreateVerificationSession(context.Background(), "+1"); !IsKind(err, ErrKindTransport) {
		t.Fatalf("want transport error, got %v", err)
	}
}

// TestHTTPTransport_RequestVerificationCode posts the transport and
// captcha, and errors on a 400.
func TestHTTPTransport_RequestVerificationCode(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/code") || r.Method != http.MethodPost {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["transport"] != "sms" || body["captcha"] != "cap" {
			t.Errorf("unexpected body %+v", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	if err := tr.RequestVerificationCode(context.Background(), "sid", "sms", "cap"); err != nil {
		t.Fatalf("request: %v", err)
	}
}

func TestHTTPTransport_RequestVerificationCode_Error(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusBadRequest)
	}))
	if err := tr.RequestVerificationCode(context.Background(), "sid", "sms", ""); !IsKind(err, ErrKindTransport) {
		t.Fatalf("want transport, got %v", err)
	}
}

// TestHTTPTransport_SubmitVerificationCode puts the code and errors on
// failure.
func TestHTTPTransport_SubmitVerificationCode(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("want PUT, got %s", r.Method)
		}
		w.WriteHeader(http.StatusOK)
	}))
	if err := tr.SubmitVerificationCode(context.Background(), "sid", "123456"); err != nil {
		t.Fatalf("submit: %v", err)
	}
}

func TestHTTPTransport_SubmitVerificationCode_Error(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	if err := tr.SubmitVerificationCode(context.Background(), "sid", "bad"); !IsKind(err, ErrKindTransport) {
		t.Fatalf("want transport, got %v", err)
	}
}

// TestHTTPTransport_CompleteRegistration sends identity material and
// defaults the device ID to 1 when the server omits it.
func TestHTTPTransport_CompleteRegistration(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Errorf("missing Authorization header")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["identityKey"]; !ok {
			t.Errorf("identityKey not encoded: %+v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"uuid": "aci-1", "pni": "pni-1"})
	}))
	resp, err := tr.CompleteRegistration(context.Background(), RegistrationRequest{
		SessionID:      "sid",
		Number:         "+1",
		Password:       "pw",
		IdentityPublic: []byte{1, 2, 3},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.ACI != "aci-1" || resp.PNI != "pni-1" || resp.DeviceID != 1 {
		t.Fatalf("unexpected resp %+v", resp)
	}
}

func TestHTTPTransport_CompleteRegistration_Error(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "conflict", http.StatusConflict)
	}))
	if _, err := tr.CompleteRegistration(context.Background(), RegistrationRequest{}); !IsKind(err, ErrKindTransport) {
		t.Fatalf("want transport, got %v", err)
	}
}

// TestHTTPTransport_UploadPreKeys encodes the bundle and authenticates.
func TestHTTPTransport_UploadPreKeys(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/v2/keys" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") == "" {
			t.Errorf("missing auth")
		}
		w.WriteHeader(http.StatusOK)
	}))
	bundle := PreKeyBundleUpload{
		IdentityKey:     []byte{1},
		SignedPreKeyID:  7,
		SignedPreKeyPub: []byte{2},
		SignedPreKeySig: []byte{3},
		OneTimePreKeys:  []PreKeyMaterial{{ID: 1, Public: []byte{9}}},
		KyberPreKeys:    []KyberPreKeyMaterial{{ID: 2, Public: []byte{8}, Signature: []byte{7}}},
	}
	if err := tr.UploadPreKeys(context.Background(), SignalAccount{ACI: "aci", DeviceID: 1, Password: "pw"}, bundle); err != nil {
		t.Fatalf("upload: %v", err)
	}
}

func TestHTTPTransport_UploadPreKeys_Error(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusBadRequest)
	}))
	err := tr.UploadPreKeys(context.Background(), SignalAccount{ACI: "a"}, PreKeyBundleUpload{})
	if err == nil {
		t.Fatalf("expected error on 400")
	}
	requireTyped(t, err, "signalbridge.HTTPTransport.UploadPreKeys", ErrKindTransport)
}

// requireTyped fails unless err itself, not only something it wraps, is an
// *Error with the given op and kind.
func requireTyped(t *testing.T, err error, op string, kind ErrKind) {
	t.Helper()
	typed, ok := err.(*Error)
	if !ok {
		t.Fatalf("error is a %T, want an *Error: %v", err, err)
	}
	if typed.Op != op || typed.Kind != kind {
		t.Fatalf("error has op %q and kind %q, want %q and %q", typed.Op, typed.Kind, op, kind)
	}
}

// TestHTTPTransport_UploadPreKeys_Unreachable returns a typed error when the
// server cannot be reached at all.
func TestHTTPTransport_UploadPreKeys_Unreachable(t *testing.T) {
	tr, srv := newTransport(t, http.NotFoundHandler())
	srv.Close()
	err := tr.UploadPreKeys(context.Background(), SignalAccount{ACI: "a"}, PreKeyBundleUpload{})
	requireTyped(t, err, "signalbridge.HTTPTransport.UploadPreKeys", ErrKindTransport)
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		t.Fatalf("the cause is lost: %v", err)
	}
}

// TestHTTPTransport_Do_TypedErrors covers each way a request can fail before,
// during and after the exchange.
func TestHTTPTransport_Do_TypedErrors(t *testing.T) {
	const op = "signalbridge.HTTPTransport.do"
	ctx := context.Background()
	tr, srv := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	requireTyped(t, tr.do(ctx, http.MethodPost, "/", nil, make(chan int), nil), op, ErrKindInvalidInput)
	requireTyped(t, tr.do(ctx, "bad method", "/", nil, nil, nil), op, ErrKindInvalidInput)
	var out map[string]any
	requireTyped(t, tr.do(ctx, http.MethodGet, "/", nil, nil, &out), op, ErrKindTransport)
	srv.Close()
	requireTyped(t, tr.do(ctx, http.MethodGet, "/", nil, nil, nil), op, ErrKindTransport)
}

// TestHTTPTransport_PreKeyCount reads the server's remaining count.
func TestHTTPTransport_PreKeyCount(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]int{"count": 42})
	}))
	n, err := tr.PreKeyCount(context.Background(), SignalAccount{ACI: "a", Password: "p"})
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 42 {
		t.Fatalf("count = %d, want 42", n)
	}
}

func TestHTTPTransport_PreKeyCount_Error(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	if _, err := tr.PreKeyCount(context.Background(), SignalAccount{ACI: "a"}); !IsKind(err, ErrKindTransport) {
		t.Fatalf("want transport, got %v", err)
	}
}

// TestHTTPTransport_FetchPreKeyBundle decodes a matching device entry and
// base64-decodes the key material, skipping non-matching devices.
func TestHTTPTransport_FetchPreKeyBundle(t *testing.T) {
	enc := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	resp := signalapi.PreKeyResponseEntity{
		IdentityKey: enc([]byte{0xaa}),
		Devices: []signalapi.PreKeyResponseItemEntity{
			{DeviceId: 2, RegistrationId: 1}, // non-matching device, skipped
			{
				DeviceId:       1,
				RegistrationId: 55,
				SignedPreKey:   &signalapi.SignedPreKeyEntity{KeyId: 7, PublicKey: enc([]byte{0x01}), Signature: enc([]byte{0x02})},
				PreKey:         &signalapi.PreKeyEntity{KeyId: 8, PublicKey: enc([]byte{0x03})},
				PqPreKey:       &signalapi.KEMSignedPreKeyEntity{KeyId: 9, PublicKey: enc([]byte{0x04}), Signature: enc([]byte{0x05})},
			},
		},
	}
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v2/keys/") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(&resp)
	}))
	bundle, err := tr.FetchPreKeyBundle(context.Background(), SignalAccount{ACI: "a", Password: "p"}, "recip", 1)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if bundle.RegistrationID != 55 {
		t.Fatalf("registration id = %d, want 55", bundle.RegistrationID)
	}
	if bundle.SignedPreKeyID != 7 || bundle.PreKeyID != 8 || bundle.KyberPreKeyID != 9 {
		t.Fatalf("key ids wrong: %+v", bundle)
	}
	if len(bundle.IdentityKey) != 1 || bundle.IdentityKey[0] != 0xaa {
		t.Fatalf("identity key not decoded: %v", bundle.IdentityKey)
	}
}

// TestHTTPTransport_FetchedBundleEncryptsToItsOwner: a bundle made by the
// package's own store survives the service's wire form. Alice encrypts with
// what the transport fetched and Bob reads the text.
func TestHTTPTransport_FetchedBundleEncryptsToItsOwner(t *testing.T) {
	alice, bob, published, ok := newPublishedBundle(t)
	if !ok {
		return
	}
	enc := base64.StdEncoding.EncodeToString
	resp := signalapi.PreKeyResponseEntity{
		IdentityKey: enc(published.IdentityKey),
		Devices: []signalapi.PreKeyResponseItemEntity{{
			DeviceId:       uint64(published.DeviceID),
			RegistrationId: published.RegistrationID,
			SignedPreKey: &signalapi.SignedPreKeyEntity{
				KeyId: uint64(published.SignedPreKeyID), PublicKey: enc(published.SignedPreKeyPub), Signature: enc(published.SignedPreKeySig),
			},
			PreKey: &signalapi.PreKeyEntity{KeyId: uint64(published.PreKeyID), PublicKey: enc(published.PreKeyPub)},
			PqPreKey: &signalapi.KEMSignedPreKeyEntity{
				KeyId: uint64(published.KyberPreKeyID), PublicKey: enc(published.KyberPreKeyPub), Signature: enc(published.KyberPreKeySig),
			},
		}},
	}
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := json.NewEncoder(w).Encode(&resp); err != nil {
			t.Errorf("encode the bundle: %v", err)
		}
	}))
	fetched, err := tr.FetchPreKeyBundle(context.Background(), SignalAccount{ACI: bundleAliceACI, Password: "p"}, bundleBobACI, 1)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	envs, err := encryptWithBundle(alice, fetched)
	if err != nil {
		t.Fatalf("encrypt with the fetched bundle: %v", err)
	}
	requireHelloBob(t, bob, envs)
}

func TestHTTPTransport_FetchPreKeyBundle_Error(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusNotFound)
	}))
	if _, err := tr.FetchPreKeyBundle(context.Background(), SignalAccount{ACI: "a"}, "r", 1); !IsKind(err, ErrKindTransport) {
		t.Fatalf("want transport, got %v", err)
	}
}

// TestHTTPTransport_FetchPreKeyBundle_MalformedOneTimePreKey asserts that a
// one-time pre-key the server sent but the bridge cannot decode is an error,
// not a bundle without a one-time pre-key.
func TestHTTPTransport_FetchPreKeyBundle_MalformedOneTimePreKey(t *testing.T) {
	for name, key := range map[string]string{"bad base64": "!!", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(&signalapi.PreKeyResponseEntity{
					Devices: []signalapi.PreKeyResponseItemEntity{{
						DeviceId: 1,
						PreKey:   &signalapi.PreKeyEntity{KeyId: 8, PublicKey: key},
					}},
				})
			}))
			if _, err := tr.FetchPreKeyBundle(context.Background(), SignalAccount{ACI: "a"}, "r", 1); !IsKind(err, ErrKindProtocol) {
				t.Fatalf("want a protocol error, got %v", err)
			}
		})
	}
}

// TestHTTPTransport_SendEnvelope dispatches and reports needsSync.
func TestHTTPTransport_SendEnvelope(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || !strings.HasPrefix(r.URL.Path, "/v1/messages/") {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]bool{"needsSync": true})
	}))
	res, err := tr.SendEnvelope(context.Background(), SignalAccount{ACI: "a", Password: "p"}, OutboundEnvelope{
		DestinationACI:    "dest",
		DestinationDevice: 1,
		Content:           []byte{1, 2},
		Timestamp:         99,
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if !res.NeedsSync {
		t.Fatalf("expected needsSync true")
	}
}

func TestHTTPTransport_SendEnvelope_RateLimited(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	_, err := tr.SendEnvelope(context.Background(), SignalAccount{ACI: "a"}, OutboundEnvelope{DestinationACI: "d"})
	if !IsKind(err, ErrKindRateLimited) {
		t.Fatalf("want rate_limited, got %v", err)
	}
}

// TestHTTPTransport_AckInbound deletes the envelope by its server GUID.
func TestHTTPTransport_AckInbound(t *testing.T) {
	var calls atomic.Int32
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodDelete {
			t.Errorf("want DELETE, got %s", r.Method)
		}
		if r.URL.Path != "/v1/messages/uuid/"+testServerGUID {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	if err := tr.AckInbound(context.Background(), SignalAccount{ACI: "a", Password: "p"}, testServerGUID); err != nil {
		t.Fatalf("ack: %v", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("server got %d requests, want 1", n)
	}
}

// TestHTTPTransport_AckInbound_RefusesBadGUID: an empty or malformed GUID is
// refused before any request.
func TestHTTPTransport_AckInbound_RefusesBadGUID(t *testing.T) {
	var calls atomic.Int32
	tr, _ := newTransport(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	for _, guid := range []string{
		"", "77", "../../keys", testServerGUID + "/x", testServerGUID + "?a=b", "{" + testServerGUID + "}",
		"urn:uuid:" + testServerGUID, strings.ReplaceAll(testServerGUID, "-", ""), strings.Replace(testServerGUID, "-", "/", 1),
	} {
		if err := tr.AckInbound(context.Background(), SignalAccount{ACI: "a"}, guid); !IsKind(err, ErrKindInvalidInput) {
			t.Errorf("AckInbound(%q) = %v, want invalid_input", guid, err)
		}
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("server got %d requests, want none", n)
	}
}

func TestHTTPTransport_AckInbound_Error(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	if err := tr.AckInbound(context.Background(), SignalAccount{ACI: "a"}, testServerGUID); !IsKind(err, ErrKindTransport) {
		t.Fatalf("want transport, got %v", err)
	}
}

// TestHTTPTransport_OpenInbound dials the websocket and streams inbound
// envelopes parsed from JSON frames. Exercises OpenInbound, drainInbound,
// and envelopeFromWSFrame end-to-end against a real WS handshake.
func TestHTTPTransport_OpenInbound(t *testing.T) {
	if fips140.Enforced() {
		// The RFC 6455 handshake needs SHA-1, so no websocket server can
		// start; OpenInbound refuses before it dials.
		tr, err := NewHTTPTransport(HTTPTransportConfig{BaseURL: "https://127.0.0.1:1", Logger: noopLogger{}})
		if err != nil {
			t.Fatalf("transport: %v", err)
		}
		_, _, err = tr.OpenInbound(context.Background(), SignalAccount{ACI: "aci", Password: "pw"})
		requireFIPSOnlyRefusal(t, err)
		return
	}
	frame := wsRequestFrame(t, "PUT", "/api/v1/message", envelopeJSON(t, testEnvelope("payload")))
	srv := newWSServer(t, frame)
	tr := trustingTransport(t, srv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, closeFn, err := tr.OpenInbound(ctx, SignalAccount{ACI: "aci", Password: "pw"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	select {
	case env, ok := <-ch:
		if !ok {
			t.Fatalf("channel closed before delivering envelope")
		}
		if string(env.Content) != "payload" {
			t.Fatalf("content = %q, want payload", env.Content)
		}
	case <-ctx.Done():
		t.Fatalf("context cancelled before envelope")
	}
	if err := closeFn(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// TestHTTPTransport_OpenInboundDecodesEnvelope: every field of the server's
// envelope reaches the caller, from a JSON and from a protobuf frame.
func TestHTTPTransport_OpenInboundDecodesEnvelope(t *testing.T) {
	want := InboundEnvelope{
		ID:                1,
		Type:              3,
		SourceACI:         "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		SourceDeviceID:    2,
		DestinationACI:    "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
		DestinationDevice: 1,
		Timestamp:         1700000000001,
		ServerTimestamp:   1700000000002,
		Content:           []byte("payload"),
		ServerGUID:        testServerGUID,
		Urgent:            true,
		Story:             true,
	}
	jsonFrame := wsRequestFrame(t, "PUT", "/api/v1/message", envelopeJSON(t, testEnvelope("payload")))
	msg, err := signalws.UnmarshalFrame(jsonFrame, signalws.FrameFormatJSON)
	if err != nil {
		t.Fatalf("unmarshal frame: %v", err)
	}
	protobufFrame, err := signalws.MarshalFrame(msg, signalws.FrameFormatProtobuf)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	for name, frame := range map[string][]byte{"json": jsonFrame, "protobuf": protobufFrame} {
		t.Run(name, func(t *testing.T) {
			env, ok := firstInbound(t, trustingTransport(t, newWSServer(t, frame)))
			if ok && !reflect.DeepEqual(env, want) {
				t.Fatalf("envelope = %+v, want %+v", env, want)
			}
		})
	}
}

// TestHTTPTransport_OpenInboundRelaysMessagesOnly: a PUT to another path is
// not delivered, even when its body is an envelope.
func TestHTTPTransport_OpenInboundRelaysMessagesOnly(t *testing.T) {
	other := wsRequestFrame(t, "PUT", "/api/v1/call/signal", envelopeJSON(t, testEnvelope("call")))
	message := wsRequestFrame(t, "PUT", "/api/v1/message", envelopeJSON(t, testEnvelope("payload")))
	env, ok := firstInbound(t, trustingTransport(t, newWSServer(t, other, message)))
	if ok && string(env.Content) != "payload" {
		t.Fatalf("content = %q, want the message only", env.Content)
	}
}

// TestHTTPTransport_OpenInbound_DialError surfaces a transport error when
// the handshake cannot be completed.
func TestHTTPTransport_OpenInbound_DialError(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no upgrade", http.StatusBadRequest)
	}))
	_, _, err := tr.OpenInbound(context.Background(), SignalAccount{ACI: "a"})
	if fipsOnlyRefused(t, err) {
		return
	}
	if !IsKind(err, ErrKindTransport) {
		t.Fatalf("want transport, got %v", err)
	}
}

// TestHTTPTransport_TLS13Only: REST calls and the WebSocket refuse a server
// that stops at TLS 1.2, with no TLS configuration and with one that allows
// TLS 1.2. Against a TLS 1.3 server the default transport gets as far as the
// certificate, which the system roots do not trust.
func TestHTTPTransport_TLS13Only(t *testing.T) {
	serve := func(t *testing.T, maxVersion uint16) *httptest.Server {
		t.Helper()
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "sess"})
		}))
		srv.TLS = &tls.Config{MaxVersion: maxVersion}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return srv
	}
	const versionRefused, untrusted = "protocol version", "certificate"
	for _, tc := range []struct {
		name       string
		maxVersion uint16
		callerCfg  *tls.Config
		want       string
	}{
		{name: "default config, TLS 1.2 server", maxVersion: tls.VersionTLS12, want: versionRefused},
		{name: "caller allows TLS 1.2, TLS 1.2 server", maxVersion: tls.VersionTLS12, callerCfg: &tls.Config{MinVersion: tls.VersionTLS12}, want: versionRefused},
		{name: "caller stops at TLS 1.2, TLS 1.2 server", maxVersion: tls.VersionTLS12, callerCfg: &tls.Config{MaxVersion: tls.VersionTLS12}, want: versionRefused},
		{name: "default config, TLS 1.3 server", maxVersion: tls.VersionTLS13, want: untrusted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := serve(t, tc.maxVersion)
			tr, err := NewHTTPTransport(HTTPTransportConfig{BaseURL: srv.URL, TLSClientConfig: tc.callerCfg, Logger: noopLogger{}})
			if err != nil {
				t.Fatalf("transport: %v", err)
			}
			if _, err := tr.CreateVerificationSession(context.Background(), "+15551234567"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("REST: error = %v, want one naming %q", err, tc.want)
			}
			_, _, err = tr.OpenInbound(context.Background(), SignalAccount{ACI: "a", Password: "p"})
			if fipsOnlyRefused(t, err) {
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("WebSocket: error = %v, want one naming %q", err, tc.want)
			}
		})
	}
	t.Run("the caller's config is not changed", func(t *testing.T) {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if _, err := NewHTTPTransport(HTTPTransportConfig{BaseURL: "https://x", TLSClientConfig: cfg, Logger: noopLogger{}}); err != nil {
			t.Fatalf("transport: %v", err)
		}
		if cfg.MinVersion != tls.VersionTLS12 {
			t.Fatalf("caller MinVersion = %#x, want it left at TLS 1.2", cfg.MinVersion)
		}
	})
}

// TestHTTPTransport_RefusesPlaintextRedirect: neither REST calls nor the
// WebSocket follow a redirect from the go-signal server to an http:// address.
func TestHTTPTransport_RefusesPlaintextRedirect(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { plainHits.Add(1) }))
	t.Cleanup(plain.Close)
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusTemporaryRedirect)
	}))
	const want = "plain-text"
	if _, err := tr.CreateVerificationSession(context.Background(), "+15551234567"); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("REST: error = %v, want one naming %q", err, want)
	}
	_, _, err := tr.OpenInbound(context.Background(), SignalAccount{ACI: "a", Password: "p"})
	if !fipsOnlyRefused(t, err) && (err == nil || !strings.Contains(err.Error(), want)) {
		t.Errorf("WebSocket: error = %v, want one naming %q", err, want)
	}
	if n := plainHits.Load(); n != 0 {
		t.Errorf("the plain-text server got %d requests, want none", n)
	}
}

// TestHTTPTransport_RedirectLimit: a redirect loop over https ends.
func TestHTTPTransport_RedirectLimit(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Path, http.StatusTemporaryRedirect)
	}))
	if _, err := tr.CreateVerificationSession(context.Background(), "+15551234567"); err == nil || !strings.Contains(err.Error(), "too many redirects") {
		t.Fatalf("error = %v, want too many redirects", err)
	}
}

// TestBasicAuth_Encoding produces a decodable RFC 7617 credential.
func TestBasicAuth_Encoding(t *testing.T) {
	cred := basicAuth("user", "pass")
	if !strings.HasPrefix(cred, "Basic ") {
		t.Fatalf("missing Basic prefix: %q", cred)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(cred, "Basic "))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(raw) != "user:pass" {
		t.Fatalf("decoded = %q", raw)
	}
}

// TestAuthHeaders_DeviceSuffix appends the device id to the login when the
// account runs as a secondary device.
func TestAuthHeaders_DeviceSuffix(t *testing.T) {
	tr, _ := newTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	primary := tr.authHeaders(SignalAccount{ACI: "aci", DeviceID: 1, Password: "pw"})
	secondary := tr.authHeaders(SignalAccount{ACI: "aci", DeviceID: 3, Password: "pw"})
	decode := func(h string) string {
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(h, "Basic "))
		return string(raw)
	}
	if got := decode(primary["Authorization"]); got != "aci:pw" {
		t.Fatalf("primary login = %q, want aci:pw", got)
	}
	if got := decode(secondary["Authorization"]); got != "aci.3:pw" {
		t.Fatalf("secondary login = %q, want aci.3:pw", got)
	}
}

// TestEncodePreKeys_Encoding renders one-time pre-keys as base64 records.
func TestEncodePreKeys_Encoding(t *testing.T) {
	out := encodePreKeys([]PreKeyMaterial{{ID: 5, Public: []byte{0xde}}})
	if len(out) != 1 {
		t.Fatalf("len = %d", len(out))
	}
	if out[0]["keyId"] != uint32(5) {
		t.Fatalf("keyId = %v", out[0]["keyId"])
	}
	if out[0]["publicKey"] != base64.StdEncoding.EncodeToString([]byte{0xde}) {
		t.Fatalf("publicKey encoding wrong: %v", out[0]["publicKey"])
	}
	if len(encodePreKeys(nil)) != 0 {
		t.Fatalf("nil input should yield empty slice")
	}
}

// TestEncodeKyberPreKeys_Encoding renders Kyber pre-keys with signatures.
func TestEncodeKyberPreKeys_Encoding(t *testing.T) {
	out := encodeKyberPreKeys([]KyberPreKeyMaterial{{ID: 6, Public: []byte{0x01}, Signature: []byte{0x02}}})
	if len(out) != 1 {
		t.Fatalf("len = %d", len(out))
	}
	if out[0]["signature"] != base64.StdEncoding.EncodeToString([]byte{0x02}) {
		t.Fatalf("signature encoding wrong: %v", out[0]["signature"])
	}
}

// TestEnvelopeFromWSFrame_Filters rejects nil frames, frames without a
// request, and non-PUT verbs; accepts a PUT message frame and decodes its
// base64 body.
func TestEnvelopeFromWSFrame_Filters(t *testing.T) {
	if _, ok, err := envelopeFromWSFrame(nil); ok || err != nil {
		t.Fatalf("nil frame should be rejected, err = %v", err)
	}
	if _, ok, err := envelopeFromWSFrame(&signalws.WebSocketMessage{Type: "response"}); ok || err != nil {
		t.Fatalf("frame without request should be rejected, err = %v", err)
	}
	getFrame := &signalws.WebSocketMessage{Request: &signalws.WebSocketRequest{Verb: "GET", Path: "/x"}}
	if _, ok, err := envelopeFromWSFrame(getFrame); ok || err != nil {
		t.Fatalf("non-PUT verb should be rejected, err = %v", err)
	}
	for _, path := range []string{"/api/v1/call/signal", "/api/v1/message/", ""} {
		frame := &signalws.WebSocketMessage{Request: &signalws.WebSocketRequest{Verb: "PUT", Path: path, Body: "not base64!"}}
		if _, ok, err := envelopeFromWSFrame(frame); ok || err != nil {
			t.Fatalf("PUT %q should be ignored, err = %v", path, err)
		}
	}
	putFrame := &signalws.WebSocketMessage{Request: &signalws.WebSocketRequest{
		ID:   7,
		Verb: "PUT",
		Path: "/api/v1/message",
		Body: base64.StdEncoding.EncodeToString(envelopeJSON(t, testEnvelope("hello"))),
	}}
	env, ok, err := envelopeFromWSFrame(putFrame)
	if !ok || err != nil {
		t.Fatalf("PUT message frame should be accepted, err = %v", err)
	}
	if env.ID != 7 || string(env.Content) != "hello" {
		t.Fatalf("unexpected envelope %+v", env)
	}
}

// warnRecorder is a Logger that keeps the warnings and the errors they carry.
type warnRecorder struct {
	noopLogger
	mu    *sync.Mutex
	lines *[]string
	err   error
}

func newWarnRecorder() warnRecorder {
	return warnRecorder{mu: &sync.Mutex{}, lines: &[]string{}}
}

func (l warnRecorder) WithError(err error) interfaces.Logger {
	l.err = err
	return l
}

func (l warnRecorder) Warn(msg string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*l.lines = append(*l.lines, fmt.Sprint(msg, args, l.err))
}

func (l warnRecorder) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(*l.lines, "\n")
}

// TestHTTPTransport_OpenInboundRefusesMalformedBody: a message whose body is
// not a complete envelope is logged without its content and not delivered; the
// next message still is.
func TestHTTPTransport_OpenInboundRefusesMalformedBody(t *testing.T) {
	const secret = "never-in-a-log"
	changed := func(change func(*messages.Envelope)) string {
		env := testEnvelope(secret)
		change(env)
		return base64.StdEncoding.EncodeToString(envelopeJSON(t, env))
	}
	encoded := func(body string) string { return base64.StdEncoding.EncodeToString([]byte(body)) }
	for _, tc := range []struct{ name, body, want string }{
		{"empty", "", "not a JSON envelope"},
		{"not base64", "\x00\x01" + secret + "!!", "not base64"},
		{"not JSON", encoded(secret), "not a JSON envelope"},
		{"wrong JSON type", encoded(`{"type":"` + secret + `"}`), "not a JSON envelope"},
		{"empty object", encoded(`{}`), "no type"},
		{"no type", changed(func(e *messages.Envelope) { e.Type = 0 }), "no type"},
		{"no GUID", changed(func(e *messages.Envelope) { e.ServerGUID = "" }), "server GUID"},
		{"malformed GUID", changed(func(e *messages.Envelope) { e.ServerGUID = secret }), "server GUID"},
		{"device out of range", changed(func(e *messages.Envelope) { e.DestinationDevice = math.MaxUint32 + 1 }), "out of range"},
		{"timestamp out of range", changed(func(e *messages.Envelope) { e.Timestamp = math.MaxInt64 + 1 }), "out of range"},
		{"server timestamp out of range", changed(func(e *messages.Envelope) { e.ServerTimestamp = math.MaxInt64 + 1 }), "out of range"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad, err := signalws.MarshalFrame(&signalws.WebSocketMessage{
				Type:    "request",
				Request: &signalws.WebSocketRequest{ID: 9, Verb: "PUT", Path: "/api/v1/message", Body: tc.body},
			}, signalws.FrameFormatJSON)
			if err != nil {
				t.Fatalf("marshal frame: %v", err)
			}
			good := wsRequestFrame(t, "PUT", "/api/v1/message", envelopeJSON(t, testEnvelope("payload")))
			tr := trustingTransport(t, newWSServer(t, bad, good))
			log := newWarnRecorder()
			tr.logger = log
			env, ok := firstInbound(t, tr)
			if !ok {
				return
			}
			if string(env.Content) != "payload" {
				t.Fatalf("content = %q, want the next message", env.Content)
			}
			got := log.text()
			if !strings.Contains(got, tc.want) {
				t.Errorf("log = %q, want it to name %q", got, tc.want)
			}
			if strings.Contains(got, secret) || strings.Contains(got, encoded(secret)) {
				t.Errorf("log = %q carries the body", got)
			}
		})
	}
}
