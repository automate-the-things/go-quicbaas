package service

import (
	"context"
	stderrors "errors"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// ErrLaunchStoreNoConditionalWrites is returned by a conditional write of the
// launch store when the qrdb transport does not carry them. The store never
// falls back to an unconditional write.
var ErrLaunchStoreNoConditionalWrites = stderrors.New("launch store: the qrdb transport has no conditional writes")

// launchKV is what the launch store needs of its key-value store. The
// conditional writes are part of it, so a store without them cannot hold a
// cluster manifest.
type launchKV interface {
	// Get returns the value stored under key and whether one is stored.
	Get(ctx context.Context, key string) ([]byte, bool, error)

	// Put stores value under key.
	Put(ctx context.Context, key string, value []byte) error

	// PutIfAbsent stores value only when key is absent, and reports whether
	// it did.
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)

	// CompareAndSwap replaces key's value with next only when it equals
	// expected, and reports whether it did.
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

// LaunchStore holds the record of launches, go-quicbaas's own data: each
// node's measurement log and launch bindings (MeasurementLogStore) and the
// signed cluster manifests (ClusterManifests). It holds no endorsement, no
// reference value and no attestation result: those are the Verifier's.
//
// Its records keep the keys they have had since they were first stored, which
// no Verifier record uses, so a node that starts this version finds its log
// and its bindings:
//
//	__sys:attest/measurement-log/<node>
//	__sys:attest/measurement-log/<node>/launch-bindings
//	__sys:attest/manifest/current (the system tenant)
//	__sys:attest-t/<tenant>/manifest/current
type LaunchStore struct {
	kv launchKV
}

// launchShardID is the qrdb shard the launch store lives on: the platform shard
// every other system-namespace record uses.
const launchShardID = 1

// NewLaunchStore returns the launch store over a qrdb client resolver. The
// client is that of the system shard, launchShardID.
func NewLaunchStore(client func() (*qrdbsdk.Client, error)) *LaunchStore {
	return newLaunchStore(&qrdbLaunchKV{client: client})
}

func newLaunchStore(kv launchKV) *LaunchStore {
	return &LaunchStore{kv: kv}
}

// qrdbLaunchKV is the launch store's go-qrdb key-value store.
type qrdbLaunchKV struct {
	client func() (*qrdbsdk.Client, error)
}

func (s *qrdbLaunchKV) Get(ctx context.Context, key string) ([]byte, bool, error) {
	c, err := s.client()
	if err != nil {
		return nil, false, err
	}
	value, err := c.KV().Get(ctx, key)
	var missing *qrdbtransport.KeyNotFoundError
	if stderrors.As(err, &missing) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (s *qrdbLaunchKV) Put(ctx context.Context, key string, value []byte) error {
	c, err := s.client()
	if err != nil {
		return err
	}
	return c.KV().Put(ctx, key, value)
}

// conditional returns the client's conditional-write verbs, or
// ErrLaunchStoreNoConditionalWrites when the transport does not carry them.
func (s *qrdbLaunchKV) conditional() (qrdbtransport.GuardedKVClient, error) {
	c, err := s.client()
	if err != nil {
		return nil, err
	}
	kv, ok := c.KV().(qrdbtransport.GuardedKVClient)
	if !ok {
		return nil, ErrLaunchStoreNoConditionalWrites
	}
	return kv, nil
}

func (s *qrdbLaunchKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	kv, err := s.conditional()
	if err != nil {
		return false, err
	}
	return kv.PutIfAbsent(ctx, key, value)
}

func (s *qrdbLaunchKV) CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error) {
	kv, err := s.conditional()
	if err != nil {
		return false, err
	}
	return kv.CompareAndSwap(ctx, key, expected, next)
}
