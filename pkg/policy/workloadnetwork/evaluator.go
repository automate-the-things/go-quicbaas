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
// (docs/service-policy/engineering.md §4): a document selects units and lists
// the peers and ports they may exchange traffic with. go-quicbaas signs,
// stores, verifies and serves these documents; go-trusted-platform enforces
// them at the instance's port, so this kind validates and never decides.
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

// ErrNotEnforcedHere is Evaluate's answer: the kind is enforced on the wire
// by go-trusted-platform, not decided by go-quicbaas.
var ErrNotEnforcedHere = errors.New("workloadnetwork: workload-network documents are enforced by go-trusted-platform, not evaluated by go-quicbaas")

// Selector names units by label and, optionally, namespace (§3).
type Selector struct {
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
	Namespace   string            `json:"namespace,omitempty"`
}

// Peer is one end a rule allows: exactly one of Selector, Identity, CIDR.
type Peer struct {
	Selector *Selector `json:"selector,omitempty"`
	Identity string    `json:"identity,omitempty"`
	CIDR     string    `json:"cidr,omitempty"`
}

// Port is a port or a port range; Protocol defaults to TCP.
type Port struct {
	Protocol string `json:"protocol,omitempty"`
	Port     *int   `json:"port,omitempty"`
	EndPort  *int   `json:"endPort,omitempty"`
}

// Rule allows traffic with any listed peer on the listed ports (every port
// when none is listed).
type Rule struct {
	Peers []Peer `json:"peers"`
	Ports []Port `json:"ports,omitempty"`
}

// Spec is a workload-network document's spec.
type Spec struct {
	Selector *Selector `json:"selector"`
	Ingress  []Rule    `json:"ingress,omitempty"`
	Egress   []Rule    `json:"egress,omitempty"`
}

// Evaluator is the workload-network kind.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind names the kind.
func (Evaluator) Kind() policy.Kind { return policy.KindWorkloadNetwork }

// Parse decodes and validates a spec. A field the model does not define is
// refused, so a misspelled key is never silently ignored.
func Parse(raw json.RawMessage) (Spec, error) {
	var s Spec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Spec{}, err
	}
	if dec.More() {
		return Spec{}, errors.New("data after the spec")
	}
	if s.Selector == nil {
		return Spec{}, errors.New("selector required")
	}
	if err := checkSelector(*s.Selector); err != nil {
		return Spec{}, fmt.Errorf("selector: %w", err)
	}
	for dir, rules := range map[string][]Rule{"ingress": s.Ingress, "egress": s.Egress} {
		for i, r := range rules {
			if err := checkRule(r); err != nil {
				return Spec{}, fmt.Errorf("%s[%d]: %w", dir, i, err)
			}
		}
	}
	return s, nil
}

func checkSelector(s Selector) error {
	for k := range s.MatchLabels {
		if strings.TrimSpace(k) == "" {
			return errors.New("matchLabels key is empty")
		}
	}
	if s.Namespace != strings.TrimSpace(s.Namespace) {
		return fmt.Errorf("namespace %q has surrounding space", s.Namespace)
	}
	return nil
}

func checkRule(r Rule) error {
	if len(r.Peers) == 0 {
		return errors.New("peers required (a non-empty list)")
	}
	for i, p := range r.Peers {
		if err := checkPeer(p); err != nil {
			return fmt.Errorf("peers[%d]: %w", i, err)
		}
	}
	for i, p := range r.Ports {
		if err := checkPort(p); err != nil {
			return fmt.Errorf("ports[%d]: %w", i, err)
		}
	}
	return nil
}

func checkPeer(p Peer) error {
	set := 0
	if p.Selector != nil {
		set++
		if err := checkSelector(*p.Selector); err != nil {
			return fmt.Errorf("selector: %w", err)
		}
	}
	if p.Identity != "" {
		set++
		if err := checkIdentity(p.Identity); err != nil {
			return err
		}
	}
	if p.CIDR != "" {
		set++
		if _, err := netip.ParsePrefix(p.CIDR); err != nil {
			return fmt.Errorf("cidr %q: %w", p.CIDR, err)
		}
	}
	if set != 1 {
		return errors.New("exactly one of selector, identity and cidr is required")
	}
	return nil
}

// checkIdentity accepts a service identity spiffe://<tenant>/svc/<name>.<namespace>.
func checkIdentity(id string) error {
	rest, ok := strings.CutPrefix(id, "spiffe://")
	if !ok {
		return fmt.Errorf("identity %q is not a SPIFFE ID", id)
	}
	trust, path, ok := strings.Cut(rest, "/svc/")
	if !ok || trust == "" || strings.Contains(trust, "/") {
		return fmt.Errorf("identity %q is not spiffe://<tenant>/svc/<name>.<namespace>", id)
	}
	name, ns, ok := strings.Cut(path, ".")
	if !ok || name == "" || ns == "" || strings.ContainsAny(path, "/ ") {
		return fmt.Errorf("identity %q is not spiffe://<tenant>/svc/<name>.<namespace>", id)
	}
	return nil
}

func checkPort(p Port) error {
	switch p.Protocol {
	case "", "TCP", "UDP":
	default:
		return fmt.Errorf("protocol %q is not TCP or UDP", p.Protocol)
	}
	if p.Port == nil {
		return errors.New("port required")
	}
	if *p.Port < 1 || *p.Port > 65535 {
		return fmt.Errorf("port %d is outside 1-65535", *p.Port)
	}
	if p.EndPort != nil {
		if *p.EndPort < 1 || *p.EndPort > 65535 {
			return fmt.Errorf("endPort %d is outside 1-65535", *p.EndPort)
		}
		if *p.EndPort < *p.Port {
			return fmt.Errorf("endPort %d is below port %d", *p.EndPort, *p.Port)
		}
	}
	return nil
}

// Validate refuses a spec the policy model does not allow.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := Parse(raw)
	return err
}

// Evaluate answers ErrNotEnforcedHere: no go-quicbaas decision consults this
// kind; go-trusted-platform reads the verified documents and enforces them.
func (Evaluator) Evaluate(context.Context, json.RawMessage, any) (policy.Decision, error) {
	return policy.Decision{}, ErrNotEnforcedHere
}
