# Native descriptor

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

The go-quicbaas service manifest is the canonical deployment descriptor: signed, complete on its own, and the only form the service plane stores. It is written in Kubernetes' envelope (`apiVersion`, `kind`, `metadata`, `spec`) under its own API group, with Pod field names wherever the concept is the same; signature, provenance, launch policy, isolation class and key-release policy are typed fields. The schema is [engineering.md](engineering.md). This row is the stored desired state and its reconcile; go-trusted-platform owns the `platformctl apply`, `diff` and `--prune` commands. Kubernetes manifests are an input translated into it, never the stored form.

## Acceptance

A signed descriptor set (services, jobs, policies, volumes, exposure) is stored as the tenant's desired state in go-qrdb, converged by the platform's controllers, compared with the running state for a diff, and pruned of what the set no longer declares, with no Kubernetes code in the build; prune removes only objects of writer class `descriptor`

The descriptor is the `services` manifest: its envelope, fields, defaults and validation are the unit and native descriptor schema ([native-descriptor/engineering.md](../native-descriptor/engineering.md)), written in Kubernetes' envelope and field names where the concepts are the same; a Kubernetes manifest is an input translated into it, never the stored form

Seam: go-trusted-platform's `platformctl apply`, `diff` and `--prune` drive it (`descriptor-apply`)

The signature scheme of a descriptor is an identified parameter inside what is signed, negotiated per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); default envelope: DSSE

A kind is built-in or registered (`plugin-kinds`); a document of an unregistered kind is refused with a typed error naming the kind, and a registered kind is applied, diffed and pruned by the same code as a built-in one
