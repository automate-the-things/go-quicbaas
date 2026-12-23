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

package containerruntime

import (
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestIPAM(t *testing.T, subnet string) (*bridgeIPAM, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), bridgeLeaseFile)
	ipam, err := newBridgeIPAM(path, netip.MustParsePrefix(subnet))
	require.NoError(t, err)
	return ipam, path
}

func TestBridgeIPAM_RefusesSubnetsItCannotServe(t *testing.T) {
	path := filepath.Join(t.TempDir(), bridgeLeaseFile)
	for _, subnet := range []string{"fd00::/64", "10.88.0.1/16", "10.0.0.0/8", "10.88.0.0/31"} {
		_, err := newBridgeIPAM(path, netip.MustParsePrefix(subnet))
		assert.Error(t, err, subnet)
	}
	_, err := newBridgeIPAM(path, netip.Prefix{})
	assert.Error(t, err)
}

func TestBridgeIPAM_GatewayIsFirstAndContainersTakeTheLowestFreeAddress(t *testing.T) {
	ipam, _ := newTestIPAM(t, "10.88.0.0/24")
	assert.Equal(t, netip.MustParseAddr("10.88.0.1"), ipam.Gateway())

	a, err := ipam.Allocate("a", nil)
	require.NoError(t, err)
	b, err := ipam.Allocate("b", nil)
	require.NoError(t, err)
	assert.Equal(t, netip.MustParseAddr("10.88.0.2"), a.Address)
	assert.Equal(t, netip.MustParseAddr("10.88.0.3"), b.Address)

	require.NoError(t, ipam.Release("a"))
	c, err := ipam.Allocate("c", nil)
	require.NoError(t, err)
	assert.Equal(t, netip.MustParseAddr("10.88.0.2"), c.Address, "a released address is reused")
}

func TestBridgeIPAM_AllocateIsIdempotentPerContainer(t *testing.T) {
	ipam, _ := newTestIPAM(t, "10.88.0.0/24")
	first, err := ipam.Allocate("a", []PortMapping{{HostPort: 8080, ContainerPort: 80}})
	require.NoError(t, err)
	again, err := ipam.Allocate("a", []PortMapping{{HostPort: 8080, ContainerPort: 80}})
	require.NoError(t, err)
	assert.Equal(t, first, again)
	leases, err := ipam.Leases()
	require.NoError(t, err)
	assert.Len(t, leases, 1)
}

func TestBridgeIPAM_ExhaustionNeverHandsOutGatewayOrBroadcast(t *testing.T) {
	// A /30 has two host addresses: the gateway and one container.
	ipam, _ := newTestIPAM(t, "10.88.0.0/30")
	lease, err := ipam.Allocate("a", nil)
	require.NoError(t, err)
	assert.Equal(t, netip.MustParseAddr("10.88.0.2"), lease.Address)

	_, err = ipam.Allocate("b", nil)
	require.ErrorIs(t, err, ErrBridgeAddressesExhausted)
	leases, err := ipam.Leases()
	require.NoError(t, err)
	assert.Len(t, leases, 1, "a refused container holds nothing")
}

func TestBridgeIPAM_HostPortConflicts(t *testing.T) {
	ipam, _ := newTestIPAM(t, "10.88.0.0/24")
	_, err := ipam.Allocate("a", []PortMapping{{HostPort: 8080, ContainerPort: 80}})
	require.NoError(t, err)

	cases := []struct {
		name     string
		port     PortMapping
		conflict bool
	}{
		{"same port, any address", PortMapping{HostPort: 8080, ContainerPort: 81}, true},
		{"same port, explicit tcp", PortMapping{HostPort: 8080, ContainerPort: 81, Protocol: "tcp"}, true},
		{"same port, one address under any", PortMapping{HostIP: "127.0.0.1", HostPort: 8080, ContainerPort: 81}, true},
		{"same port, 0.0.0.0 is any", PortMapping{HostIP: "0.0.0.0", HostPort: 8080, ContainerPort: 81}, true},
		{"same port, udp", PortMapping{HostPort: 8080, ContainerPort: 81, Protocol: "udp"}, false},
		{"other port", PortMapping{HostPort: 8081, ContainerPort: 80}, false},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := "c" + string(rune('0'+i))
			_, err := ipam.Allocate(id, []PortMapping{tc.port})
			if tc.conflict {
				require.ErrorIs(t, err, ErrHostPortInUse)
				return
			}
			require.NoError(t, err)
			require.NoError(t, ipam.Release(id))
		})
	}
}

func TestBridgeIPAM_DistinctHostAddressesShareAPort(t *testing.T) {
	ipam, _ := newTestIPAM(t, "10.88.0.0/24")
	_, err := ipam.Allocate("a", []PortMapping{{HostIP: "127.0.0.1", HostPort: 53, ContainerPort: 53, Protocol: "udp"}})
	require.NoError(t, err)
	_, err = ipam.Allocate("b", []PortMapping{{HostIP: "127.0.0.2", HostPort: 53, ContainerPort: 53, Protocol: "udp"}})
	require.NoError(t, err)
	_, err = ipam.Allocate("c", []PortMapping{{HostPort: 53, ContainerPort: 53, Protocol: "udp"}})
	require.ErrorIs(t, err, ErrHostPortInUse)
}

func TestBridgeIPAM_RefusesAPortAskedForTwice(t *testing.T) {
	ipam, _ := newTestIPAM(t, "10.88.0.0/24")
	_, err := ipam.Allocate("a", []PortMapping{
		{HostPort: 8080, ContainerPort: 80},
		{HostIP: "127.0.0.1", HostPort: 8080, ContainerPort: 81},
	})
	require.ErrorIs(t, err, ErrHostPortInUse)
}

func TestBridgeIPAM_RefusesPortsItCannotForward(t *testing.T) {
	ipam, _ := newTestIPAM(t, "10.88.0.0/24")
	for _, p := range []PortMapping{
		{HostPort: 0, ContainerPort: 80},
		{HostPort: 80, ContainerPort: 0},
		{HostPort: 80, ContainerPort: 80, Protocol: "sctp"},
		{HostIP: "::1", HostPort: 80, ContainerPort: 80},
		{HostIP: "localhost", HostPort: 80, ContainerPort: 80},
	} {
		_, err := ipam.Allocate("a", []PortMapping{p})
		assert.ErrorIs(t, err, ErrInvalidPortMapping, "%+v", p)
	}
	leases, err := ipam.Leases()
	require.NoError(t, err)
	assert.Empty(t, leases)
}

func TestBridgeIPAM_LeasesSurviveARestart(t *testing.T) {
	ipam, path := newTestIPAM(t, "10.88.0.0/24")
	_, err := ipam.Allocate("leftover", []PortMapping{{HostPort: 8080, ContainerPort: 80}})
	require.NoError(t, err)

	reopened, err := newBridgeIPAM(path, netip.MustParsePrefix("10.88.0.0/24"))
	require.NoError(t, err)
	next, err := reopened.Allocate("next", nil)
	require.NoError(t, err)
	assert.Equal(t, netip.MustParseAddr("10.88.0.3"), next.Address, "the leftover's address stays held")
	_, err = reopened.Allocate("rival", []PortMapping{{HostPort: 8080, ContainerPort: 80}})
	require.ErrorIs(t, err, ErrHostPortInUse, "the leftover's port stays held")

	require.NoError(t, reopened.Release("leftover"))
	_, err = reopened.Allocate("rival", []PortMapping{{HostPort: 8080, ContainerPort: 80}})
	require.NoError(t, err)
}

func TestBridgeIPAM_RefusesLeasesForAnotherSubnet(t *testing.T) {
	ipam, path := newTestIPAM(t, "10.88.0.0/24")
	_, err := ipam.Allocate("a", nil)
	require.NoError(t, err)
	_, err = newBridgeIPAM(path, netip.MustParsePrefix("10.89.0.0/24"))
	require.Error(t, err)

	require.NoError(t, ipam.Release("a"))
	_, err = newBridgeIPAM(path, netip.MustParsePrefix("10.89.0.0/24"))
	require.NoError(t, err, "an empty lease file binds no subnet")
}

func TestBridgeIPAM_UnreadableLeaseFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), bridgeLeaseFile)
	require.NoError(t, os.WriteFile(path, []byte("{not json"), 0600))
	_, err := newBridgeIPAM(path, netip.MustParsePrefix("10.88.0.0/24"))
	require.Error(t, err)
}

func TestBridgeIPAM_ReleaseOfUnknownContainerIsNotAnError(t *testing.T) {
	ipam, path := newTestIPAM(t, "10.88.0.0/24")
	require.NoError(t, ipam.Release("nobody"))
	_, err := os.Stat(path)
	assert.ErrorIs(t, err, os.ErrNotExist, "releasing nothing writes nothing")
}

func TestBridgeIPAM_ConcurrentAllocationsGetDistinctAddresses(t *testing.T) {
	ipam, _ := newTestIPAM(t, "10.88.0.0/24")
	const n = 32
	addrs := make([]netip.Addr, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := ipam.Allocate("c"+string(rune('A'+i)), nil)
			assert.NoError(t, err)
			addrs[i] = lease.Address
		}()
	}
	wg.Wait()
	seen := map[netip.Addr]bool{}
	for _, a := range addrs {
		assert.False(t, seen[a], "address %s handed out twice", a)
		seen[a] = true
	}
}

func TestLastAddress(t *testing.T) {
	assert.Equal(t, netip.MustParseAddr("10.88.255.255"), lastAddress(netip.MustParsePrefix("10.88.0.0/16")))
	assert.Equal(t, netip.MustParseAddr("10.88.0.3"), lastAddress(netip.MustParsePrefix("10.88.0.0/30")))
}
