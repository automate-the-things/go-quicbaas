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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// bridgeLeaseFile names the file, under the runtime root, that records which
// bridge address each container holds and which host ports it publishes.
const bridgeLeaseFile = "bridge-leases.json"

// ErrBridgeAddressesExhausted refuses a container when every host address of
// the bridge subnet is already leased.
var ErrBridgeAddressesExhausted = errors.New("containerruntime: no free address on the bridge subnet")

// ErrHostPortInUse refuses a container that asks to publish a host port
// another container already publishes on an overlapping host address with
// the same protocol.
var ErrHostPortInUse = errors.New("containerruntime: host port already published")

// ErrInvalidPortMapping refuses a published port the bridge cannot forward.
var ErrInvalidPortMapping = errors.New("containerruntime: invalid port mapping")

// bridgeLease is one container's hold on the bridge: its address and the
// host ports forwarded to it.
type bridgeLease struct {
	ContainerID string        `json:"container_id"`
	Address     netip.Addr    `json:"address"`
	Ports       []PortMapping `json:"ports,omitempty"`
}

type bridgeLeaseState struct {
	Subnet netip.Prefix  `json:"subnet"`
	Leases []bridgeLease `json:"leases"`
}

// bridgeIPAM hands each bridge-networked container one address of the bridge
// subnet and reserves the host ports it publishes. The gateway (the bridge's
// own address) is the subnet's first host address; containers take the
// lowest free address after it. The state is one file, replaced atomically
// on every change, so a later process of the agent sees the leases an
// earlier one left and never hands out an address or a host port a leftover
// container still holds until that container is released.
type bridgeIPAM struct {
	mu     sync.Mutex
	path   string
	subnet netip.Prefix
}

// newBridgeIPAM opens the lease file at path for subnet. The subnet must be
// an IPv4 prefix in canonical form, /16 to /30. A lease file written for a
// different subnet is refused while it still holds leases.
func newBridgeIPAM(path string, subnet netip.Prefix) (*bridgeIPAM, error) {
	if !subnet.IsValid() || !subnet.Addr().Is4() {
		return nil, fmt.Errorf("containerruntime: bridge subnet %q is not an IPv4 prefix", subnet)
	}
	if subnet.Masked() != subnet {
		return nil, fmt.Errorf("containerruntime: bridge subnet %s has host bits set", subnet)
	}
	if bits := subnet.Bits(); bits < 16 || bits > 30 {
		return nil, fmt.Errorf("containerruntime: bridge subnet %s must be /16 to /30", subnet)
	}
	ipam := &bridgeIPAM{path: path, subnet: subnet}
	state, err := ipam.load()
	if err != nil {
		return nil, err
	}
	if len(state.Leases) > 0 && state.Subnet != subnet {
		return nil, fmt.Errorf("containerruntime: bridge leases in %s are for subnet %s, not %s", path, state.Subnet, subnet)
	}
	return ipam, nil
}

// Gateway is the bridge's own address, the subnet's first host address.
func (b *bridgeIPAM) Gateway() netip.Addr {
	return b.subnet.Addr().Next()
}

// Allocate leases an address to containerID and reserves its published
// ports. A container that already holds a lease gets the same lease back.
// Each port is checked before anything is recorded: a refused container
// holds nothing.
func (b *bridgeIPAM) Allocate(containerID string, ports []PortMapping) (bridgeLease, error) {
	if containerID == "" {
		return bridgeLease{}, errors.New("containerruntime: bridge lease needs a container id")
	}
	normalized := make([]PortMapping, 0, len(ports))
	for _, p := range ports {
		port, err := normalizePortMapping(p)
		if err != nil {
			return bridgeLease{}, err
		}
		for _, earlier := range normalized {
			if portsConflict(earlier, port) {
				return bridgeLease{}, fmt.Errorf("%w: %s/%d asked for twice", ErrHostPortInUse, port.Protocol, port.HostPort)
			}
		}
		normalized = append(normalized, port)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	state, err := b.load()
	if err != nil {
		return bridgeLease{}, err
	}
	if i := slices.IndexFunc(state.Leases, func(l bridgeLease) bool { return l.ContainerID == containerID }); i >= 0 {
		return state.Leases[i], nil
	}
	for _, port := range normalized {
		for _, lease := range state.Leases {
			for _, held := range lease.Ports {
				if portsConflict(held, port) {
					return bridgeLease{}, fmt.Errorf("%w: %s/%d is published by container %s", ErrHostPortInUse, port.Protocol, port.HostPort, lease.ContainerID)
				}
			}
		}
	}
	addr, err := b.freeAddress(state.Leases)
	if err != nil {
		return bridgeLease{}, err
	}
	lease := bridgeLease{ContainerID: containerID, Address: addr, Ports: normalized}
	state.Subnet = b.subnet
	state.Leases = append(state.Leases, lease)
	if err := b.store(state); err != nil {
		return bridgeLease{}, err
	}
	return lease, nil
}

// Release returns containerID's address and host ports. Releasing a
// container that holds no lease is not an error.
func (b *bridgeIPAM) Release(containerID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	state, err := b.load()
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(state.Leases, func(l bridgeLease) bool { return l.ContainerID == containerID })
	if len(kept) == len(state.Leases) && state.Subnet == b.subnet {
		return nil
	}
	state.Subnet = b.subnet
	state.Leases = kept
	return b.store(state)
}

// Leases lists the leases on record, in the order they were made.
func (b *bridgeIPAM) Leases() ([]bridgeLease, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	state, err := b.load()
	if err != nil {
		return nil, err
	}
	return state.Leases, nil
}

func (b *bridgeIPAM) freeAddress(leases []bridgeLease) (netip.Addr, error) {
	held := make(map[netip.Addr]struct{}, len(leases))
	for _, l := range leases {
		held[l.Address] = struct{}{}
	}
	broadcast := lastAddress(b.subnet)
	for addr := b.Gateway().Next(); addr.IsValid() && addr.Less(broadcast); addr = addr.Next() {
		if _, taken := held[addr]; !taken {
			return addr, nil
		}
	}
	return netip.Addr{}, fmt.Errorf("%w %s", ErrBridgeAddressesExhausted, b.subnet)
}

func (b *bridgeIPAM) load() (bridgeLeaseState, error) {
	var state bridgeLeaseState
	data, err := os.ReadFile(b.path)
	if errors.Is(err, fs.ErrNotExist) {
		return bridgeLeaseState{Subnet: b.subnet}, nil
	}
	if err != nil {
		return state, fmt.Errorf("containerruntime: read bridge leases: %w", err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("containerruntime: bridge leases in %s are unreadable: %w", b.path, err)
	}
	return state, nil
}

func (b *bridgeIPAM) store(state bridgeLeaseState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.path), 0700); err != nil {
		return fmt.Errorf("containerruntime: write bridge leases: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(b.path), bridgeLeaseFile+".*")
	if err != nil {
		return fmt.Errorf("containerruntime: write bridge leases: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("containerruntime: write bridge leases: %w", errors.Join(err, tmp.Close()))
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("containerruntime: write bridge leases: %w", errors.Join(err, tmp.Close()))
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("containerruntime: write bridge leases: %w", err)
	}
	if err := os.Rename(tmp.Name(), b.path); err != nil {
		return fmt.Errorf("containerruntime: write bridge leases: %w", err)
	}
	return nil
}

// normalizePortMapping checks a published port and fills in its defaults:
// protocol tcp, host address any.
func normalizePortMapping(p PortMapping) (PortMapping, error) {
	switch p.Protocol {
	case "":
		p.Protocol = "tcp"
	case "tcp", "udp":
	default:
		return p, fmt.Errorf("%w: protocol %q is not tcp or udp", ErrInvalidPortMapping, p.Protocol)
	}
	if p.HostPort == 0 || p.ContainerPort == 0 {
		return p, fmt.Errorf("%w: port 0 cannot be published (%d:%d)", ErrInvalidPortMapping, p.HostPort, p.ContainerPort)
	}
	if p.HostIP != "" {
		addr, err := netip.ParseAddr(p.HostIP)
		if err != nil || !addr.Is4() {
			return p, fmt.Errorf("%w: host address %q is not an IPv4 address", ErrInvalidPortMapping, p.HostIP)
		}
		if addr.IsUnspecified() {
			p.HostIP = ""
		} else {
			p.HostIP = addr.String()
		}
	}
	return p, nil
}

// portsConflict reports whether two normalized published ports would bind
// the same host socket: same protocol and port, on the same host address or
// with either one bound to every address.
func portsConflict(a, b PortMapping) bool {
	if a.Protocol != b.Protocol || a.HostPort != b.HostPort {
		return false
	}
	return a.HostIP == "" || b.HostIP == "" || a.HostIP == b.HostIP
}

// lastAddress is the subnet's last address, its broadcast address.
func lastAddress(subnet netip.Prefix) netip.Addr {
	b := subnet.Addr().As4()
	hostBits := 32 - subnet.Bits()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v |= (1 << hostBits) - 1
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}
