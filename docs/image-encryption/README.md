# Image encryption

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Encrypted images with pull inside the node agent's boundary. Layers use the OCI encrypted-layer format; each layer key is wrapped by a tenant image key that never leaves go-xkms, and unwrapping is a key release against the node's evidence and the image's release policy. The signature and provenance cover the encrypted image's manifest and are verified before any key is requested. The registry stores encrypted layers as opaque blobs and never holds a layer key; on a confidential node the whole pull runs inside the guest.

## Acceptance

An image is encrypted per layer in the OCI encrypted-layer format, each layer key wrapped by a tenant image key in go-xkms; the node agent verifies signature and provenance, obtains each layer key through go-xkms key release against the node's evidence, decrypts and checks every layer against the signed configuration in its own process, and unpacks onto encrypted storage; a node whose evidence does not match gets no key and no plaintext layer exists outside the node agent; a tenant setting refuses a push of unencrypted layers

Seams: go-xkms `image-key-wrap`; go-trusted-platform `confidential-node` for the in-guest pull
