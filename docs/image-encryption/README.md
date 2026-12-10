# Image encryption

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Encrypted images with pull inside the node agent's boundary. Layers use the ocicrypt encrypted-layer format (`+encrypted` layer media types, wrapped keys in layer annotations), which is a format of the ocicrypt library and not part of the OCI image specification; the ocicrypt key-provider protocol is the seam to go-xkms. Each layer key is wrapped by a tenant image key that never leaves go-xkms, and unwrapping is a key release against the node's evidence and the image's release policy. The signature and provenance cover the encrypted image's manifest and are verified before any key is requested. The registry stores encrypted layers as opaque blobs and never holds a layer key; on a confidential node the whole pull runs inside the guest.

## Acceptance

An image is encrypted per layer in the ocicrypt encrypted-layer format (`+encrypted` layer media types, wrapped keys in layer annotations), with the ocicrypt key-provider protocol as the seam to go-xkms: each layer key is wrapped by a tenant image key that never leaves go-xkms

The node agent verifies the manifest's signature and provenance before it fetches a layer, obtains each layer key through go-xkms key release against the node's evidence, decrypts and checks every layer against the signed configuration in its own process, and unpacks onto encrypted storage; a node whose evidence does not match gets no key, and no plaintext layer and no layer key exist outside the node agent

Seams: go-xkms `image-key-wrap`; `oci-registry` stores the layers opaque and holds no key; go-trusted-platform `confidential-node` for the in-guest pull

The layer cipher and the key wrap are identified parameters carried with each layer and covered by the signed manifest, negotiated per the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`); defaults: the format's default layer cipher and that contract's default key-release wrap
