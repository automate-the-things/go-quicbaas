package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"sort"
	"sync"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
)

// clusterClientCAPrefix namespaces the platform CA bundles cluster members
// publish on the replicated KV of the cluster CA shard.
//
// Each node's platform CA (s.xkmsCA) is a per-node root: it is created over
// the node's own data directory on first boot. A principal enrolled at one
// node holds a certificate that node's CA signed, and must be able to log in
// at any member. So every member publishes its bundle here and every member's
// listener trusts every published bundle as a client CA. Only cluster members
// can write this system-shard prefix, so the set of trusted CAs is exactly the
// set of member platform CAs.
const clusterClientCAPrefix = "cluster-client-cas/"

const (
	clusterClientCAPublishMinBackoff = 250 * time.Millisecond
	clusterClientCAPublishMaxBackoff = 5 * time.Second
	clusterClientCAListTimeout       = 2 * time.Second
)

// clusterClientCARefreshInterval bounds how often a handshake re-reads the
// published bundles. A variable so tests can force a refresh.
var clusterClientCARefreshInterval = 2 * time.Second

// clusterClientCABundlesFn lists and reads every bundle published under
// clusterClientCAPrefix. A package seam so tests can stub the replicated store.
var clusterClientCABundlesFn = func(s *Server, ctx context.Context) ([][]byte, error) {
	kv, err := s.clusterClientCABackend()
	if err != nil {
		return nil, err
	}
	var bundles [][]byte
	err = kv.Scan(ctx, "", func(_ string, value []byte) error {
		bundles = append(bundles, bytes.Clone(value))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return bundles, nil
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
	if !s.isClusterMode() || s.xkmsCA == nil || s.qrdbClient == nil {
		return nil
	}
	key := fmt.Sprintf("node-%d", s.config.Raft.NodeID)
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

// runClusterClientCAPublisher runs publishClusterClientCA with a context
// cancelled when the server shuts down.
func (s *Server) runClusterClientCAPublisher() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if s.shutdownChan != nil {
		go func() {
			select {
			case <-s.shutdownChan:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	_ = s.publishClusterClientCA(ctx)
}

func (s *Server) writeClusterClientCA(ctx context.Context, key string) error {
	bundle, err := s.xkmsCA.CABundle()
	if err != nil {
		return fmt.Errorf("read platform CA bundle: %w", err)
	}
	if len(bundle) == 0 {
		return fmt.Errorf("platform CA bundle is empty")
	}
	kv, err := s.clusterClientCABackend()
	if err != nil {
		return err
	}
	return kv.Put(ctx, key, bundle)
}

// clusterClientCACache holds the last good listener config built from a base
// config and the published bundles.
type clusterClientCACache struct {
	mu      sync.Mutex
	base    *tls.Config
	sum     [sha256.Size]byte
	cfg     *tls.Config
	checked time.Time
}

// clusterClientCACaches maps a *Server to its cache.
var clusterClientCACaches sync.Map

// clusterClientCAConfig returns base with every published member platform CA
// added to its ClientCAs, so a certificate any member issued verifies here.
// Outside cluster mode, or with no published bundles, base is returned
// unchanged. Only ClientCAs differs from base; ClientAuth, Certificates and
// every other field are kept. A list error or an unparsable bundle keeps the
// last good config, which never holds fewer CAs than base.
func (s *Server) clusterClientCAConfig(base *tls.Config) *tls.Config {
	if base == nil || !s.isClusterMode() {
		return base
	}
	v, _ := clusterClientCACaches.LoadOrStore(s, &clusterClientCACache{})
	c, ok := v.(*clusterClientCACache)
	if !ok {
		s.logger.Warnf("Cluster client CA cache entry has an unexpected type %T; serving the base client CAs only", v)
		return base
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	lastGood := func() *tls.Config {
		if c.base == base && c.cfg != nil {
			return c.cfg
		}
		return base
	}
	if c.base == base && c.cfg != nil && time.Since(c.checked) < clusterClientCARefreshInterval {
		return c.cfg
	}

	ctx, cancel := context.WithTimeout(context.Background(), clusterClientCAListTimeout)
	defer cancel()
	bundles, err := clusterClientCABundlesFn(s, ctx)
	if err != nil {
		s.logger.Warnf("Listing cluster member client CAs failed, keeping the last good set: %v", err)
		c.checked = time.Now()
		return lastGood()
	}
	if len(bundles) == 0 {
		c.base, c.cfg, c.sum, c.checked = base, base, [sha256.Size]byte{}, time.Now()
		return base
	}

	sorted := make([][]byte, len(bundles))
	copy(sorted, bundles)
	sort.Slice(sorted, func(i, j int) bool { return bytes.Compare(sorted[i], sorted[j]) < 0 })
	h := sha256.New()
	for _, b := range sorted {
		h.Write(b)
		h.Write([]byte{0})
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	if c.base == base && c.cfg != nil && c.sum == sum {
		c.checked = time.Now()
		return c.cfg
	}

	var pool *x509.CertPool
	if base.ClientCAs != nil {
		pool = base.ClientCAs.Clone()
	} else {
		pool = x509.NewCertPool()
	}
	for _, b := range sorted {
		if !pool.AppendCertsFromPEM(b) {
			s.logger.Warnf("A published cluster member client CA bundle is not parsable, keeping the last good set")
			c.checked = time.Now()
			return lastGood()
		}
	}
	cfg := base.Clone()
	cfg.ClientCAs = pool
	c.base, c.cfg, c.sum, c.checked = base, cfg, sum, time.Now()
	return cfg
}
