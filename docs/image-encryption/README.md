# Image encryption

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3542](../plans/3542.md).

## Scope

Encrypted images with pull inside the node agent's boundary. Layers use the ocicrypt encrypted-layer format (`+encrypted` layer media types, wrapped keys in layer annotations), which is a format of the ocicrypt library and not part of the OCI image specification; the ocicrypt key-provider protocol is the seam to go-xkms. Each layer key is wrapped by a tenant image key that never leaves go-xkms, and unwrapping is a key release against the node's evidence and the image's release policy. The signature and provenance cover the encrypted image's manifest and are verified before any key is requested. The registry stores encrypted layers as opaque blobs and never holds a layer key; on a confidential node the whole pull runs inside the guest.

## On main

- The registry (`pkg/ociregistry`) stores encrypted layers as opaque blobs and holds no layer key. Its `oci_registry.require_encrypted_layers` option, off by default, refuses a manifest that lists a layer whose media type does not end in `+encrypted`. The check reads media types only, not layer content or annotations.
- Nothing encrypts an image, wraps a layer key or decrypts a layer.

## Acceptance

This feature is done when all of the following hold.

An image is encrypted per layer in the ocicrypt encrypted-layer format (`+encrypted` layer media types, wrapped keys in layer annotations), with the ocicrypt key-provider protocol as the seam to go-xkms: each layer key is wrapped by a tenant image key that never leaves go-xkms

The node agent verifies the manifest's signature and provenance before it fetches a layer, obtains each layer key through go-xkms key release against the node's evidence, decrypts and checks every layer against the signed configuration in its own process, and unpacks onto encrypted storage; a node whose evidence does not match gets no key, and no plaintext layer and no layer key exist outside the node agent

Seams: go-xkms `image-key-wrap`; `oci-registry` stores the layers opaque and holds no key; go-trusted-platform `confidential-node` for the in-guest pull

The layer cipher and the key wrap are identified parameters carried with each layer and covered by the signed manifest, negotiated per the cryptographic agility contract (planned in [go-xkms](https://github.com/automate-the-things/go-xkms/blob/main/docs/README.md)); defaults: the format's default layer cipher and that contract's default key-release wrap
