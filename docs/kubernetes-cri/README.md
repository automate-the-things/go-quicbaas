# Kubernetes CRI

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3543](../plans/3543.md).

## Scope

The Kubernetes Container Runtime Interface served by the node agent, so an unmodified upstream kubelet starts every container as a unit container under the tenant's signed launch policy. Sandboxes attach to the SDN directly; there is no CNI plugin and no kube-proxy. The streaming server for exec, attach and port-forward is part of the endpoint, as are the image service and the stats calls the kubelet's summary API reads. Built only under the `kubernetes` build tag. This feature makes no Kubernetes conformance claim: a conformance run applies only to a full cluster of kubelet nodes, and its result is go-trusted-platform's `kubernetes-conformance`.

## On main

- Only the build tag that will hold it: `kubernetes.ComponentCRI` in `pkg/kubernetes`, described in [Kubernetes build tag](../kubernetes-build-tag/README.md). No CRI service exists, with the tag or without it.

## Acceptance

This feature is done when all of the following hold.

The node agent serves the Kubernetes CRI `runtime.v1` runtime service and image service over its runtime: pod sandboxes attached to the SDN, the runtime handler of a RuntimeClass selecting the isolation class, each container a measured launch under launch policy, the staged pull of `container-runtime` and `image-encryption` as the only image pull, container and sandbox stats, log reopen, and a streaming server for exec, attach and port-forward gated by policy; checkpoint and restore calls answer `Unimplemented`

An unmodified upstream kubelet reaches it through `containerRuntimeEndpoint`; acceptance is the upstream CRI validation suite (`critest`) passing against the runtime and image endpoints, then the node end-to-end conformance focus

Served for the three newest upstream minors, none older than 1.36
