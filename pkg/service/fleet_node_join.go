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

// Fleet node enrolment from a declared object (SPEC row fleet-node-enrolment,
// go-quicbaas#3550): an API client (an infrastructure-as-code client, the
// GUI, the SDK) declares a fleet node by name in its tenant and receives a
// one-time join credential. The node presents that credential to the public
// join endpoint and receives its mTLS identity (certificate, key and CA
// bundle), then enrols over mTLS as every fleet node does. No CLI runs on the
// server host and no operator ships an identity to the node.
//
// The declaration is stored in the tenant-routed orchestration KV; it keeps
// only the SHA-256 of the credential's secret, never the secret. The
// credential is single-use: the first join consumes it with a guarded swap,
// so of two concurrent joins only one receives an identity.

package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	// fleetNodeDeclarationKeyspace holds the declarations, one key per
	// tenant and node name.
	fleetNodeDeclarationKeyspace = "orch/fleet-node-declaration/"

	// FleetJoinTokenPrefix starts every join credential, so a leaked one is
	// recognisable by secret scanners.
	FleetJoinTokenPrefix = "qbjoin_"

	// DefaultFleetJoinTokenTTL is a join credential's lifetime when the
	// declaration names none.
	DefaultFleetJoinTokenTTL = time.Hour

	// MaxFleetJoinTokenTTL bounds a declared join credential's lifetime.
	MaxFleetJoinTokenTTL = 7 * 24 * time.Hour

	fleetJoinSecretBytes = 32
)

// fleetNodeNamePattern is a DNS label: the name is the node's host name in
// its certificate.
var fleetNodeNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

var (
	// ErrFleetNodeJoinUnbound is returned by every verb before the server
	// binds the service to its KV and certificate issuer.
	ErrFleetNodeJoinUnbound = stderrors.New("fleet node join: not bound to a store and a certificate issuer")
	// ErrFleetJoinCredentialInvalid is returned for a join credential that is
	// malformed, unknown, wrong, expired or already used. The cause is not
	// told to the caller.
	ErrFleetJoinCredentialInvalid = stderrors.New("fleet node join: the join credential is invalid, expired or already used")
	// ErrFleetNodeDeclarationExists is returned when the name is declared.
	ErrFleetNodeDeclarationExists = stderrors.New("fleet node join: a node of that name is already declared")
	// ErrFleetNodeDeclarationNotFound is returned for an undeclared name.
	ErrFleetNodeDeclarationNotFound = stderrors.New("fleet node join: no node of that name is declared")
	// ErrFleetNodeJoinStoreUnguarded is returned when the KV cannot decide a
	// guarded create, swap and delete.
	ErrFleetNodeJoinStoreUnguarded = stderrors.New("fleet node join: the store cannot guard a create, swap and delete")
)

// FleetNodeDeclaration is a declared fleet node: the object an API client
// creates so a node can join with no step on the server host.
type FleetNodeDeclaration struct {
	TenantID string `json:"tenant_id"`
	// Name is the node's name and host name (a DNS label).
	Name string `json:"name"`
	// DNSNames are extra DNS SANs for the node's certificate.
	DNSNames  []string  `json:"dns_names,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// ExpiresAt is when the join credential stops being accepted.
	ExpiresAt time.Time `json:"expires_at"`
	// JoinedAt is set once the credential has been used.
	JoinedAt *time.Time `json:"joined_at,omitempty"`
	// CertificateSerial is the serial of the identity issued at join.
	CertificateSerial string `json:"certificate_serial,omitempty"`
}

// storedFleetNodeDeclaration is the KV record: the declaration and the hash
// of its credential's secret, which no read returns.
type storedFleetNodeDeclaration struct {
	FleetNodeDeclaration
	SecretSHA256 string `json:"secret_sha256"`
}

// DeclareFleetNodeRequest declares one fleet node.
type DeclareFleetNodeRequest struct {
	Name     string   `json:"name"`
	DNSNames []string `json:"dns_names,omitempty"`
	// TTLSeconds is the join credential's lifetime; zero is the default
	// (one hour), and more than seven days is refused.
	TTLSeconds int64 `json:"ttl_seconds,omitempty"`
}

// DeclaredFleetNode is the answer to a declaration: the object and its join
// credential, which is returned this once and never again.
type DeclaredFleetNode struct {
	Declaration *FleetNodeDeclaration `json:"declaration"`
	JoinToken   string                `json:"join_token"`
}

// FleetNodeJoinResult is what a node receives for a valid join credential.
type FleetNodeJoinResult struct {
	TenantID       string `json:"tenant_id"`
	Name           string `json:"name"`
	CertificatePEM string `json:"certificate_pem"`
	PrivateKeyPEM  string `json:"private_key_pem"`
	CAPEM          string `json:"ca_pem"`
}

// FleetNodeJoinService declares fleet nodes and answers their joins.
type FleetNodeJoinService interface {
	DeclareFleetNode(ctx context.Context, tenantID string, req *DeclareFleetNodeRequest) (*DeclaredFleetNode, error)
	GetFleetNodeDeclaration(ctx context.Context, tenantID, name string) (*FleetNodeDeclaration, error)
	DeleteFleetNodeDeclaration(ctx context.Context, tenantID, name string) error
	// JoinFleetNode redeems a join credential for the node's identity. It
	// needs no authenticated caller: the credential is the authority.
	JoinFleetNode(ctx context.Context, token string) (*FleetNodeJoinResult, error)
}

// FleetNodeJoinProvider is implemented by a facade that serves fleet node
// joins.
type FleetNodeJoinProvider interface {
	FleetNodeJoin() FleetNodeJoinService
}

// FleetNodeJoinBinder binds the service to the tenant-routed KV and the
// fleet node certificate issuer once the server has built them.
type FleetNodeJoinBinder interface {
	BindFleetNodeJoin(kv interfaces.KVStore, issuer FleetNodeCertIssuer, spiffeTrustDomain string) error
}

type fleetJoinKV interface {
	interfaces.KVStore
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
	CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error)
}

type fleetNodeJoinService struct {
	mu          sync.RWMutex
	kv          fleetJoinKV
	issuer      FleetNodeCertIssuer
	trustDomain string
	now         func() time.Time
}

// NewFleetNodeJoinService returns an unbound service: every verb fails with
// ErrUnavailable until BindFleetNodeJoin.
func NewFleetNodeJoinService() FleetNodeJoinService {
	return &fleetNodeJoinService{now: time.Now}
}

// BindFleetNodeJoin implements FleetNodeJoinBinder.
func (s *fleetNodeJoinService) BindFleetNodeJoin(kv interfaces.KVStore, issuer FleetNodeCertIssuer, spiffeTrustDomain string) error {
	guarded, ok := kv.(fleetJoinKV)
	if !ok || kv == nil {
		return ErrFleetNodeJoinStoreUnguarded
	}
	if issuer == nil {
		return fmt.Errorf("fleet node join: bind: %w", ErrFleetNodeCertIssuerNilCA)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kv, s.issuer, s.trustDomain = guarded, issuer, spiffeTrustDomain
	return nil
}

func (s *fleetNodeJoinService) bound(op string) (fleetJoinKV, FleetNodeCertIssuer, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.kv == nil || s.issuer == nil {
		return nil, nil, "", fleetJoinError(errors.ErrUnavailable, op, ErrFleetNodeJoinUnbound)
	}
	return s.kv, s.issuer, s.trustDomain, nil
}

func fleetJoinError(code errors.ErrorCode, op string, err error) error {
	return &errors.QBError{Code: code, Op: "FleetNodeJoinService." + op, Err: err}
}

func fleetNodeDeclarationKey(tenantID, name string) (string, error) {
	if tenantID == "" || strings.Contains(tenantID, "/") {
		return "", fmt.Errorf("tenant %q is not a valid key segment", tenantID)
	}
	if !fleetNodeNamePattern.MatchString(name) {
		return "", fmt.Errorf("node name %q is not a DNS label", name)
	}
	return fleetNodeDeclarationKeyspace + tenantID + "/" + name, nil
}

// begin resolves the caller's tenant and binds it to the context the
// tenant-routed KV reads.
func (s *fleetNodeJoinService) begin(ctx context.Context, op, requested string) (context.Context, string, fleetJoinKV, error) {
	tenantID, err := tenantctx.Target(ctx, "fleet_node_join."+op, requested)
	if err != nil {
		return ctx, "", nil, err
	}
	kv, _, _, err := s.bound(op)
	if err != nil {
		return ctx, "", nil, err
	}
	if orchestration.TenantFromContext(ctx) == "" {
		ctx = orchestration.ContextWithTenant(ctx, tenantID)
	}
	return ctx, tenantID, kv, nil
}

// DeclareFleetNode implements FleetNodeJoinService.
func (s *fleetNodeJoinService) DeclareFleetNode(ctx context.Context, tenantID string, req *DeclareFleetNodeRequest) (*DeclaredFleetNode, error) {
	const op = "DeclareFleetNode"
	ctx, tenantID, kv, err := s.begin(ctx, op, tenantID)
	if err != nil {
		return nil, err
	}
	if req == nil {
		return nil, fleetJoinError(errors.ErrInvalidInput, op, stderrors.New("a declaration is required"))
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	switch {
	case req.TTLSeconds < 0 || ttl > MaxFleetJoinTokenTTL:
		return nil, fleetJoinError(errors.ErrInvalidInput, op, fmt.Errorf("ttl_seconds %d is outside 0..%d", req.TTLSeconds, int64(MaxFleetJoinTokenTTL/time.Second)))
	case ttl == 0:
		ttl = DefaultFleetJoinTokenTTL
	}
	key, err := fleetNodeDeclarationKey(tenantID, req.Name)
	if err != nil {
		return nil, fleetJoinError(errors.ErrInvalidInput, op, err)
	}
	for _, name := range req.DNSNames {
		if name == "" || strings.ContainsAny(name, " /") {
			return nil, fleetJoinError(errors.ErrInvalidInput, op, fmt.Errorf("dns name %q is not valid", name))
		}
	}
	secret := make([]byte, fleetJoinSecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return nil, fleetJoinError(errors.ErrInternal, op, fmt.Errorf("generate join secret: %w", err))
	}
	now := s.now().UTC()
	record := storedFleetNodeDeclaration{
		FleetNodeDeclaration: FleetNodeDeclaration{
			TenantID:  tenantID,
			Name:      req.Name,
			DNSNames:  append([]string(nil), req.DNSNames...),
			CreatedAt: now,
			ExpiresAt: now.Add(ttl),
		},
		SecretSHA256: fleetJoinSecretHash(secret),
	}
	data, err := json.Marshal(record)
	if err != nil {
		return nil, fleetJoinError(errors.ErrInternal, op, fmt.Errorf("encode declaration %q: %w", req.Name, err))
	}
	stored, err := kv.PutIfAbsent(ctx, key, data)
	if err != nil {
		return nil, fleetJoinError(errors.ErrInternal, op, fmt.Errorf("store declaration %q: %w", req.Name, err))
	}
	if !stored {
		return nil, fleetJoinError(errors.ErrAlreadyExists, op, fmt.Errorf("%w: %q", ErrFleetNodeDeclarationExists, req.Name))
	}
	declaration := record.FleetNodeDeclaration
	return &DeclaredFleetNode{Declaration: &declaration, JoinToken: encodeFleetJoinToken(tenantID, req.Name, secret)}, nil
}

func (s *fleetNodeJoinService) read(ctx context.Context, kv fleetJoinKV, op, key, name string) ([]byte, *storedFleetNodeDeclaration, error) {
	raw, err := kv.Get(ctx, key)
	if err != nil && !errors.IsNotFound(err) {
		return nil, nil, fleetJoinError(errors.ErrInternal, op, fmt.Errorf("read declaration %q: %w", name, err))
	}
	if err != nil || raw == nil {
		return nil, nil, fleetJoinError(errors.ErrNotFound, op, fmt.Errorf("%w: %q", ErrFleetNodeDeclarationNotFound, name))
	}
	var record storedFleetNodeDeclaration
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, nil, fleetJoinError(errors.ErrInternal, op, fmt.Errorf("decode declaration %q: %w", name, err))
	}
	return raw, &record, nil
}

// GetFleetNodeDeclaration implements FleetNodeJoinService.
func (s *fleetNodeJoinService) GetFleetNodeDeclaration(ctx context.Context, tenantID, name string) (*FleetNodeDeclaration, error) {
	const op = "GetFleetNodeDeclaration"
	ctx, tenantID, kv, err := s.begin(ctx, op, tenantID)
	if err != nil {
		return nil, err
	}
	key, err := fleetNodeDeclarationKey(tenantID, name)
	if err != nil {
		return nil, fleetJoinError(errors.ErrInvalidInput, op, err)
	}
	_, record, err := s.read(ctx, kv, op, key, name)
	if err != nil {
		return nil, err
	}
	return &record.FleetNodeDeclaration, nil
}

// DeleteFleetNodeDeclaration implements FleetNodeJoinService. Its join
// credential stops being accepted; an identity already issued is not
// revoked by it.
func (s *fleetNodeJoinService) DeleteFleetNodeDeclaration(ctx context.Context, tenantID, name string) error {
	const op = "DeleteFleetNodeDeclaration"
	ctx, tenantID, kv, err := s.begin(ctx, op, tenantID)
	if err != nil {
		return err
	}
	key, err := fleetNodeDeclarationKey(tenantID, name)
	if err != nil {
		return fleetJoinError(errors.ErrInvalidInput, op, err)
	}
	raw, _, err := s.read(ctx, kv, op, key, name)
	if err != nil {
		return err
	}
	deleted, err := kv.CompareAndDelete(ctx, key, raw)
	if err != nil {
		return fleetJoinError(errors.ErrInternal, op, fmt.Errorf("delete declaration %q: %w", name, err))
	}
	if !deleted {
		return fleetJoinError(errors.ErrConflict, op, fmt.Errorf("declaration %q changed while it was deleted", name))
	}
	return nil
}

// JoinFleetNode implements FleetNodeJoinService.
func (s *fleetNodeJoinService) JoinFleetNode(ctx context.Context, token string) (*FleetNodeJoinResult, error) {
	const op = "JoinFleetNode"
	kv, issuer, trustDomain, err := s.bound(op)
	if err != nil {
		return nil, err
	}
	refused := fleetJoinError(errors.ErrUnauthorized, op, ErrFleetJoinCredentialInvalid)
	tenantID, name, secret, ok := decodeFleetJoinToken(token)
	if !ok {
		return nil, refused
	}
	key, err := fleetNodeDeclarationKey(tenantID, name)
	if err != nil {
		return nil, refused
	}
	ctx = orchestration.ContextWithTenant(ctx, tenantID)
	raw, record, err := s.read(ctx, kv, op, key, name)
	if err != nil {
		if errors.IsNotFound(err) {
			return nil, refused
		}
		return nil, err
	}
	want, decodeErr := hex.DecodeString(record.SecretSHA256)
	got := sha256.Sum256(secret)
	if decodeErr != nil || len(want) != len(got) || subtle.ConstantTimeCompare(want, got[:]) != 1 {
		return nil, refused
	}
	now := s.now().UTC()
	if record.JoinedAt != nil || !now.Before(record.ExpiresAt) {
		return nil, refused
	}
	issued, err := issuer.IssueFleetNodeCertificate(ctx, &FleetNodeCertificateRequest{
		TenantID:          tenantID,
		Hostname:          name,
		Subject:           FleetNodeCertificateSubject{CommonName: "agent-" + name, OrganizationalUnit: DefaultFleetNodeCertOU},
		ExtraDNSNames:     record.DNSNames,
		ValidityDays:      DefaultFleetNodeCertValidityDays,
		SPIFFETrustDomain: trustDomain,
	})
	if err != nil {
		return nil, fleetJoinError(errors.ErrInternal, op, fmt.Errorf("issue identity for node %q: %w", name, err))
	}
	defer issued.PrivateKey.Destroy()
	consumed := *record
	consumed.JoinedAt = &now
	if issued.ParsedCert != nil {
		consumed.CertificateSerial = issued.ParsedCert.SerialNumber.Text(16)
	}
	next, err := json.Marshal(consumed)
	if err != nil {
		return nil, fleetJoinError(errors.ErrInternal, op, fmt.Errorf("encode declaration %q: %w", name, err))
	}
	// The swap is the single use: of two joins racing on one credential,
	// only the one whose swap lands hands its identity out.
	swapped, err := kv.CompareAndSwap(ctx, key, raw, next)
	if err != nil {
		return nil, fleetJoinError(errors.ErrInternal, op, fmt.Errorf("consume join credential of node %q: %w", name, err))
	}
	if !swapped {
		return nil, refused
	}
	return &FleetNodeJoinResult{
		TenantID:       tenantID,
		Name:           name,
		CertificatePEM: string(issued.CertPEM),
		PrivateKeyPEM:  string(issued.PrivateKey.Bytes()),
		CAPEM:          string(issued.CAPEM),
	}, nil
}

func fleetJoinSecretHash(secret []byte) string {
	sum := sha256.Sum256(secret)
	return hex.EncodeToString(sum[:])
}

func encodeFleetJoinToken(tenantID, name string, secret []byte) string {
	enc := base64.RawURLEncoding
	return FleetJoinTokenPrefix + enc.EncodeToString([]byte(tenantID)) + "." + enc.EncodeToString([]byte(name)) + "." + enc.EncodeToString(secret)
}

func decodeFleetJoinToken(token string) (tenantID, name string, secret []byte, ok bool) {
	rest, found := strings.CutPrefix(token, FleetJoinTokenPrefix)
	if !found {
		return "", "", nil, false
	}
	parts := strings.Split(rest, ".")
	if len(parts) != 3 {
		return "", "", nil, false
	}
	enc := base64.RawURLEncoding
	tenant, err1 := enc.DecodeString(parts[0])
	node, err2 := enc.DecodeString(parts[1])
	secret, err3 := enc.DecodeString(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || len(secret) != fleetJoinSecretBytes {
		return "", "", nil, false
	}
	return string(tenant), string(node), secret, true
}
