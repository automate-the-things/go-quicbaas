// Package cri serves the Kubernetes CRI runtime.v1 runtime service and image
// service over the fleet node agent's own container runtime (SPEC row
// kubernetes-cri, docs/kubernetes-cri/README.md), so an unmodified upstream
// kubelet reaches it through containerRuntimeEndpoint.
//
// The server, and every k8s.io import, compiles only under the shared
// `kubernetes` build tag, on linux with cgo. Without the tag NewServer is a stub
// that returns kubernetes.ErrNotBuilt.
package cri
