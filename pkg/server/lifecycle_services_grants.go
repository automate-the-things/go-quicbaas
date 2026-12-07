package server

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"sync"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"
	xkmsacme "github.com/jeremyhahn/go-xkms/sdk/go/acme"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/registry"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/grants"
)

// errServicePlaneGrants is the sentinel a ServicePlaneGrantsError unwraps
// to: a node dependency the deploy grants need is not up yet. The lazy
// resolver retries on the next call, as it does a platform shard that is
// not up.
var errServicePlaneGrants = errors.New("service plane: the node cannot build the deploy grants yet")

// ServicePlaneGrantsError reports the node dependency the deploy grants
// are missing.
type ServicePlaneGrantsError struct {
	Missing string
}

// Error implements error.
func (e *ServicePlaneGrantsError) Error() string {
	return "service plane: the node cannot build the deploy grants: no " + e.Missing
}

// Unwrap returns errServicePlaneGrants.
func (e *ServicePlaneGrantsError) Unwrap() error {
	return errServicePlaneGrants
}

// servicePlaneGrants returns the grants the plane runs. An application
// that supplies its own keeps them; otherwise the node builds the five
// (grants.All) over its go-xkms CA, secrets manager, the platform shard's
// registry and iam.WorkloadRoleBinder over its IAM identity store, with
// names and certificates under rt.Domain (default: the SPIFFE trust domain).
func (s *Server) servicePlaneGrants(ctx context.Context, rt service.ServicePlaneRuntime, client *qrdbsdk.Client) ([]serviceplane.Grant, error) {
	if len(rt.Grants) > 0 {
		return rt.Grants, nil
	}
	// IAM attaches after the plane's recovery loop starts; iamReady is
	// stored after s.iamComponents, so loading it first orders the reads.
	if !s.iamReady.Load() {
		return nil, &ServicePlaneGrantsError{Missing: "IAM identity store"}
	}
	if s.xkmsCA == nil {
		return nil, &ServicePlaneGrantsError{Missing: "certificate authority"}
	}
	if s.secretsManager == nil {
		return nil, &ServicePlaneGrantsError{Missing: "secrets manager"}
	}
	if s.iamComponents == nil || s.iamComponents.GetIdentityStore() == nil {
		return nil, &ServicePlaneGrantsError{Missing: "IAM identity store"}
	}
	// The certificate grant orders its leaf through ACME; a node without
	// the ACME service refuses it, and with it the grants.
	if s.serviceACME() == nil {
		return nil, &ServicePlaneGrantsError{Missing: "ACME service"}
	}
	store := s.iamComponents.GetIdentityStore()
	reg, err := servicePlaneRegistry(ctx, client)
	if err != nil {
		return nil, err
	}
	trustDomain := s.config.IAM.SPIFFETrustDomain
	domain := rt.Domain
	if domain == "" {
		domain = trustDomain
	}
	return grants.All(grants.Config{
		// Resolved per call, so a CA that UpdateCA swaps in after the
		// plane is built issues and revokes the next grant.
		CA:          liveServiceGrantCA{current: s.serviceGrantCA},
		ACME:        serviceGrantACME{current: s.serviceACME},
		Secrets:     s.secretsManager,
		Registry:    reg,
		Roles:       &iam.WorkloadRoleBinder{Store: store},
		Domain:      domain,
		TrustDomain: trustDomain,
		// Renewed by RenewNames on every recovery tick.
		NameTTL: grants.DefaultNameTTL,
	})
}

// serviceGrantACME orders the certificate grant's leaf through the
// server's in-process ACME order flow: NewOrder for the requested names,
// then FinalizeOrder with the CSR. The servicer is resolved per order.
type serviceGrantACME struct {
	current func() service.ACMEServicer
}

// errServiceGrantNoACME is an order made while the node has no ACME
// service; the certificate grant fails closed.
var errServiceGrantNoACME = errors.New("service plane grants: no ACME service")

func (a serviceGrantACME) RequestCertificate(ctx context.Context, req *xkmsacme.WorkflowCertRequest) (*xkmsacme.WorkflowCertResponse, error) {
	svc := a.current()
	if svc == nil {
		return nil, errServiceGrantNoACME
	}
	ids := make([]service.ACMEOrderIdentifier, 0, len(req.Domains))
	for _, d := range req.Domains {
		ids = append(ids, service.ACMEOrderIdentifier{Type: "dns", Value: d})
	}
	order, err := svc.NewOrder(ctx, &service.ACMENewOrderRequest{Identifiers: ids})
	if err != nil {
		return nil, err
	}
	fin, err := svc.FinalizeOrder(ctx, &service.ACMEFinalizeOrderRequest{
		OrderURL: order.Finalize,
		CSRPEM:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: req.CSR}),
	})
	if err != nil {
		return nil, err
	}
	return &xkmsacme.WorkflowCertResponse{
		CertificateChain: string(fin.CertificatePEM) + string(fin.ChainPEM),
		OrderURL:         order.URL,
	}, nil
}

// serviceACME is the node's ACME servicer, or nil when it has none (the
// server builds it only with REST enabled).
func (s *Server) serviceACME() service.ACMEServicer {
	if s.quicBaaSService == nil {
		return nil
	}
	return s.quicBaaSService.ACME()
}

// servicePlaneRegistry returns the name registry the deploy grants register
// in. A raft node serves it from qrdb's lease, MVCC and watch planes. A
// standalone node has none of them (registry.RegistryRequiresRaftError), so
// the single-node deployment registers names in standaloneLeaseBackend: the
// same lease semantics kept in the node's own KV store, which is the only
// store on that node.
func servicePlaneRegistry(ctx context.Context, client *qrdbsdk.Client) (*registry.Registry, error) {
	reg, err := registry.NewFromClient(ctx, client)
	var raftErr *registry.RegistryRequiresRaftError
	if errors.As(err, &raftErr) {
		return registry.New(newStandaloneLeaseBackend(client.KV())), nil
	}
	return reg, err
}

// standaloneLeasePrefix is the KV prefix of the standalone lease records.
const standaloneLeasePrefix = "_serviceplane/standalone/leases/"

// standaloneLeaseMu serialises the lease read-modify-writes of every
// standaloneLeaseBackend in the process: a standalone node has exactly one
// writer, this process, so a process lock makes them atomic.
var standaloneLeaseMu sync.Mutex

// StandaloneLeaseNotFoundError reports a lease that was never granted, was
// revoked, or has expired.
type StandaloneLeaseNotFoundError struct {
	LeaseID int64
}

// Error implements error.
func (e *StandaloneLeaseNotFoundError) Error() string {
	return fmt.Sprintf("service plane: standalone lease %d not found or expired", e.LeaseID)
}

// standaloneLease is the stored record of one lease: when it expires, the
// TTL a keep-alive resets it to, and the keys attached to it.
type standaloneLease struct {
	ExpiresUnixNano int64    `json:"expires"`
	TTLSeconds      int64    `json:"ttl"`
	Keys            []string `json:"keys"`
}

// standaloneLeaseBackend is a registry.Backend over a standalone node's KV
// store. Leases expire by deadline: every read first deletes the expired
// leases and their keys, so an expired name is never resolved. It has no
// watch plane; WatchPrefix refuses as a standalone registry does.
type standaloneLeaseBackend struct {
	kv  qrdbtransport.KVClient
	now func() time.Time
}

var _ registry.Backend = (*standaloneLeaseBackend)(nil)

func newStandaloneLeaseBackend(kv qrdbtransport.KVClient) *standaloneLeaseBackend {
	return &standaloneLeaseBackend{kv: kv, now: time.Now}
}

func standaloneLeaseKey(id int64) string {
	return standaloneLeasePrefix + strconv.FormatInt(id, 10)
}

// load returns the live lease id, or StandaloneLeaseNotFoundError.
func (b *standaloneLeaseBackend) load(ctx context.Context, id int64) (*standaloneLease, error) {
	key := standaloneLeaseKey(id)
	ok, err := b.kv.Exists(ctx, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &StandaloneLeaseNotFoundError{LeaseID: id}
	}
	raw, err := b.kv.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	var l standaloneLease
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, err
	}
	if b.now().UnixNano() >= l.ExpiresUnixNano {
		if err := b.drop(ctx, id, &l); err != nil {
			return nil, err
		}
		return nil, &StandaloneLeaseNotFoundError{LeaseID: id}
	}
	return &l, nil
}

func (b *standaloneLeaseBackend) store(ctx context.Context, id int64, l *standaloneLease) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return b.kv.Put(ctx, standaloneLeaseKey(id), raw)
}

// drop deletes a lease's keys, then the lease record.
func (b *standaloneLeaseBackend) drop(ctx context.Context, id int64, l *standaloneLease) error {
	for _, k := range l.Keys {
		if err := b.kv.Delete(ctx, k); err != nil {
			return err
		}
	}
	return b.kv.Delete(ctx, standaloneLeaseKey(id))
}

// sweep drops every expired lease.
func (b *standaloneLeaseBackend) sweep(ctx context.Context) error {
	recs, err := b.kv.Scan(ctx, standaloneLeasePrefix)
	if err != nil {
		return err
	}
	now := b.now().UnixNano()
	for key, raw := range recs {
		id, err := strconv.ParseInt(key[len(standaloneLeasePrefix):], 10, 64)
		if err != nil {
			continue
		}
		var l standaloneLease
		if err := json.Unmarshal(raw, &l); err != nil {
			return err
		}
		if now >= l.ExpiresUnixNano {
			if err := b.drop(ctx, id, &l); err != nil {
				return err
			}
		}
	}
	return nil
}

// Grant creates a lease with a random positive ID.
func (b *standaloneLeaseBackend) Grant(ctx context.Context, ttlSeconds int64) (int64, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0, err
	}
	id := int64(binary.BigEndian.Uint64(buf[:])>>1) | 1
	standaloneLeaseMu.Lock()
	defer standaloneLeaseMu.Unlock()
	l := &standaloneLease{
		ExpiresUnixNano: b.now().Add(time.Duration(ttlSeconds) * time.Second).UnixNano(),
		TTLSeconds:      ttlSeconds,
	}
	if err := b.store(ctx, id, l); err != nil {
		return 0, err
	}
	return id, nil
}

// KeepAlive resets a live lease's deadline to its TTL.
func (b *standaloneLeaseBackend) KeepAlive(ctx context.Context, leaseID int64) (int64, error) {
	standaloneLeaseMu.Lock()
	defer standaloneLeaseMu.Unlock()
	l, err := b.load(ctx, leaseID)
	if err != nil {
		return 0, err
	}
	l.ExpiresUnixNano = b.now().Add(time.Duration(l.TTLSeconds) * time.Second).UnixNano()
	if err := b.store(ctx, leaseID, l); err != nil {
		return 0, err
	}
	return l.TTLSeconds, nil
}

// Revoke deletes a lease and its keys.
func (b *standaloneLeaseBackend) Revoke(ctx context.Context, leaseID int64) error {
	standaloneLeaseMu.Lock()
	defer standaloneLeaseMu.Unlock()
	l, err := b.load(ctx, leaseID)
	if err != nil {
		return err
	}
	return b.drop(ctx, leaseID, l)
}

// PutWithLease stores a key attached to a live lease.
func (b *standaloneLeaseBackend) PutWithLease(ctx context.Context, key string, value []byte, leaseID int64) error {
	standaloneLeaseMu.Lock()
	defer standaloneLeaseMu.Unlock()
	l, err := b.load(ctx, leaseID)
	if err != nil {
		return err
	}
	if !slices.Contains(l.Keys, key) {
		l.Keys = append(l.Keys, key)
		if err := b.store(ctx, leaseID, l); err != nil {
			return err
		}
	}
	return b.kv.Put(ctx, key, value)
}

// Exists reports whether a key of a live lease is present.
func (b *standaloneLeaseBackend) Exists(ctx context.Context, key string) (bool, error) {
	standaloneLeaseMu.Lock()
	defer standaloneLeaseMu.Unlock()
	if err := b.sweep(ctx); err != nil {
		return false, err
	}
	return b.kv.Exists(ctx, key)
}

// Range returns the live keys under prefix. A standalone store has no
// revisions, so the revision is 0.
func (b *standaloneLeaseBackend) Range(ctx context.Context, prefix string) (map[string][]byte, int64, error) {
	standaloneLeaseMu.Lock()
	defer standaloneLeaseMu.Unlock()
	if err := b.sweep(ctx); err != nil {
		return nil, 0, err
	}
	kvs, err := b.kv.Scan(ctx, prefix)
	if err != nil {
		return nil, 0, err
	}
	return kvs, 0, nil
}

// WatchPrefix refuses: a standalone node has no watch plane.
func (b *standaloneLeaseBackend) WatchPrefix(context.Context, string, int64) (<-chan qrdbtransport.WatchResponse, error) {
	return nil, &registry.RegistryRequiresRaftError{Mode: "standalone"}
}

// serviceGrantCA is the node's current CA for service grants: the CA
// adapter's (Server.revocationCA, swapped by UpdateCA) once it is wired, else
// s.xkmsCA, which nothing can replace while no adapter is wired (UpdateCA
// refuses until it is).
func (s *Server) serviceGrantCA() xkmssdk.TrustedCA {
	if ca := s.revocationCA(); ca != nil {
		return ca
	}
	if s.caAdapter != nil {
		return nil
	}
	return s.xkmsCA
}

// errServiceGrantNoCA is returned by liveServiceGrantCA when the node has no
// certificate authority at the moment of the call.
var errServiceGrantNoCA = errors.New("service grants: node has no certificate authority")

// liveServiceGrantCA is the grants.CA the service plane signs and revokes
// with. It looks up the node's current CA on every call (Server.revocationCA,
// the locked read of the CA adapter), so a CA replaced by UpdateCA after the
// plane was built is the one the next grant uses, never the one captured at
// build time.
type liveServiceGrantCA struct {
	current func() xkmssdk.TrustedCA
}

func (c liveServiceGrantCA) ca() (xkmssdk.TrustedCA, error) {
	ca := c.current()
	if ca == nil {
		return nil, errServiceGrantNoCA
	}
	return ca, nil
}

// SignCSR signs csrPEM with the node's current CA.
func (c liveServiceGrantCA) SignCSR(ctx context.Context, csrPEM []byte, opts *xkmssdk.TrustedCASignOptions) (*x509.Certificate, error) {
	ca, err := c.ca()
	if err != nil {
		return nil, err
	}
	return ca.SignCSR(ctx, csrPEM, opts)
}

// Revoke revokes serial with the node's current CA.
func (c liveServiceGrantCA) Revoke(ctx context.Context, serial *big.Int, reason int) error {
	ca, err := c.ca()
	if err != nil {
		return err
	}
	return ca.Revoke(ctx, serial, reason)
}
