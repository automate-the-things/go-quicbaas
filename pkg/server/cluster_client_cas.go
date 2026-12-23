package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	qbshards "github.com/jeremyhahn/go-quicbaas/pkg/shards"
)

// clusterClientCAPrefix namespaces the platform CA bundles cluster members
// publish on the replicated KV of the cluster CA shard.
//
// Each node's platform CA (s.xkmsCA) is a per-node root: it is created over
// the node's own data directory on first boot. A principal enrolled at one
// node holds a certificate that node's CA signed, and must be able to log in
// at any member. So every member publishes its bundle here, under
// "node-<raft node ID>", and every member's listener trusts the published
// bundle of every node that is a current member of the platform shard. A
// bundle whose node has been removed from the platform shard is no longer
// trusted on the next refresh, and the shard leader deletes it.
const clusterClientCAPrefix = "cluster-client-cas/"

const (
	clusterClientCAPublishMinBackoff = 250 * time.Millisecond
	clusterClientCAPublishMaxBackoff = 5 * time.Second
	// clusterClientCAListTimeout bounds one refresh: the scan, the
	// membership read and the deletes of removed members' bundles.
	clusterClientCAListTimeout = 2 * time.Second
	// clusterClientCARefreshInterval is how often the trusted set is
	// re-read from the replicated store and the platform shard's membership.
	clusterClientCARefreshInterval = 2 * time.Second
	// clusterClientCAUpdatePublishTimeout bounds how long UpdateCA waits for
	// the replicated store to hold the adopted CA's bundle.
	clusterClientCAUpdatePublishTimeout = 15 * time.Second
)

// clusterClientCAKey is the key a member publishes its bundle under.
func clusterClientCAKey(nodeID uint64) string {
	return "node-" + strconv.FormatUint(nodeID, 10)
}

// parseClusterClientCAKey returns the node ID a published bundle's key names.
func parseClusterClientCAKey(key string) (uint64, bool) {
	rest, ok := strings.CutPrefix(key, "node-")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseUint(rest, 10, 64)
	if err != nil || id == 0 {
		return 0, false
	}
	return id, true
}

// clusterClientCAMembers is the platform shard's membership as a refresh
// reads it.
type clusterClientCAMembers struct {
	ids map[uint64]bool
	// leader is the leader's replica ID, 0 when no leader is known.
	leader uint64
}

// clusterClientCASource is what a refresh reads and deletes: the published
// bundles and the platform shard's membership. A seam so tests can stub the
// replicated store.
type clusterClientCASource interface {
	bundles(ctx context.Context) (map[string][]byte, error)
	members(ctx context.Context) (clusterClientCAMembers, error)
	remove(ctx context.Context, key string) error
	// publish writes this member's bundle under key.
	publish(ctx context.Context, key string, bundle []byte) error
}

// serverClusterClientCASource reads the server's replicated store.
type serverClusterClientCASource struct{ s *Server }

func (src serverClusterClientCASource) bundles(ctx context.Context) (map[string][]byte, error) {
	kv, err := src.s.clusterClientCABackend()
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte)
	err = kv.Scan(ctx, "", func(key string, value []byte) error {
		out[key] = bytes.Clone(value)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan %s: %w", clusterClientCAPrefix, err)
	}
	return out, nil
}

func (src serverClusterClientCASource) members(ctx context.Context) (clusterClientCAMembers, error) {
	if src.s.qrdbClient == nil {
		return clusterClientCAMembers{}, fmt.Errorf("cluster client CAs: qrdb client not ready")
	}
	client, err := src.s.qrdbClient.ForShard(qbshards.PlatformShardID)
	if err != nil {
		return clusterClientCAMembers{}, fmt.Errorf("open platform shard %d: %w", qbshards.PlatformShardID, err)
	}
	ms, err := client.Cluster().Members(ctx, qbshards.PlatformShardID)
	if err != nil {
		return clusterClientCAMembers{}, fmt.Errorf("read platform shard %d membership: %w", qbshards.PlatformShardID, err)
	}
	out := clusterClientCAMembers{ids: make(map[uint64]bool, len(ms))}
	for _, m := range ms {
		out.ids[m.ReplicaID] = true
		if m.IsLeader {
			out.leader = m.ReplicaID
		}
	}
	return out, nil
}

func (src serverClusterClientCASource) remove(ctx context.Context, key string) error {
	kv, err := src.s.clusterClientCABackend()
	if err != nil {
		return err
	}
	return kv.Delete(ctx, key)
}

func (src serverClusterClientCASource) publish(ctx context.Context, key string, bundle []byte) error {
	kv, err := src.s.clusterClientCABackend()
	if err != nil {
		return err
	}
	return kv.Put(ctx, key, bundle)
}

// clusterClientCABackend opens the replicated prefix the same way the cluster
// CA's runtime backend does.
func (s *Server) clusterClientCABackend() (xkmssdk.StorageBackend, error) {
	if s.qrdbClient == nil {
		return nil, fmt.Errorf("cluster client CAs: qrdb client not ready")
	}
	shardClient, err := s.qrdbClient.ForShard(clusterCAShardID)
	if err != nil {
		return nil, err
	}
	kv := xkmssdk.NewQRDBStorageBackend(shardClient.KV())
	return xkmssdk.NewStoragePrefixBackend(kv, clusterClientCAPrefix)
}

func (s *Server) isClusterMode() bool {
	return config.IsClusterLikeMode(s.getEffectiveMode())
}

// publishClusterClientCA writes this node's platform CA bundle to the
// replicated store so every other member trusts certificates it issued. It
// retries with backoff until written or ctx is done.
func (s *Server) publishClusterClientCA(ctx context.Context) error {
	if s.config == nil || !s.isClusterMode() || s.clientCASnapshot().ca == nil || !s.clusterClientCAStoreReady() {
		return nil
	}
	key := clusterClientCAKey(s.config.Raft.NodeID)
	backoff := clusterClientCAPublishMinBackoff
	for {
		err := s.writeClusterClientCA(ctx, key)
		if err == nil {
			s.logger.Infof("Published platform CA bundle for cluster client trust (%s)", key)
			return nil
		}
		s.logger.Warnf("Publishing platform CA bundle for cluster client trust failed, retrying in %s: %v", backoff, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > clusterClientCAPublishMaxBackoff {
			backoff = clusterClientCAPublishMaxBackoff
		}
	}
}

// clusterClientCAStoreReady reports whether there is a store to publish to:
// the replicated store once the qrdb client is up, or a source a test set.
func (s *Server) clusterClientCAStoreReady() bool {
	c := &s.clusterClientCAs
	c.mu.Lock()
	overridden := c.source != nil
	c.mu.Unlock()
	return overridden || s.qrdbClient != nil
}

// untilShutdown returns a context cancelled when the server shuts down, or
// when cancel is called.
func (s *Server) untilShutdown() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	if s.shutdownChan != nil {
		go func() {
			select {
			case <-s.shutdownChan:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	return ctx, cancel
}

// republishClusterClientCA publishes, in the background, the bundle of the
// CA UpdateCA adopted, retrying until it is written or the server shuts
// down, so a member that reads this member's published bundle (a deploy's
// node-link trust, the cluster listener's client trust) reads the CA this
// member now issues its node-link credential under. There is at most one
// such worker per server: a request made while it runs is coalesced into it,
// since every write reads the CA current at write time.
func (s *Server) republishClusterClientCA() {
	if s.config == nil || !s.isClusterMode() {
		return
	}
	c := &s.clusterClientCAs
	c.mu.Lock()
	c.retryPending = true
	if c.retrying {
		// The running worker writes the current CA on its next attempt, or
		// makes one more write for this request after its current one.
		c.mu.Unlock()
		return
	}
	c.retrying = true
	c.mu.Unlock()
	ctx, cancel := s.untilShutdown()
	go func() {
		defer cancel()
		for {
			c.mu.Lock()
			c.retryPending = false
			c.mu.Unlock()
			err := s.publishClusterClientCA(ctx)
			c.mu.Lock()
			if err != nil || !c.retryPending {
				c.retrying = false
				c.retryPending = false
				c.mu.Unlock()
				if err != nil && s.logger != nil {
					s.logger.Warnf("Republishing platform CA bundle after a CA change stopped: %v", err)
				}
				return
			}
			c.mu.Unlock()
		}
	}()
}

// publishAdoptedCA writes the CA just adopted as this member's published
// bundle before UpdateCA returns, so a peer that reads the store after
// UpdateCA succeeds reads the adopted CA, never the one it replaced. Writes
// are serialised and each reads the CA at the write, so no earlier write
// lands after this one. When the store does not take the bundle within
// clusterClientCAUpdatePublishTimeout the writes go on in the background and
// the error is returned.
func (s *Server) publishAdoptedCA() error {
	if s.config == nil || !s.isClusterMode() {
		return nil
	}
	parent, cancelParent := s.untilShutdown()
	defer cancelParent()
	ctx, cancel := context.WithTimeout(parent, clusterClientCAUpdatePublishTimeout)
	defer cancel()
	if err := s.publishClusterClientCA(ctx); err != nil {
		s.republishClusterClientCA()
		return fmt.Errorf("the CA is adopted, but publishing its bundle to the cluster did not complete and goes on in the background: %w", err)
	}
	return nil
}

// runClusterClientCAPublisher publishes this node's bundle, then refreshes
// the trusted set every clusterClientCARefreshInterval, until the server
// shuts down.
func (s *Server) runClusterClientCAPublisher() {
	ctx, cancel := s.untilShutdown()
	defer cancel()
	if err := s.publishClusterClientCA(ctx); err != nil {
		return
	}
	ticker := time.NewTicker(clusterClientCARefreshInterval)
	defer ticker.Stop()
	for {
		s.startClusterClientCARefresh()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// writeClusterClientCA writes the current platform CA's bundle under key.
// Writes are serialized and each reads the CA when it holds the lock, so a
// write of an older CA never lands after a write of a newer one.
func (s *Server) writeClusterClientCA(ctx context.Context, key string) error {
	c := &s.clusterClientCAs
	c.publishSemOnce.Do(func() { c.publishSem = make(chan struct{}, 1) })
	select {
	case c.publishSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.publishSem }()
	ca := s.clientCASnapshot().ca
	if ca == nil {
		return fmt.Errorf("the platform CA is not ready")
	}
	bundle, err := ca.CABundle()
	if err != nil {
		return fmt.Errorf("read platform CA bundle: %w", err)
	}
	if err := checkMemberCABundle(bundle); err != nil {
		return fmt.Errorf("platform CA bundle: %w", err)
	}
	return s.clusterClientCASource().publish(ctx, key, bundle)
}

// clientCAState is a copy of the CA state the node link and the cluster
// client trust read: the platform CA and, in cluster mode, the member bundles
// the last good refresh trusted.
type clientCAState struct {
	ca      xkmssdk.TrustedCA
	members [][]byte
	// peers is members without this member's own published bundle: node-link
	// trust takes this member's CA from ca, which is current at once after
	// UpdateCA, never from its cached publication.
	peers [][]byte
	// sum identifies the member set the copy was taken from.
	sum [sha256.Size]byte
}

// clientCASnapshot returns a copy of the CA state, the platform CA read under
// the lock UpdateCA replaces it under and the member bundles under the lock
// the refresh replaces them under. Every reader of that state reads this copy.
func (s *Server) clientCASnapshot() clientCAState {
	var state clientCAState
	link := &s.nodeLinkCredential
	link.mu.Lock()
	state.ca = s.xkmsCA
	link.mu.Unlock()
	if s.config == nil || !s.isClusterMode() {
		return state
	}
	c := &s.clusterClientCAs
	c.mu.Lock()
	state.members = append([][]byte(nil), c.bundles...)
	state.peers = append([][]byte(nil), c.peers...)
	state.sum = c.sum
	c.mu.Unlock()
	return state
}

// nodeLinkRootCAs returns the CAs a fleet node's certificate is verified
// against when this server dials the node link: the platform CA bundle, which
// signs fleet node certificates, and in cluster mode every other member's
// published bundle, so a node another member enrolled verifies too. This
// member's own publication is never read back: its CA is the current one, so a
// CA UpdateCA replaced leaves the trust at once. It never holds the
// other CAs the listener accepts client certificates from (the PIV login CA,
// the operator tls_client_auth CA): those sign people and operator clients,
// not fleet nodes. Nil when the platform bundle cannot be read.
func (s *Server) nodeLinkRootCAs() *x509.CertPool {
	state := s.clientCASnapshot()
	if state.ca == nil {
		return nil
	}
	if s.isClusterMode() {
		s.startClusterClientCARefresh()
	}
	bundle, err := state.ca.CABundle()
	if err != nil || len(bundle) == 0 {
		return nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(bundle) {
		return nil
	}
	for _, b := range state.peers {
		// Every cached bundle parsed when the refresh admitted it.
		pool.AppendCertsFromPEM(b)
	}
	return pool
}

// NodeLinkTrustBundle returns, as PEM, the CAs a deployed fleet node must
// trust for the control plane that dials its node link: this server's
// platform CA bundle and, in cluster mode, the published bundle of every
// current member of the platform shard, read from the replicated store and
// the shard's membership at the call, so the node accepts the node-link
// credential of whichever member dials it. Each certificate appears once.
// It returns an error, and no bundle, while the platform CA is not ready or
// while any member other than this one has no parsable published bundle; the
// error names those members.
func (s *Server) NodeLinkTrustBundle(ctx context.Context) ([]byte, error) {
	state := s.clientCASnapshot()
	if state.ca == nil {
		return nil, errors.New("node-link trust: the platform CA is not ready")
	}
	bundle, err := state.ca.CABundle()
	if err != nil {
		return nil, fmt.Errorf("node-link trust: read the platform CA bundle: %w", err)
	}
	if err := checkMemberCABundle(bundle); err != nil {
		return nil, fmt.Errorf("node-link trust: the platform CA bundle: %w", err)
	}
	parts := [][]byte{bundle}
	if s.isClusterMode() {
		members, err := s.memberCABundles(ctx)
		if err != nil {
			return nil, err
		}
		parts = append(parts, members...)
	}
	merged := service.MergeCertificatePEM(parts...)
	if err := checkMemberCABundle(merged); err != nil {
		return nil, fmt.Errorf("node-link trust: the merged bundle: %w", err)
	}
	return merged, nil
}

// memberCABundles reads the published bundles and the platform shard's
// membership and returns the bundle of every current member other than
// this node, ordered by node ID. This node's own bundle is its current
// platform CA, which the caller adds: its published copy is never read,
// since it may still hold a CA this node has since replaced. Any other member without a parsable published bundle makes
// the set incomplete: the error names each such member and no bundle is
// returned.
func (s *Server) memberCABundles(ctx context.Context) ([][]byte, error) {
	src := s.clusterClientCASource()
	entries, err := src.bundles(ctx)
	if err != nil {
		return nil, fmt.Errorf("node-link trust: list published member CAs: %w", err)
	}
	members, err := src.members(ctx)
	if err != nil {
		return nil, fmt.Errorf("node-link trust: read cluster membership: %w", err)
	}
	if len(members.ids) == 0 {
		return nil, fmt.Errorf("node-link trust: platform shard %d membership is empty", qbshards.PlatformShardID)
	}
	published := make(map[uint64][]byte, len(entries))
	unusable := make(map[uint64]error)
	for key, b := range entries {
		id, ok := parseClusterClientCAKey(key)
		if !ok || !members.ids[id] {
			continue
		}
		if err := checkMemberCABundle(b); err != nil {
			unusable[id] = err
			continue
		}
		published[id] = b
	}
	ids := make([]uint64, 0, len(members.ids))
	for id := range members.ids {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var self uint64
	if s.config != nil {
		self = s.config.Raft.NodeID
	}
	var out [][]byte
	var missing []string
	for _, id := range ids {
		if id == self {
			continue
		}
		if b, ok := published[id]; ok {
			out = append(out, b)
			continue
		}
		if cause, ok := unusable[id]; ok {
			missing = append(missing, fmt.Sprintf("%s (%v)", clusterClientCAKey(id), cause))
			continue
		}
		missing = append(missing, clusterClientCAKey(id))
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("node-link trust is incomplete: no usable published CA for cluster members %s", strings.Join(missing, ", "))
	}
	return out, nil
}

// nodeLinkTrustGeneration names the trust the node link verifies fleet nodes
// against: a SHA-256 over the platform CA bundle and, in cluster mode, every
// other member's bundle in the order nodeLinkRootCAs appends them. It changes when
// any of them does, which retires the backends dialed under the old trust
// (remoteBackendPool). "" while the platform CA is not ready.
func (s *Server) nodeLinkTrustGeneration() string {
	state := s.clientCASnapshot()
	if state.ca == nil {
		return ""
	}
	bundle, err := state.ca.CABundle()
	if err != nil || len(bundle) == 0 {
		return ""
	}
	h := sha256.New()
	writeTrustPart(h, bundle)
	for _, b := range state.peers {
		writeTrustPart(h, b)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// onNodeLinkTrustChange registers f to run after the CAs node links verify
// under change: UpdateCA adopted a CA, or a refresh changed the members'
// bundles. f runs on the changing goroutine, with no lock of this server
// held.
func (s *Server) onNodeLinkTrustChange(f func()) {
	c := &s.clusterClientCAs
	c.mu.Lock()
	c.trustWatchers = append(c.trustWatchers, f)
	c.mu.Unlock()
}

// notifyNodeLinkTrustChange runs every onNodeLinkTrustChange watcher.
func (s *Server) notifyNodeLinkTrustChange() {
	c := &s.clusterClientCAs
	c.mu.Lock()
	watchers := append([]func(){}, c.trustWatchers...)
	c.mu.Unlock()
	for _, f := range watchers {
		f()
	}
}

// nodeLinkTrustsCA reports whether the CA certificate (DER) is one the node
// link verifies fleet nodes against: a certificate of the platform CA bundle
// or, in cluster mode, of another current member's bundle (nodeLinkRootCAs).
func (s *Server) nodeLinkTrustsCA(der []byte) bool {
	state := s.clientCASnapshot()
	if state.ca == nil || len(der) == 0 {
		return false
	}
	bundle, err := state.ca.CABundle()
	if err != nil {
		return false
	}
	for _, b := range append([][]byte{bundle}, state.peers...) {
		if pemHoldsCertificate(b, der) {
			return true
		}
	}
	return false
}

// checkMemberCABundle checks that bundle holds at least one certificate that
// can act as a CA: a parsable CERTIFICATE block whose basic constraints mark
// it a CA and whose key usage, when present, allows certificate signing. A
// leaf certificate, an empty bundle or one with no parsable certificate is
// refused, with what it lacked.
func checkMemberCABundle(bundle []byte) error {
	certs := 0
	rest := bundle
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		certs++
		if cert.BasicConstraintsValid && cert.IsCA &&
			(cert.KeyUsage == 0 || cert.KeyUsage&x509.KeyUsageCertSign != 0) {
			return nil
		}
	}
	if certs == 0 {
		return errors.New("no parsable certificate")
	}
	return fmt.Errorf("none of its %d certificates is a CA certificate", certs)
}

// pemHoldsCertificate reports whether bundle has a CERTIFICATE block whose
// bytes are der.
func pemHoldsCertificate(bundle, der []byte) bool {
	rest := bundle
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return false
		}
		if block.Type == "CERTIFICATE" && bytes.Equal(block.Bytes, der) {
			return true
		}
	}
}

// writeTrustPart writes one length-prefixed bundle into a trust hash, so two
// bundle lists hash alike only when they are the same list.
func writeTrustPart(h hash.Hash, b []byte) {
	_, _ = fmt.Fprintf(h, "%d:", len(b))
	_, _ = h.Write(b)
}

// clusterClientCACache holds the member bundles the last good refresh
// trusted and the listener config built from them. It is a field of Server;
// its zero value is ready to use.
type clusterClientCACache struct {
	mu sync.Mutex
	// publishSem serializes writes of this member's bundle
	// (writeClusterClientCA). It is a one-slot channel, not a mutex, so a
	// caller waiting behind a slow write gives up when its context ends.
	// publishSemOnce creates it.
	publishSem     chan struct{}
	publishSemOnce sync.Once
	// retrying is set while the one background retry worker of this server
	// runs (republishClusterClientCA); retryPending asks it for one more
	// write after its current one, for a CA adopted while it ran.
	retrying     bool
	retryPending bool
	// trustWatchers are called after the node-link trust changes
	// (onNodeLinkTrustChange).
	trustWatchers []func()
	// source overrides the server's replicated store; nil reads the server's.
	source clusterClientCASource
	// loaded is set once a refresh has succeeded.
	loaded bool
	// bundles are the current members' bundles, sorted; sum is their digest.
	bundles [][]byte
	// peers are bundles less this member's own (refreshClusterClientCAs).
	peers [][]byte
	sum   [sha256.Size]byte
	// cfg is base with bundles added to its ClientCAs.
	base *tls.Config
	cfg  *tls.Config
	// checked is when the last refresh started; refreshing is set while one
	// runs, so at most one runs at a time.
	checked    time.Time
	refreshing bool
}

func (s *Server) clusterClientCASource() clusterClientCASource {
	c := &s.clusterClientCAs
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.source != nil {
		return c.source
	}
	return serverClusterClientCASource{s: s}
}

// clusterClientCAConfig returns base with every current member's published
// platform CA added to its ClientCAs, so a certificate any member issued
// verifies here. Outside cluster mode, before the first refresh succeeds, or
// with no member bundles, base is returned unchanged. Only ClientCAs differs
// from base; ClientAuth, Certificates and every other field are kept.
//
// It reads the member set through clientCASnapshot. It runs on every
// handshake and never reads the store: it serves the cached set and, when that is older than clusterClientCARefreshInterval, starts a
// refresh in the background, so a slow scan cannot stall a handshake.
func (s *Server) clusterClientCAConfig(base *tls.Config) *tls.Config {
	if base == nil || !s.isClusterMode() {
		return base
	}
	s.startClusterClientCARefresh()
	state := s.clientCASnapshot()
	if len(state.members) == 0 {
		return base
	}
	c := &s.clusterClientCAs
	c.mu.Lock()
	defer c.mu.Unlock()
	current := c.sum == state.sum
	if current && c.base == base && c.cfg != nil {
		return c.cfg
	}
	var pool *x509.CertPool
	if base.ClientCAs != nil {
		pool = base.ClientCAs.Clone()
	} else {
		pool = x509.NewCertPool()
	}
	for _, b := range state.members {
		// Every cached bundle parsed when the refresh admitted it.
		pool.AppendCertsFromPEM(b)
	}
	cfg := base.Clone()
	cfg.ClientCAs = pool
	// A refresh that replaced the set after the copy was taken has cleared
	// the cache; a config built from the older copy is not cached over it.
	if current {
		c.base, c.cfg = base, cfg
	}
	return cfg
}

// startClusterClientCARefresh starts a background refresh when the cached set
// is older than clusterClientCARefreshInterval and none is running.
func (s *Server) startClusterClientCARefresh() {
	c := &s.clusterClientCAs
	c.mu.Lock()
	if c.refreshing || (!c.checked.IsZero() && time.Since(c.checked) < clusterClientCARefreshInterval) {
		c.mu.Unlock()
		return
	}
	c.refreshing, c.checked = true, time.Now()
	c.mu.Unlock()
	go func() {
		defer func() {
			c.mu.Lock()
			c.refreshing = false
			c.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), clusterClientCAListTimeout)
		defer cancel()
		if err := s.refreshClusterClientCAs(ctx); err != nil {
			s.logger.Warnf("Refreshing cluster member client CAs: %v", err)
		}
	}()
}

// refreshClusterClientCAs re-reads the published bundles and the platform
// shard's membership and caches the bundles of current members only. A
// bundle that does not parse, or whose key names no node, is left out. When
// this node leads the platform shard it deletes the bundles of removed
// members. A list or membership error, or an empty membership, keeps the
// last good set and is returned.
func (s *Server) refreshClusterClientCAs(ctx context.Context) error {
	src := s.clusterClientCASource()
	entries, err := src.bundles(ctx)
	if err != nil {
		return fmt.Errorf("list published cluster client CAs, keeping the last good set: %w", err)
	}
	members, err := src.members(ctx)
	if err != nil {
		return fmt.Errorf("read cluster membership, keeping the last good client CA set: %w", err)
	}
	if len(members.ids) == 0 {
		return fmt.Errorf("platform shard %d membership is empty, keeping the last good client CA set", qbshards.PlatformShardID)
	}

	var self uint64
	if s.config != nil {
		self = s.config.Raft.NodeID
	}
	var trusted, peers [][]byte
	var removed []string
	for key, b := range entries {
		id, ok := parseClusterClientCAKey(key)
		if !ok {
			s.logger.Warnf("Ignoring a published cluster client CA under an unrecognised key %q", key)
			continue
		}
		if !members.ids[id] {
			removed = append(removed, key)
			continue
		}
		if !x509.NewCertPool().AppendCertsFromPEM(b) {
			s.logger.Warnf("Ignoring the published cluster client CA %q: it is not parsable", key)
			continue
		}
		trusted = append(trusted, b)
		if id != self {
			peers = append(peers, b)
		}
	}
	sort.Slice(trusted, func(i, j int) bool { return bytes.Compare(trusted[i], trusted[j]) < 0 })
	sort.Slice(peers, func(i, j int) bool { return bytes.Compare(peers[i], peers[j]) < 0 })
	h := sha256.New()
	for _, b := range trusted {
		h.Write(b)
		h.Write([]byte{0})
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))

	c := &s.clusterClientCAs
	c.mu.Lock()
	changed := !c.loaded || c.sum != sum
	if changed {
		c.bundles, c.peers, c.sum, c.base, c.cfg = trusted, peers, sum, nil, nil
	}
	c.loaded = true
	c.mu.Unlock()
	if changed {
		s.notifyNodeLinkTrustChange()
	}

	if len(removed) == 0 || s.config == nil || members.leader == 0 || members.leader != s.config.Raft.NodeID {
		return nil
	}
	sort.Strings(removed)
	var errs []error
	for _, key := range removed {
		if err := src.remove(ctx, key); err != nil {
			errs = append(errs, fmt.Errorf("delete the published client CA %s of a removed cluster member: %w", key, err))
			continue
		}
		s.logger.Infof("Deleted the published client CA %s of a removed cluster member", key)
	}
	return errors.Join(errs...)
}
