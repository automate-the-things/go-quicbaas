# Kubernetes build tag

> **Status: NORMATIVE** · Last verified: 2026-12-23
> The tag and its gate are on main. The CRI endpoint they gate is [planned](../kubernetes-cri/README.md).

## Scope

One shared build tag, `kubernetes`, gates every Kubernetes-specific part of go-quicbaas: the CRI endpoint and its adapters, once they are built. It is off by default; without it each gated entry point is a stub that returns a descriptive error. The unit model, key release, policy, image encryption and the SDN attachment are never behind it. Two options that serve a Kubernetes deployment link no `k8s.io` module and are in every build: the Kubernetes auth mode of `quicbaas secrets`, and `quicbaasd node --discovery kubernetes`.

## Acceptance

The CRI endpoint and every Kubernetes adapter compile only under the shared build tag `kubernetes`, off by default; without the tag a stub returns a descriptive error and no `k8s.io` module is linked; the unit model, key release, policy and image encryption are never behind the tag

## Implementation

- `pkg/kubernetes` is the gate. `kubernetes.Enabled` is `true` only in a build with the tag (`gate_on.go`, `//go:build kubernetes`) and `false` otherwise (`gate_off.go`, `//go:build !kubernetes`).
- `kubernetes.Require(component)` returns nil with the tag. Without it, it returns a `*kubernetes.NotBuiltError` that matches `kubernetes.ErrNotBuilt`. The error names the component and says how to build it in:
  `kubernetes: CRI endpoint is not compiled into this build: Kubernetes support is off by default; rebuild with -tags kubernetes (e.g. make build GO_BUILD_TAGS=kubernetes)`.
  An empty component name returns `kubernetes.ErrNoComponent` in both builds.
- A Kubernetes component puts its real code, and every `k8s.io` import, in files tagged `kubernetes` under `pkg/kubernetes/`. Its `!kubernetes` stub calls `Require`. The one component named so far is `kubernetes.ComponentCRI`, the planned CRI endpoint; no `k8s.io` import exists yet.
- Building it in: `make build GO_BUILD_TAGS=kubernetes`. `BUILD_TAGS`, the default set of every shipped binary, carries the tag only when `GO_BUILD_TAGS` adds it.

## Enforcement

- `pkg/kubernetes/tag_scope_test.go` walks every Go file in the repository. It fails if a file outside `pkg/kubernetes/` names the tag in a build constraint, negated or not. It also fails if a file outside `pkg/kubernetes/`, `cmd/` and the feature's integration suite imports the gate. So the unit model, key release, policy and image encryption cannot be put behind the tag.
- The unit gate compiles both sides. `TEST_EXTRA_TAGS` carries `kubernetes`, so the maximal pass builds the tagged side. The minimal pass is built from `BUILD_TAGS`, so it builds the stubs.
- `make integration-test-kubernetes-build-tag` (`test/integration/kubernetes_build_tag/`, no Docker) runs on the default `BUILD_TAGS` and checks four things:
  - `quicbaasd`, `quicbaas` and `quicbaas-git-sign` link no `k8s.io/` package.
  - The gate's stub is the side compiled by default.
  - A program that asks for the CRI endpoint gets the descriptive error (exit 3) without the tag, and the component with it.
  - The unit model (`pkg/fleet/unit`), the unit runtime (`internal/containerruntime`, `internal/inprocessruntime`), key release (`pkg/xkms`), policy (`pkg/policy`) and image (`pkg/ociregistry`) packages depend on the gate in neither build. The check fails if the listing does not include the root package of each of these packages, so a package that has moved cannot let it pass with nothing to inspect.
