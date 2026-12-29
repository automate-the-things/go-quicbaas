// Package mount is the service-policy engine's mount kind: a tenant's signed
// document that narrows the daemon's operator mount roots, evaluated over
// orchestration.MountPolicy.Authorize.
package mount

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/policy"
)

// Spec is a mount policy document's spec: the operator roots the tenant
// keeps. It can only narrow the daemon's AllowedRoots; a root the daemon
// does not list is never added. An empty list keeps no operator roots.
type Spec struct {
	AllowedRoots []string `json:"allowed_roots"`
}

// Request is the mount kind's input: the daemon's own mount policy and the
// mounts a spawn asks for on one request field.
type Request struct {
	Daemon   *orchestration.MountPolicy
	TenantID string
	Field    string
	Mounts   []container.ContainerMount
}

// Evaluator decides mount requests for the policy engine.
type Evaluator struct{}

var _ policy.Evaluator = Evaluator{}

// Kind is policy.KindMount.
func (Evaluator) Kind() policy.Kind { return policy.KindMount }

func parseSpec(raw json.RawMessage) (Spec, error) {
	// The key is required: an absent key would silently mean "no operator
	// roots", and a signed document says what it means.
	var s struct {
		AllowedRoots *[]string `json:"allowed_roots"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return Spec{}, err
	}
	if s.AllowedRoots == nil {
		return Spec{}, errors.New("allowed_roots required (an empty list keeps no operator roots)")
	}
	for _, r := range *s.AllowedRoots {
		if !filepath.IsAbs(r) {
			return Spec{}, fmt.Errorf("allowed root %q is not an absolute path", r)
		}
		if filepath.Clean(r) != r {
			return Spec{}, fmt.Errorf("allowed root %q is not clean (want %q)", r, filepath.Clean(r))
		}
	}
	return Spec{AllowedRoots: *s.AllowedRoots}, nil
}

// Validate accepts a spec whose allowed_roots key is present and whose every
// entry is an absolute, clean path.
func (Evaluator) Validate(raw json.RawMessage) error {
	_, err := parseSpec(raw)
	return err
}

// Evaluate authorizes the mounts under a copy of the daemon's policy whose
// AllowedRoots keeps only the daemon roots the document also lists. A
// refused mount is a deny with the violation's reason; a nil daemon policy
// denies every mount.
func (Evaluator) Evaluate(_ context.Context, raw json.RawMessage, input any) (policy.Decision, error) {
	spec, err := parseSpec(raw)
	if err != nil {
		return policy.Decision{}, err
	}
	req, ok := input.(Request)
	if !ok {
		return policy.Decision{}, fmt.Errorf("mount: input is %T, want mount.Request", input)
	}
	if req.Daemon == nil {
		// Without a daemon policy nothing is mountable, even an empty request.
		return policy.Decision{Reason: "mount: no mount policy is configured"}, nil
	}
	keep := make(map[string]struct{}, len(spec.AllowedRoots))
	for _, r := range spec.AllowedRoots {
		keep[r] = struct{}{}
	}
	narrowed := *req.Daemon
	narrowed.AllowedRoots = nil
	for _, r := range req.Daemon.AllowedRoots {
		if _, ok := keep[filepath.Clean(r)]; ok {
			narrowed.AllowedRoots = append(narrowed.AllowedRoots, r)
		}
	}
	err = narrowed.Authorize(req.TenantID, req.Field, req.Mounts)
	var v *orchestration.MountNotAllowedError
	switch {
	case errors.As(err, &v):
		return policy.Decision{Reason: v.Error()}, nil
	case err != nil:
		return policy.Decision{}, err
	}
	return policy.Decision{Allow: true, Reason: fmt.Sprintf("%d mount(s) authorized", len(req.Mounts))}, nil
}
