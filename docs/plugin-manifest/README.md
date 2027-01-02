# Plugin manifest

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the part under [On main](#on-main) exists. Plan: [3556](../plans/3556.md).

## Scope

A plugin is described by one manifest, `plugin.yaml`, whose schema go-qrdb owns. A sandboxed plugin is a signed package: the manifest, one or more service descriptors, the policy documents it needs, the schemas of the kinds it adds and its front end. A managed service and a plugin are one mechanism with one manifest. This feature is what go-quicbaas adds to the manifest, its validation at install and the package layout; the contract is [engineering.md](engineering.md).

## On main

- `pkg/systemunits` embeds a `plugin.yaml` and a unit template for each first-party unit. The server does not start them yet.
- `pkg/pluginns` can check a declared name against the plugin's id ([Plugin namespace](../plugin-namespace/README.md)). Nothing calls that check yet.
- `pkg/pluginset` holds the typed error for an in-process plugin whose build tag is off. No plugin returns it yet.
- There is no package format, no install and no signature check of a package.

## Acceptance

This feature is done when all of the following hold.

A package whose manifest fails the schema, names a contract version the host does not serve, or declares a method, route or tool without a permission is refused at install with a typed error naming the field

The manifest is `plugin.yaml`, a closed schema that go-qrdb `plugin-contract` owns; what go-quicbaas adds to it (tenancy, the egress list, secret handles, the front end, isolation classes), the package layout and the namespace rules are the plugin manifest contract ([engineering.md](engineering.md)). No field claims a publisher: the publisher is read from the signature

A plugin is one of two kinds. In process: our own Go code, compiled in from a distribution's lock file (`distribution-plugins`). Sandboxed: any publisher, any language, a signed package whose code runs only as units, out of process. Nothing is loaded into a running daemon in either kind

A sandboxed package is installed by address, a GitHub repository and version or an OCI reference: the host resolves the address to a digest, verifies it and copies it into the node's registry; a node never builds source

The package is an OCI artifact in `oci-registry`, with its unit images by digest, the descriptor set of its services, its front end bundle with a hash list, and its SBOM and provenance as referrers; a static set in the node package is the same manifest type (`static-units`)

The digest and signature scheme of a package are identified parameters carried in what is signed, per the cryptographic agility contract (planned in [go-xkms](https://github.com/jeremyhahn/go-xkms)); defaults: SHA-256 digests and a DSSE envelope

Seam (consumer row): go-qrdb `plugin-contract`

Depends on `services`, `native-descriptor` and `oci-registry`
