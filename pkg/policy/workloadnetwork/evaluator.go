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

// Package workloadnetwork is the workload-network policy kind
// (docs/service-policy/engineering.md §4): a document selects units by label
// and namespace and lists the ingress and egress peers and ports they allow.
// go-quicbaas signs, stores, verifies and serves these documents and decides
// a single flow against one of them; go-trusted-platform enforces them on the
// wire.
package workloadnetwork

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Selector picks units of the tenant: every unit whose labels contain every
// pair in MatchLabels and, when Namespace is set, that is in that namespace.
type Selector struct {
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
	Namespace   string            `json:"namespace,omitempty"`
}

// Peer is one end a rule allows: exactly one of Selector, Identity or CIDR.
type Peer struct {
	Selector *Selector `json:"selector,omitempty"`
	Identity string    `json:"identity,omitempty"`
	CIDR     string    `json:"cidr,omitempty"`
}

// Port is a port or port range; an absent protocol is TCP.
type Port struct {
	Protocol string `json:"protocol,omitempty"`
	Port     int    `json:"port"`
	EndPort  int    `json:"endPort,omitempty"`
}

// Rule allows traffic with any listed peer on any listed port (every port
// when Ports is empty).
type Rule struct {
	Peers []Peer `json:"peers"`
	Ports []Port `json:"ports,omitempty"`
}

// Spec is the document's spec.
type Spec struct {
	Selector *Selector `json:"selector"`
	Ingress  []Rule    `json:"ingress,omitempty"`
	Egress   []Rule    `json:"egress,omitempty"`
}

// Direction names the side of a flow the decision is for.
type Direction string

// The two directions.
const (
	Ingress Direction = "ingress"
	Egress  Direction = "egress"
)

// Unit is a unit instance as the service plane records it.
type Unit struct {
	Labels    map[string]string
	Namespace string
	// Identity is the unit's SPIFFE ID, proven by its certificate.
	Identity string
	// Addr is the unit's address, for a CIDR peer.
	Addr netip.Addr
}

// Flow is one decision: may Unit exchange traffic with Peer in Direction on
// Protocol/Port? An empty Protocol is TCP.
type Flow struct {
	Direction Direction
	Unit      Unit
	Peer      Unit
	Protocol  string
	Port      int
}

// Listener is the decision a host's listener asks for (docs/plugin-host/
// engineering.md §11): may the host hold Protocol/Port open for Unit to every
// client outside the platform? An empty Protocol is TCP; IPv6 names the address
// family of the listener's address.
type Listener struct {
	Unit     Unit
	Protocol string
	Port     int
	IPv6     bool
}

// Evaluator is the workload-network kind.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind names the kind.
func (Evaluator) Kind() policy.Kind { return policy.KindWorkloadNetwork }

// Validate refuses a spec that is not the §4 model: a missing selector, an
// unknown field, a rule without peers, a peer that is not exactly one of
// selector, identity and cidr, a malformed identity or prefix, a protocol
// other than TCP or UDP, or a port outside 1-65535 or a reversed range.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := parseSpec(raw)
	return err
}

// Evaluate decides a Flow: allowed when the document selects the unit and a
// rule of the flow's direction lists the peer and the port. A document that
// does not select the unit allows nothing (default deny; documents add up).
//
// It also decides a Listener: allowed when the document selects the unit and an
// ingress rule lists the port and every address of the listener's family. The
// listener admits any client, so a rule that names no port, or narrower
// clients, does not open it: it is never opened wider than the rule says.
func (Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	spec, err := parseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	if l, ok := input.(Listener); ok {
		return spec.evaluateListener(l), nil
	}
	flow, ok := input.(Flow)
	if !ok {
		return policy.Decision{}, fmt.Errorf("workload-network: input is %T, want workloadnetwork.Flow or workloadnetwork.Listener", input)
	}
	var rules []Rule
	switch flow.Direction {
	case Ingress:
		rules = spec.Ingress
	case Egress:
		rules = spec.Egress
	default:
		return policy.Decision{}, fmt.Errorf("workload-network: direction %q is neither ingress nor egress", flow.Direction)
	}
	if !spec.Selector.matches(flow.Unit) {
		return policy.Decision{Reason: "the document does not select the unit"}, nil
	}
	protocol := normalizeProtocol(flow.Protocol)
	for i, r := range rules {
		if !r.allowsPort(protocol, flow.Port) {
			continue
		}
		for _, p := range r.Peers {
			if p.matches(flow.Peer) {
				return policy.Decision{Allow: true, Reason: fmt.Sprintf("%s rule %d allows the peer on %s/%d", flow.Direction, i, protocol, flow.Port)}, nil
			}
		}
	}
	return policy.Decision{Reason: fmt.Sprintf("no %s rule allows the peer on %s/%d", flow.Direction, protocol, flow.Port)}, nil
}

func (s Spec) evaluateListener(l Listener) policy.Decision {
	if !s.Selector.matches(l.Unit) {
		return policy.Decision{Reason: "the document does not select the unit"}
	}
	protocol := normalizeProtocol(l.Protocol)
	reason := fmt.Sprintf("no ingress rule lists %s/%d", protocol, l.Port)
	for i, r := range s.Ingress {
		if !r.allowsPort(protocol, l.Port) {
			continue
		}
		if len(r.Ports) == 0 {
			reason = fmt.Sprintf("ingress rule %d names no port, and a listener opens a listed port only", i)
			continue
		}
		for _, p := range r.Peers {
			if p.everyAddress(l.IPv6) {
				return policy.Decision{Allow: true, Reason: fmt.Sprintf("ingress rule %d opens %s/%d", i, protocol, l.Port)}
			}
		}
		reason = fmt.Sprintf("ingress rule %d does not list every client address of %s/%d, and a listener admits any client", i, protocol, l.Port)
	}
	return policy.Decision{Reason: reason}
}

func parseSpec(raw json.RawMessage) (Spec, error) {
	var s Spec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Spec{}, err
	}
	if s.Selector == nil {
		return Spec{}, errors.New("selector required")
	}
	if err := s.Selector.validate("selector"); err != nil {
		return Spec{}, err
	}
	for dir, rules := range map[Direction][]Rule{Ingress: s.Ingress, Egress: s.Egress} {
		for i, r := range rules {
			if err := r.validate(fmt.Sprintf("%s[%d]", dir, i)); err != nil {
				return Spec{}, err
			}
		}
	}
	return s, nil
}

func (s *Selector) validate(at string) error {
	for k := range s.MatchLabels {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("%s: an empty label key", at)
		}
	}
	return nil
}

func (s *Selector) matches(u Unit) bool {
	if s.Namespace != "" && s.Namespace != u.Namespace {
		return false
	}
	for k, v := range s.MatchLabels {
		if got, ok := u.Labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

func (r Rule) validate(at string) error {
	if len(r.Peers) == 0 {
		return fmt.Errorf("%s: peers required (a non-empty list)", at)
	}
	for i, p := range r.Peers {
		if err := p.validate(fmt.Sprintf("%s.peers[%d]", at, i)); err != nil {
			return err
		}
	}
	for i, p := range r.Ports {
		if err := p.validate(fmt.Sprintf("%s.ports[%d]", at, i)); err != nil {
			return err
		}
	}
	return nil
}

func (r Rule) allowsPort(protocol string, port int) bool {
	if len(r.Ports) == 0 {
		return true
	}
	for _, p := range r.Ports {
		end := p.EndPort
		if end == 0 {
			end = p.Port
		}
		if normalizeProtocol(p.Protocol) == protocol && port >= p.Port && port <= end {
			return true
		}
	}
	return false
}

func (p Peer) validate(at string) error {
	set := 0
	if p.Selector != nil {
		set++
		if err := p.Selector.validate(at + ".selector"); err != nil {
			return err
		}
	}
	if p.Identity != "" {
		set++
		if !isServiceIdentity(p.Identity) {
			return fmt.Errorf("%s: identity %q is not spiffe://<tenant>/svc/<name>.<namespace>", at, p.Identity)
		}
	}
	if p.CIDR != "" {
		set++
		if _, err := netip.ParsePrefix(p.CIDR); err != nil {
			return fmt.Errorf("%s: cidr %q: %w", at, p.CIDR, err)
		}
	}
	if set != 1 {
		return fmt.Errorf("%s: exactly one of selector, identity and cidr", at)
	}
	return nil
}

func (p Peer) matches(u Unit) bool {
	switch {
	case p.Selector != nil:
		return p.Selector.matches(u)
	case p.Identity != "":
		return u.Identity == p.Identity
	default:
		prefix, err := netip.ParsePrefix(p.CIDR)
		return err == nil && u.Addr.IsValid() && prefix.Contains(u.Addr)
	}
}

func (p Port) validate(at string) error {
	switch normalizeProtocol(p.Protocol) {
	case "TCP", "UDP":
	default:
		return fmt.Errorf("%s: protocol %q is neither TCP nor UDP", at, p.Protocol)
	}
	if p.Port < 1 || p.Port > 65535 {
		return fmt.Errorf("%s: port %d outside 1-65535", at, p.Port)
	}
	if p.EndPort != 0 && (p.EndPort < p.Port || p.EndPort > 65535) {
		return fmt.Errorf("%s: endPort %d below port %d or above 65535", at, p.EndPort, p.Port)
	}
	return nil
}

func normalizeProtocol(p string) string {
	if p == "" {
		return "TCP"
	}
	return p
}

// isServiceIdentity reports whether id has the service identity form
// spiffe://<trust domain>/svc/<name>.<namespace>, one path segment after svc.
func isServiceIdentity(id string) bool {
	rest, ok := strings.CutPrefix(id, "spiffe://")
	if !ok {
		return false
	}
	domain, path, ok := strings.Cut(rest, "/svc/")
	if !ok || domain == "" || strings.Contains(domain, "/") {
		return false
	}
	name, namespace, ok := strings.Cut(path, ".")
	return ok && name != "" && namespace != "" && !strings.ContainsAny(path, "/")
}

// everyAddress reports whether the peer is the prefix that holds every address
// of the family: 0.0.0.0/0, or ::/0 for IPv6.
func (p Peer) everyAddress(ipv6 bool) bool {
	prefix, err := netip.ParsePrefix(p.CIDR)
	return err == nil && prefix.Bits() == 0 && prefix.Addr().Is6() == ipv6
}
