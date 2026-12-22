//go:build !integration && raft && local && quic && rest && mcp && vector && timeseries && rag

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

package server

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"sync"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// TestClientCASnapshot_CeremonyAndClusterConfigRacingUpdateCA reads the
// client-CA state through ceremonyCAAdapter and clusterClientCAConfig while
// UpdateCA replaces the platform CA and the member set is replaced as a
// refresh replaces it. Run under -race it checks that both read the state
// only through clientCASnapshot, and that the cached cluster configuration is
// the one built from the last member set.
func TestClientCASnapshot_CeremonyAndClusterConfigRacingUpdateCA(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	if s.caAdapter == nil {
		t.Fatal("the test server has no CA adapter")
	}
	// startService marks the adapter wired; this server is not started.
	s.caWired.Store(true)
	s.config.Server.Mode = config.ServerModeCluster

	cas := make([]xkmssdk.TrustedCA, 4)
	for i := range cas {
		cas[i] = xkmsca.New(t, fmt.Sprintf("ceremony and cluster readers %d %s", i, t.Name()))
	}
	if err := s.UpdateCA(cas[0]); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}
	members := make([][]byte, 4)
	for i := range members {
		members[i] = newFakeTrustedCA(t).bundlePEM
	}
	setMembers := func(b []byte) {
		c := &s.clusterClientCAs
		c.mu.Lock()
		defer c.mu.Unlock()
		c.bundles = [][]byte{b}
		c.sum = sha256.Sum256(b)
		c.base, c.cfg = nil, nil
		c.loaded = true
		// A refresh just ran, so no reader starts one against the store.
		c.checked = time.Now()
	}
	setMembers(members[0])

	base := &tls.Config{MinVersion: tls.VersionTLS13}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range cas {
				if s.ceremonyCAAdapter() == nil {
					t.Error("ceremonyCAAdapter returned nil while a CA is adopted")
				}
				if cfg := s.clusterClientCAConfig(base); cfg == nil || cfg.ClientCAs == nil {
					t.Error("clusterClientCAConfig returned no client CAs while members are cached")
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for _, ca := range cas[1:] {
			if err := s.UpdateCA(ca); err != nil {
				t.Errorf("UpdateCA: %v", err)
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for _, b := range members[1:] {
			setMembers(b)
		}
	}()
	wg.Wait()

	if s.ceremonyCAAdapter() == nil {
		t.Fatal("ceremonyCAAdapter returned nil after the last UpdateCA")
	}
	if got := s.clientCASnapshot().ca; got != cas[len(cas)-1] {
		t.Fatal("the snapshot after the last UpdateCA does not hold the last CA")
	}
	want := x509.NewCertPool()
	if !want.AppendCertsFromPEM(members[len(members)-1]) {
		t.Fatal("the last member bundle does not parse")
	}
	for i := 0; i < 2; i++ {
		cfg := s.clusterClientCAConfig(base)
		if cfg == nil || !cfg.ClientCAs.Equal(want) {
			t.Fatalf("call %d: the cluster client CAs are not the last member set", i)
		}
	}
}
