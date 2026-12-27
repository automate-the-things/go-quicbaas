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
	"fmt"
	"sync"
	"testing"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/testutil"
	"github.com/jeremyhahn/go-quicbaas/pkg/testutil/xkmsca"
)

// TestClientCASnapshot_CAReadersRacingUpdateCA reads the platform CA through
// CA, GetCertificateAuthority, the profile registrations and the XKMS service
// binding while UpdateCA replaces it. Run under -race it checks that each
// reads the CA only through clientCASnapshot, and that after the last
// UpdateCA every getter returns the last CA.
func TestClientCASnapshot_CAReadersRacingUpdateCA(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	if s.caAdapter == nil {
		t.Fatal("the test server has no CA adapter")
	}
	// startService marks the adapter wired; this server is not started.
	s.caWired.Store(true)

	cas := make([]xkmssdk.TrustedCA, 4)
	for i := range cas {
		cas[i] = xkmsca.New(t, fmt.Sprintf("CA readers %d %s", i, t.Name()))
	}
	if err := s.UpdateCA(cas[0]); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}

	// The getters and the other readers run in goroutines of their own, so
	// no lock one reader takes orders another reader's access.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 64 {
				if s.CA() == nil || s.GetCertificateAuthority() == nil {
					t.Error("a CA getter returned nil while a CA is adopted")
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range cas {
				if err := s.registerFleetNodeProfile(); err != nil {
					t.Errorf("registerFleetNodeProfile: %v", err)
				}
				if err := s.registerCeremonyProfiles(); err != nil {
					t.Errorf("registerCeremonyProfiles: %v", err)
				}
				s.bindCAToXKMSService()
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
	wg.Wait()

	last := cas[len(cas)-1]
	if s.CA() != last || s.GetCertificateAuthority() != last {
		t.Fatal("a CA getter does not return the last CA UpdateCA adopted")
	}
}

// TestClientCASnapshot_LazyBuildersRacingUpdateCA builds the REST and MCP
// servers, as ModuleRESTServer and ModuleMCPServer do on first use, while
// UpdateCA replaces the CA. Run under -race it checks that each builder reads
// the CA once, through clientCASnapshot.
func TestClientCASnapshot_LazyBuildersRacingUpdateCA(t *testing.T) {
	s := newClientCATestServer(t, true, "")
	s.caWired.Store(true)
	s.quicBaaSService = testutil.NewMockQuicBaaS()

	cas := make([]xkmssdk.TrustedCA, 4)
	for i := range cas {
		cas[i] = xkmsca.New(t, fmt.Sprintf("lazy builders %d %s", i, t.Name()))
	}
	if err := s.UpdateCA(cas[0]); err != nil {
		t.Fatalf("UpdateCA: %v", err)
	}

	// UpdateCA rotates through the CAs for as long as the builders run, so
	// every read a builder makes falls inside a rotation.
	var builders, rotator sync.WaitGroup
	done := make(chan struct{})
	rotator.Add(1)
	go func() {
		defer rotator.Done()
		for i := 1; ; i++ {
			select {
			case <-done:
				return
			default:
			}
			if err := s.UpdateCA(cas[i%len(cas)]); err != nil {
				t.Errorf("UpdateCA: %v", err)
				return
			}
		}
	}()
	builders.Add(2)
	go func() {
		defer builders.Done()
		for range cas {
			if _, err := s.buildRESTServer(); err != nil {
				t.Errorf("buildRESTServer: %v", err)
			}
		}
	}()
	go func() {
		defer builders.Done()
		for range cas {
			if _, err := s.buildMCPServer(); err != nil {
				t.Errorf("buildMCPServer: %v", err)
			}
		}
	}()
	builders.Wait()
	close(done)
	rotator.Wait()
}
