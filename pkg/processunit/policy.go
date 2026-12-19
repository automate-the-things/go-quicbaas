package processunit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// policyDigestDomain separates the process policy digest from every other
// digest the node records.
const policyDigestDomain = "quicbaas-process-policy/v1"

// Policy is a process unit's signed policy: the only source of its
// capabilities, seccomp profile, uid and gid, and the ceiling of its
// resources.
type Policy struct {
	Capabilities         []string  `json:"capabilities"`
	SeccompProfileDigest string    `json:"seccomp_profile_digest"`
	RunAsUser            int64     `json:"run_as_user"`
	RunAsGroup           int64     `json:"run_as_group"`
	Limits               Resources `json:"limits"`
	Network              bool      `json:"network"`
}

// policyResources is Resources with the policy's snake_case JSON names.
type policyResources struct {
	CPUMillis   int64 `json:"cpu_millis"`
	MemoryBytes int64 `json:"memory_bytes"`
	Pids        int64 `json:"pids"`
}

type policyWire struct {
	Capabilities         []string        `json:"capabilities"`
	SeccompProfileDigest string          `json:"seccomp_profile_digest"`
	RunAsUser            int64           `json:"run_as_user"`
	RunAsGroup           int64           `json:"run_as_group"`
	Limits               policyResources `json:"limits"`
	Network              bool            `json:"network"`
}

func (p Policy) wire() policyWire {
	return policyWire{
		Capabilities:         p.Capabilities,
		SeccompProfileDigest: p.SeccompProfileDigest,
		RunAsUser:            p.RunAsUser,
		RunAsGroup:           p.RunAsGroup,
		Limits:               policyResources(p.Limits),
		Network:              p.Network,
	}
}

// MarshalJSON writes the policy with snake_case field names.
func (p Policy) MarshalJSON() ([]byte, error) {
	return json.Marshal(p.wire())
}

// UnmarshalJSON reads the snake_case policy and refuses unknown fields.
func (p *Policy) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var w policyWire
	if err := dec.Decode(&w); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("trailing data after policy")
	}
	*p = Policy{
		Capabilities:         w.Capabilities,
		SeccompProfileDigest: w.SeccompProfileDigest,
		RunAsUser:            w.RunAsUser,
		RunAsGroup:           w.RunAsGroup,
		Limits:               Resources(w.Limits),
		Network:              w.Network,
	}
	return nil
}

// Validate checks the policy's own rules.
func (p Policy) Validate() error {
	seen := make(map[string]bool, len(p.Capabilities))
	for _, c := range p.Capabilities {
		name, err := normalizeCapability(c)
		if err != nil {
			return fieldErr("policy.capabilities", "%v", err)
		}
		if seen[name] {
			return fieldErr("policy.capabilities", "duplicate capability %s", name)
		}
		seen[name] = true
	}
	if p.SeccompProfileDigest == "" {
		return fieldErr("policy.seccomp_profile_digest", "is required")
	}
	if err := ValidateDigest(p.SeccompProfileDigest); err != nil {
		return fieldErr("policy.seccomp_profile_digest", "%v", err)
	}
	if p.RunAsUser < 0 {
		return fieldErr("policy.run_as_user", "must not be negative")
	}
	if p.RunAsGroup < 0 {
		return fieldErr("policy.run_as_group", "must not be negative")
	}
	if p.Limits.CPUMillis <= 0 {
		return fieldErr("policy.limits.cpu_millis", "must be above zero")
	}
	if p.Limits.MemoryBytes <= 0 {
		return fieldErr("policy.limits.memory_bytes", "must be above zero")
	}
	if p.Limits.Pids <= 0 {
		return fieldErr("policy.limits.pids", "must be above zero")
	}
	return nil
}

// normalizedCapabilities returns the policy's capabilities normalized and
// sorted; a malformed name is kept as written so the digest still covers it.
func (p Policy) normalizedCapabilities() []string {
	caps := make([]string, 0, len(p.Capabilities))
	for _, c := range p.Capabilities {
		if name, err := normalizeCapability(c); err == nil {
			caps = append(caps, name)
		} else {
			caps = append(caps, c)
		}
	}
	sort.Strings(caps)
	return caps
}

// Digest is the policy hash of the launch measurement: sha256 over the
// domain string, NUL and the canonical JSON with capabilities sorted.
func (p Policy) Digest() string {
	w := p.wire()
	w.Capabilities = p.normalizedCapabilities()
	data, err := json.Marshal(w)
	if err != nil {
		// A struct of strings, integers and a bool always marshals.
		panic(fmt.Sprintf("processunit: marshal policy: %v", err))
	}
	h := sha256.New()
	h.Write([]byte(policyDigestDomain))
	h.Write([]byte{0})
	h.Write(data)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// SignedPolicy is a policy's JSON with its detached signature and the
// signer chain, PEM, leaf first.
type SignedPolicy struct {
	Payload            []byte
	Signature          []byte
	SignerChainPEM     [][]byte
	SignatureAlgorithm string
}

// PolicyVerifier checks a signed policy's signature against the trust the
// node holds. It is the seam a key-management backed verifier fills.
type PolicyVerifier interface {
	VerifyPolicySignature(ctx context.Context, sp *SignedPolicy) error
}

// VerifyPolicy returns the decoded policy only after v verified its
// signature and the policy passed its own rules.
func VerifyPolicy(ctx context.Context, v PolicyVerifier, sp *SignedPolicy) (Policy, error) {
	if v == nil {
		return Policy{}, fmt.Errorf("%w: no policy verifier", ErrPolicyUnverified)
	}
	if sp == nil {
		return Policy{}, fmt.Errorf("%w: no signed policy", ErrPolicyUnverified)
	}
	if len(sp.Signature) == 0 {
		return Policy{}, fmt.Errorf("%w: empty signature", ErrPolicyUnverified)
	}
	if len(sp.SignerChainPEM) == 0 {
		return Policy{}, fmt.Errorf("%w: empty signer chain", ErrPolicyUnverified)
	}
	if err := v.VerifyPolicySignature(ctx, sp); err != nil {
		return Policy{}, fmt.Errorf("%w: %v", ErrPolicyUnverified, err)
	}
	var p Policy
	if err := json.Unmarshal(sp.Payload, &p); err != nil {
		return Policy{}, fieldErr("policy", "decode: %v", err)
	}
	if err := p.Validate(); err != nil {
		return Policy{}, err
	}
	return p, nil
}
