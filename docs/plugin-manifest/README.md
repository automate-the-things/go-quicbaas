# Plugin manifest

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

A plugin is a signed package: a manifest, one or more service descriptors, the policy documents it needs and the schemas of the kinds it adds. A managed service and a plugin are one mechanism with one manifest; go-quicbaas's own services outside the core ship the same manifest under the first-party publisher. This row is the manifest, its validation and the package layout; the contract is [engineering.md](engineering.md).

## Acceptance

A package whose manifest fails the schema, names a host contract version the host does not serve, or declares a method, route or tool without a permission is refused at install with a typed error naming the field

The manifest, the package layout and the namespace rules are the plugin manifest contract ([plugin-manifest/engineering.md](../plugin-manifest/engineering.md)); a plugin's code runs only as units, out of process, and nothing is loaded into a daemon

The package is an OCI artifact in `oci-registry`, with its unit images by digest and its SBOM and provenance as referrers; a static set in the node package is the same manifest type (`static-units`)

The digest and signature scheme of a package are identified parameters carried in what is signed, per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); defaults: SHA-256 digests and a DSSE envelope

Depends on `services`, `native-descriptor` and `oci-registry`
