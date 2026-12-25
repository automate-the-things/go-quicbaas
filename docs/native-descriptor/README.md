# Native descriptor

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3533](../plans/3533.md).

## Scope

The go-quicbaas service manifest is to be the one deployment descriptor: signed, complete on its own, and the only form the service plane stores. It will be written in Kubernetes' envelope (`apiVersion`, `kind`, `metadata`, `spec`) under its own API group, with Pod field names wherever the concept is the same; signature, provenance, launch policy, isolation class and key-release policy are typed fields. The schema is [engineering.md](engineering.md). This feature is the stored desired state and its reconcile; the command that drives it is `quicbaas apply`, `diff`, `get`, `delete` and `apply --prune`, and go-trusted-platform's `platformctl` mounts the same command. Kubernetes manifests are an input translated into it by plugin `quicbaas.kube`, never the stored form.

## On main

- A service is deployed from the signed JSON `Manifest` of `pkg/serviceplane`, which has no `apiVersion`, `kind` or `metadata` envelope; [engineering.md](engineering.md#on-main) lists its fields.
- `pkg/writerclass` holds the four writer classes and refuses a write from another class.
- `pkg/descriptor` parses the envelope, checks the signature, and applies, diffs and prunes a descriptor set through a kind registry, with the desired state in go-qrdb. `sdk/go/descriptor` exports the envelope and the registry.
- No server code uses that package yet: no built-in kind is registered, no transport serves descriptors, and there is no `quicbaas apply`, `diff`, `get` or `delete`.

## Acceptance

This feature is done when all of the following hold.

A signed descriptor set (services, jobs, policies, volumes, exposure) is stored as the tenant's desired state in go-qrdb, converged by the platform's controllers, compared with the running state for a diff, and pruned of what the set no longer declares, with no Kubernetes code in the build; prune removes only objects of writer class `descriptor`

The descriptor is the `services` manifest: its envelope, fields, defaults and validation are the unit and native descriptor schema ([engineering.md](engineering.md)), written in Kubernetes' envelope and field names where the concepts are the same; a Kubernetes manifest is an input translated into it by plugin `quicbaas.kube`, never the stored form

The command is written once, here: `quicbaas apply`, `diff`, `get`, `delete` and `apply --prune`, built on `sdk/go` alone and exported from it

The exposure kind is enforced by the network under the node: the node agent's path (`unit-network`), or go-trusted-platform's `service-vip` and `service-ingress`

Seam: go-trusted-platform's `platformctl` mounts the same command and writes none of its own (`descriptor-apply`)

The signature scheme of a descriptor is an identified parameter inside what is signed, negotiated per the cryptographic agility contract (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)); default envelope: DSSE

A kind is built-in or registered (`plugin-kinds`); a document of an unregistered kind is refused with a typed error naming the kind, and a registered kind is applied, diffed and pruned by the same code as a built-in one
