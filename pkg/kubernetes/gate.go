// Package kubernetes is the one gate for every Kubernetes-specific part of
// go-quicbaas: the CRI endpoint and every Kubernetes adapter (SPEC row
// kubernetes-build-tag, docs/kubernetes-build-tag/README.md).
//
// They compile only under the shared build tag `kubernetes`, which is off by
// default. A Kubernetes component's real code carries `//go:build kubernetes`
// and lives under pkg/kubernetes/; its `//go:build !kubernetes` stub calls
// Require, which in a build without the tag returns a *NotBuiltError naming
// the component and the tag that builds it, so no k8s.io module is linked
// into a default build.
//
// The unit model, key release, policy and image encryption are never behind
// the tag: no package outside pkg/kubernetes/ carries it, and none of them
// imports this package (tag_scope_test.go and the kubernetes-build-tag
// integration suite enforce both).
package kubernetes

import (
	"errors"
	"fmt"
)

// BuildTag is the shared build tag that compiles the Kubernetes components.
const BuildTag = "kubernetes"

// ComponentCRI names the CRI runtime and image service endpoint the node
// agent serves to a kubelet (SPEC row kubernetes-cri).
const ComponentCRI = "CRI endpoint"

// ErrNotBuilt is the sentinel every *NotBuiltError matches with errors.Is.
var ErrNotBuilt = errors.New("kubernetes: component not compiled into this build")

// ErrNoComponent refuses a Require call that names no component.
var ErrNoComponent = errors.New("kubernetes: Require called without a component name")

// NotBuiltError reports a Kubernetes component asked for in a build compiled
// without the `kubernetes` build tag.
type NotBuiltError struct {
	// Component is the component that was asked for, e.g. ComponentCRI.
	Component string
}

// Error names the component, why it is absent and how to build it in.
func (e *NotBuiltError) Error() string {
	return fmt.Sprintf("kubernetes: %s is not compiled into this build: Kubernetes support is off by default; rebuild with -tags %s (e.g. make build GO_BUILD_TAGS=%s)",
		e.Component, BuildTag, BuildTag)
}

// Is matches ErrNotBuilt.
func (e *NotBuiltError) Is(target error) bool {
	return target == ErrNotBuilt
}

// Require reports whether component is compiled into this build. It returns
// nil in a build with the `kubernetes` tag and a *NotBuiltError (matching
// ErrNotBuilt) without it. An empty component is refused in both builds.
func Require(component string) error {
	if component == "" {
		return ErrNoComponent
	}
	if !Enabled {
		return &NotBuiltError{Component: component}
	}
	return nil
}
