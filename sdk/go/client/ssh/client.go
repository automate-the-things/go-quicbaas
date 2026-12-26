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
	"encoding/base64"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	gossh "golang.org/x/crypto/ssh"

	xkmssession "github.com/jeremyhahn/go-xkms/pkg/ssh/session"
	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// ImportKeyRequest is the wire envelope for Keys().Import. It is the xkms
// ImportRequest plus the base64-encoded passphrase: the xkms contract passes
// the passphrase as a secure.PassphraseProvider callback, which cannot cross
// a transport, so the client resolves it and ships the encoded form. The
// field name matches the REST server's existing body so all six transports
// share one shape.
type ImportKeyRequest struct {
	Scope         string `json:"scope"`
	Owner         string `json:"owner"`
	Name          string `json:"name"`
	Comment       string `json:"comment,omitempty"`
	PEM           []byte `json:"pem"`
	PassphraseB64 string `json:"passphrase_b64,omitempty"`
}

// NewClient returns the transport-backed SSH client. Every verb routes over
// the supplied QuicBaaS transport, so the same client works on embedded,
// REST, gRPC, QUIC, MCP, and Unix.
func NewClient(t transport.Transport) Client {
	return &client{t: t}
}

// client is the transport-backed Client.
type client struct {
	t transport.Transport
}

// Keys returns the key-management sub-client.
func (c *client) Keys() KeysClient { return &keysClient{t: c.t} }

// KnownHosts returns the host-key pin sub-client.
func (c *client) KnownHosts() KnownHostsClient { return &knownHostsClient{t: c.t} }

// AuthorizedKeys returns the authorized_keys sub-client.
func (c *client) AuthorizedKeys() AuthorizedKeysClient { return &authorizedKeysClient{t: c.t} }

// Session returns the session-dial sub-client. Dial connects from the
// caller's own process, as every go-xkms transport does: the private key
// stays on the server (each signature goes through Keys().Signer) and the
// host key is checked against the server's pins (KnownHosts().Callback).
// The server never carries the SSH byte stream, so it is not a jump host.
func (c *client) Session() SessionClient {
	return sessionClient{keys: &keysClient{t: c.t}, hosts: &knownHostsClient{t: c.t}}
}

// Console reports Unimplemented: an interactive console needs a persistent
// byte stream, which no QuicBaaS transport carries. This mirrors go-xkms,
// whose gRPC and MCP transports refuse Console too.
func (c *client) Console(_ context.Context, _ ConsoleConnectRequest, _ ConsoleConfig) (ConsoleSession, error) {
	return nil, errors.NewUnimplemented("ssh.Console",
		"interactive console is a local capability; use Keys().Signer with a local dialer")
}

// Close releases client resources. The transport is owned by the parent SDK
// client, so this is a no-op and is safe to call repeatedly.
func (c *client) Close() error { return nil }

// =============================================================================
// Keys
// =============================================================================

// keysClient implements KeysClient over a QuicBaaS transport.
type keysClient struct {
	t transport.Transport
}

// Generate creates a new SSH key.
func (k *keysClient) Generate(ctx context.Context, req GenerateRequest) (*Key, error) {
	const op = "ssh.Keys.Generate"
	if err := requireContext(ctx, op); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, errors.NewInvalidInput(op, "name is required")
	}
	resp, err := k.t.Request(ctx, ServiceName, MethodGenerateKey, &req)
	if err != nil {
		return nil, err
	}
	return decodeKey(op, resp)
}

// Import ingests a PEM-encoded private key. When provider is non-nil it is
// invoked once for the passphrase; the plaintext is base64-encoded straight
// out of the mlocked buffer and the buffer is destroyed immediately.
func (k *keysClient) Import(ctx context.Context, req ImportRequest, provider secure.PassphraseProvider) (*Key, error) {
	const op = "ssh.Keys.Import"
	if err := requireContext(ctx, op); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, errors.NewInvalidInput(op, "name is required")
	}
	if len(req.PEM) == 0 {
		return nil, errors.NewInvalidInput(op, "pem is required")
	}
	wire := &ImportKeyRequest{
		Scope:   req.Scope,
		Owner:   req.Owner,
		Name:    req.Name,
		Comment: req.Comment,
		PEM:     req.PEM,
	}
	if provider != nil {
		buf, perr := provider.Passphrase(ctx, "SSH key passphrase: ")
		if perr != nil {
			return nil, perr
		}
		perr = buf.WithBytes(func(p []byte) error {
			//secure:unborrowed injected-interface REST import wire format requires base64 text and clears it after the request.
			wire.PassphraseB64 = base64.StdEncoding.EncodeToString(p)
			return nil
		})
		buf.Destroy()
		if perr != nil {
			return nil, perr
		}
	}
	resp, err := k.t.Request(ctx, ServiceName, MethodImportKey, wire)
	if wire.PassphraseB64 != "" {
		secure.Wipe([]byte(wire.PassphraseB64))
		wire.PassphraseB64 = ""
	}
	if err != nil {
		return nil, err
	}
	return decodeKey(op, resp)
}

// Get loads metadata for a single key.
func (k *keysClient) Get(ctx context.Context, req GetKeyRequest) (*Key, error) {
	const op = "ssh.Keys.Get"
	if err := requireContext(ctx, op); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, errors.NewInvalidInput(op, "name is required")
	}
	resp, err := k.t.Request(ctx, ServiceName, MethodGetKey, &req)
	if err != nil {
		return nil, err
	}
	return decodeKey(op, resp)
}

// List enumerates keys for the (scope, owner) pair.
func (k *keysClient) List(ctx context.Context, req ListKeysRequest) ([]*Key, error) {
	const op = "ssh.Keys.List"
	if err := requireContext(ctx, op); err != nil {
		return nil, err
	}
	resp, err := k.t.Request(ctx, ServiceName, MethodListKeys, &req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return []*Key{}, nil
	}
	list, ok := resp.(*ListKeysResponse)
	if !ok {
		return nil, errors.NewInternal(op, "invalid response type")
	}
	if list.Items == nil {
		return []*Key{}, nil
	}
	return list.Items, nil
}

// Delete removes a key.
func (k *keysClient) Delete(ctx context.Context, req DeleteKeyRequest) error {
	const op = "ssh.Keys.Delete"
	if err := requireContext(ctx, op); err != nil {
		return err
	}
	if req.Name == "" {
		return errors.NewInvalidInput(op, "name is required")
	}
	_, err := k.t.Request(ctx, ServiceName, MethodDeleteKey, &req)
	return err
}

// ExportPublic returns the authorized_keys-format public half.
func (k *keysClient) ExportPublic(ctx context.Context, req ExportRequest) (*PublicKey, error) {
	const op = "ssh.Keys.ExportPublic"
	if err := requireContext(ctx, op); err != nil {
		return nil, err
	}
	if req.Name == "" {
		return nil, errors.NewInvalidInput(op, "name is required")
	}
	resp, err := k.t.Request(ctx, ServiceName, MethodExportPublicKey, &req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.NewInternal(op, "server returned no public key")
	}
	pub, ok := resp.(*PublicKey)
	if !ok {
		return nil, errors.NewInternal(op, "invalid response type")
	}
	return pub, nil
}

// Signer returns a forward-signing ssh.Signer: the public half is fetched
// once and every Sign call ships only the digest, so the private key never
// leaves the server-side store.
func (k *keysClient) Signer(ctx context.Context, req GetKeyRequest) (gossh.Signer, error) {
	return k.newRemoteSigner(ctx, req)
}

// newRemoteSigner builds the server-held key's signer. Its signing RPCs run
// under context.Background() unless the caller sets its ctx.
func (k *keysClient) newRemoteSigner(ctx context.Context, req GetKeyRequest) (*remoteSigner, error) {
	const op = "ssh.Keys.Signer"
	pub, err := k.ExportPublic(ctx, ExportRequest{Scope: req.Scope, Owner: req.Owner, Name: req.Name})
	if err != nil {
		return nil, err
	}
	parsed, _, _, _, perr := gossh.ParseAuthorizedKey([]byte(pub.Line))
	if perr != nil {
		return nil, errors.Wrap(perr, errors.CodeInternal, op, "failed to parse exported public key")
	}
	return &remoteSigner{t: k.t, ref: req, pub: parsed}, nil
}

// remoteSigner delegates each signature to the server over the transport.
type remoteSigner struct {
	t   transport.Transport
	ref GetKeyRequest
	pub gossh.PublicKey
	// ctx bounds the signing RPC. Session.Dial sets it to the dial's
	// deadline-bound context; a signer from Keys().Signer leaves it nil and
	// signs under context.Background().
	ctx context.Context
}

var _ gossh.AlgorithmSigner = (*remoteSigner)(nil)

// PublicKey returns the signer's public half.
func (s *remoteSigner) PublicKey() gossh.PublicKey { return s.pub }

// Sign ships the digest to the server and returns the resulting signature.
// The io.Reader is ignored: randomness is the server's responsibility, which
// is where the private key lives.
func (s *remoteSigner) Sign(r io.Reader, data []byte) (*gossh.Signature, error) {
	return s.SignWithAlgorithm(r, data, "")
}

// SignWithAlgorithm signs data on the server with the named SSH signature
// algorithm, e.g. rsa-sha2-256 or rsa-sha2-512 for an RSA key. An empty
// algorithm signs with the key's default algorithm. Implementing
// ssh.AlgorithmSigner lets an SSH client negotiate the RSA SHA-2 algorithms.
func (s *remoteSigner) SignWithAlgorithm(_ io.Reader, data []byte, algorithm string) (*gossh.Signature, error) {
	const op = "ssh.Keys.Signer.Sign"
	if len(data) == 0 {
		return nil, errors.NewInvalidInput(op, "digest is required")
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	resp, err := s.t.Request(ctx, ServiceName, MethodSignDigest, &SignRequest{
		Scope:     s.ref.Scope,
		Owner:     s.ref.Owner,
		Name:      s.ref.Name,
		Digest:    data,
		Algorithm: algorithm,
	})
	if err != nil {
		return nil, err
	}
	sig, ok := resp.(*SignResponse)
	if !ok || sig == nil {
		return nil, errors.NewInternal(op, "invalid response type")
	}
	return &gossh.Signature{Format: sig.Format, Blob: sig.Blob, Rest: sig.Rest}, nil
}

// =============================================================================
// Known hosts
// =============================================================================

// knownHostsClient implements KnownHostsClient over a QuicBaaS transport.
type knownHostsClient struct {
	t transport.Transport
}

// Add pins a host key. PublicKey (an authorized_keys-format line) is
// required: the store trusts only the full key and derives the pin's
// fingerprint and algorithm from it.
func (k *knownHostsClient) Add(ctx context.Context, req AddKnownHostRequest) error {
	const op = "ssh.KnownHosts.Add"
	if err := requireContext(ctx, op); err != nil {
		return err
	}
	if req.Host == "" {
		return errors.NewInvalidInput(op, "host is required")
	}
	if req.PublicKey == "" {
		return errors.NewInvalidInput(op, "public key is required")
	}
	_, err := k.t.Request(ctx, ServiceName, MethodAddKnownHost, &req)
	return err
}

// List enumerates pinned host keys.
func (k *knownHostsClient) List(ctx context.Context, req ListKnownHostsRequest) ([]*Pin, error) {
	const op = "ssh.KnownHosts.List"
	if err := requireContext(ctx, op); err != nil {
		return nil, err
	}
	resp, err := k.t.Request(ctx, ServiceName, MethodListKnownHosts, &req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return []*Pin{}, nil
	}
	list, ok := resp.(*ListKnownHostsResponse)
	if !ok {
		return nil, errors.NewInternal(op, "invalid response type")
	}
	if list.Items == nil {
		return []*Pin{}, nil
	}
	return list.Items, nil
}

// Remove deletes a pinned host key.
func (k *knownHostsClient) Remove(ctx context.Context, req RemoveKnownHostRequest) error {
	const op = "ssh.KnownHosts.Remove"
	if err := requireContext(ctx, op); err != nil {
		return err
	}
	if req.Host == "" {
		return errors.NewInvalidInput(op, "host is required")
	}
	_, err := k.t.Request(ctx, ServiceName, MethodRemoveKnownHost, &req)
	return err
}

// Verify compares a received host key against the pin store. Host-key trust
// is decided where the connection is made, so the comparison is local over a
// scoped List — the same posture every remote go-xkms transport takes.
func (k *knownHostsClient) Verify(ctx context.Context, scope, owner, host string, received gossh.PublicKey) error {
	const op = "ssh.KnownHosts.Verify"
	if received == nil {
		return errors.NewInvalidInput(op, "received host key is required")
	}
	pins, err := k.List(ctx, ListKnownHostsRequest{Scope: scope, Owner: owner})
	if err != nil {
		return err
	}
	want := gossh.FingerprintSHA256(received)
	for _, p := range pins {
		if p.Host != host {
			continue
		}
		if p.Fingerprint == want {
			return nil
		}
		return &HostKeyMismatchError{Host: host, Expected: p.Fingerprint, Received: want}
	}
	return errors.NewNotFound(op, "no host pin for "+host)
}

// Callback returns an ssh.HostKeyCallback backed by Verify.
func (k *knownHostsClient) Callback(ctx context.Context, scope, owner string) gossh.HostKeyCallback {
	return func(hostname string, _ net.Addr, key gossh.PublicKey) error {
		return k.Verify(ctx, scope, owner, stripPort(hostname), key)
	}
}

// HostKeyMismatchError reports that a host presented a key that does not
// match its pin. It is a distinct type (not a generic error code) because
// callers must be able to tell "unknown host" from "host key changed".
type HostKeyMismatchError struct {
	Host     string
	Expected string
	Received string
}

// Error implements the error interface.
func (e *HostKeyMismatchError) Error() string {
	return "ssh/known_hosts: host key mismatch for " + e.Host +
		": expected " + e.Expected + ", received " + e.Received
}

// stripPort removes the ":port" suffix golang.org/x/crypto/ssh appends to the
// hostname it passes to a HostKeyCallback.
func stripPort(hostname string) string {
	if host, _, err := net.SplitHostPort(hostname); err == nil {
		return host
	}
	return hostname
}

// =============================================================================
// Authorized keys
// =============================================================================

// authorizedKeysClient implements AuthorizedKeysClient over a transport.
type authorizedKeysClient struct {
	t transport.Transport
}

// Add persists an authorized_keys entry.
func (a *authorizedKeysClient) Add(ctx context.Context, req AddAuthorizedKeyRequest) error {
	const op = "ssh.AuthorizedKeys.Add"
	if err := requireContext(ctx, op); err != nil {
		return err
	}
	if req.Name == "" {
		return errors.NewInvalidInput(op, "name is required")
	}
	if req.Line == "" {
		return errors.NewInvalidInput(op, "line is required")
	}
	_, err := a.t.Request(ctx, ServiceName, MethodAddAuthorizedKey, &req)
	return err
}

// Get returns one authorized entry by name. Resolved from the scoped List so
// the wire surface stays minimal (the same approach go-xkms takes on gRPC).
func (a *authorizedKeysClient) Get(ctx context.Context, scope, owner, name string) (*AuthorizedEntry, error) {
	const op = "ssh.AuthorizedKeys.Get"
	if name == "" {
		return nil, errors.NewInvalidInput(op, "name is required")
	}
	entries, err := a.List(ctx, ListAuthorizedKeysRequest{Scope: scope, Owner: owner})
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	return nil, errors.NewNotFound(op, "no authorized key named "+name)
}

// List enumerates authorized entries.
func (a *authorizedKeysClient) List(ctx context.Context, req ListAuthorizedKeysRequest) ([]*AuthorizedEntry, error) {
	const op = "ssh.AuthorizedKeys.List"
	if err := requireContext(ctx, op); err != nil {
		return nil, err
	}
	resp, err := a.t.Request(ctx, ServiceName, MethodListAuthorizedKeys, &req)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return []*AuthorizedEntry{}, nil
	}
	list, ok := resp.(*ListAuthorizedKeysResponse)
	if !ok {
		return nil, errors.NewInternal(op, "invalid response type")
	}
	if list.Items == nil {
		return []*AuthorizedEntry{}, nil
	}
	return list.Items, nil
}

// Remove deletes an authorized entry by name.
func (a *authorizedKeysClient) Remove(ctx context.Context, scope, owner, name string) error {
	const op = "ssh.AuthorizedKeys.Remove"
	if err := requireContext(ctx, op); err != nil {
		return err
	}
	if name == "" {
		return errors.NewInvalidInput(op, "name is required")
	}
	_, err := a.t.Request(ctx, ServiceName, MethodRemoveAuthorizedKey, &RemoveAuthorizedKeyRequest{
		Scope: scope, Owner: owner, Name: name,
	})
	return err
}

// Emit formats a public key as an authorized_keys line. The normalization
// rules live in go-xkms, so the call is served by the server's xkms client
// rather than reimplemented here.
func (a *authorizedKeysClient) Emit(ctx context.Context, req EmitRequest) (string, error) {
	const op = "ssh.AuthorizedKeys.Emit"
	if err := requireContext(ctx, op); err != nil {
		return "", err
	}
	if req.PublicKey == "" {
		return "", errors.NewInvalidInput(op, "public key is required")
	}
	resp, err := a.t.Request(ctx, ServiceName, MethodEmitAuthorizedKey, &req)
	if err != nil {
		return "", err
	}
	out, ok := resp.(*EmitResponse)
	if !ok || out == nil {
		return "", errors.NewInternal(op, "invalid response type")
	}
	return out.Line, nil
}

// Verify matches an inbound public key against the stored authorized
// entries. Like KnownHosts().Verify this is a local comparison over a scoped
// List — the decision belongs where the connection is accepted.
func (a *authorizedKeysClient) Verify(ctx context.Context, scope, owner string, received gossh.PublicKey) (*AuthorizedEntry, error) {
	const op = "ssh.AuthorizedKeys.Verify"
	if received == nil {
		return nil, errors.NewInvalidInput(op, "received public key is required")
	}
	entries, err := a.List(ctx, ListAuthorizedKeysRequest{Scope: scope, Owner: owner})
	if err != nil {
		return nil, err
	}
	want := gossh.FingerprintSHA256(received)
	for _, e := range entries {
		pub, _, _, _, perr := gossh.ParseAuthorizedKey([]byte(e.Line))
		if perr != nil {
			continue
		}
		if gossh.FingerprintSHA256(pub) == want {
			return e, nil
		}
	}
	return nil, errors.NewNotFound(op, "no authorized key matching "+want)
}

// =============================================================================
// Session
// =============================================================================

// defaultDialTimeout bounds the TCP connect and SSH handshake when the
// request names no timeout.
const defaultDialTimeout = 30 * time.Second

// sessionClient dials outbound SSH sessions from the caller's process. The
// transport carries only the two RPCs go-xkms's remote transports use: the
// forward-signing Keys().Signer and the KnownHosts().Callback pin check.
// The SSH byte stream never crosses the QuicBaaS server.
type sessionClient struct {
	keys  *keysClient
	hosts *knownHostsClient
}

// Dial opens an SSH session to req.Host as req.User, authenticating with the
// server-held key (KeyScope, KeyOwner, KeyName) and verifying the host key
// against the pins of (HostKeyScope, HostKeyOwner), which default to the
// key's scope and owner. Host-key verification fails closed: an unpinned
// host is NotFound and a changed key is a *HostKeyMismatchError. The
// returned Session owns no local key material, so Close only ends the
// connection.
//
// Cancelling ctx stops the dial at any stage, including a peer that accepts
// TCP and withholds its SSH banner. After Dial returns, ctx no longer
// governs the session: the host-key checks a key re-exchange runs use the
// session's own context, each bounded by the dial timeout, and that context
// ends when the Session is closed.
func (s sessionClient) Dial(ctx context.Context, req SessionDialRequest) (Session, error) {
	const op = "ssh.Session.Dial"
	if err := requireContext(ctx, op); err != nil {
		return nil, err
	}
	if req.Host == "" {
		return nil, errors.NewInvalidInput(op, "host is required")
	}
	if req.User == "" {
		return nil, errors.NewInvalidInput(op, "user is required")
	}
	if req.KeyName == "" {
		return nil, errors.NewInvalidInput(op, "key name is required")
	}
	if req.Port < 0 || req.Port > 65535 {
		return nil, errors.NewInvalidInput(op, "port is out of range")
	}
	if req.TimeoutSeconds < 0 {
		return nil, errors.NewInvalidInput(op, "timeout must not be negative")
	}
	timeout := defaultDialTimeout
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds) * time.Second
	}
	// The dial context bounds the whole handshake, including the signing
	// and host-key pin RPCs its callbacks make, so a stalled RPC cannot
	// hold Dial past its timeout.
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// The session context outlives Dial for the host-key checks of later
	// key re-exchanges. It keeps ctx's values (credentials) but not its
	// cancellation or deadline, and Session.Close ends it.
	sessCtx, sessCancel := context.WithCancel(context.WithoutCancel(ctx))
	signer, err := s.keys.newRemoteSigner(dialCtx, GetKeyRequest{Scope: req.KeyScope, Owner: req.KeyOwner, Name: req.KeyName})
	if err != nil {
		sessCancel()
		return nil, err
	}
	// Public-key authentication happens once, during the handshake.
	signer.ctx = dialCtx
	pinScope, pinOwner := req.HostKeyScope, req.HostKeyOwner
	if pinScope == "" {
		pinScope = req.KeyScope
	}
	if pinOwner == "" {
		pinOwner = req.KeyOwner
	}
	port := req.Port
	if port == 0 {
		port = 22
	}
	var established atomic.Bool
	hostKeyCallback := func(hostname string, _ net.Addr, key gossh.PublicKey) error {
		if !established.Load() {
			return s.hosts.Verify(dialCtx, pinScope, pinOwner, stripPort(hostname), key)
		}
		callCtx, callCancel := context.WithTimeout(sessCtx, timeout)
		defer callCancel()
		return s.hosts.Verify(callCtx, pinScope, pinOwner, stripPort(hostname), key)
	}
	cfg := &gossh.ClientConfig{
		User:            req.User,
		Auth:            []gossh.AuthMethod{gossh.PublicKeys(signer)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         timeout,
	}
	addr := net.JoinHostPort(req.Host, strconv.Itoa(port))
	client, err := dialSSHClient(dialCtx, req.Host, addr, cfg, timeout)
	if err != nil {
		sessCancel()
		return nil, err
	}
	established.Store(true)
	return xkmssession.NewSession(req.Host, req.User, client, sessCancel), nil
}

// =============================================================================
// Helpers
// =============================================================================

// decodeKey type-asserts a transport response into a *Key.
func decodeKey(op string, resp interface{}) (*Key, error) {
	if resp == nil {
		return nil, errors.NewInternal(op, "server returned no key")
	}
	key, ok := resp.(*Key)
	if !ok {
		return nil, errors.NewInternal(op, "invalid response type")
	}
	return key, nil
}

// requireContext rejects a nil context before it reaches a transport.
func requireContext(ctx context.Context, op string) error {
	if ctx == nil {
		return errors.NewInvalidInput(op, "context is required")
	}
	return nil
}
