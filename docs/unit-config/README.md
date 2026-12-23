# Unit configuration

> **Status: NORMATIVE** · Last verified: 2026-12-23
> Planned. Only the part under [On main](#on-main) exists. Plan: [3538](../plans/3538.md).

## Scope

Configuration and secrets for unit containers. Parameters come from the parameter store and secrets from go-xkms key release, resolved at launch for one instance and delivered as environment variables or files; nothing is resolved before the instance's launch is measured.

## On main

- The manifest of `pkg/serviceplane` carries `env` with a `value` or a `valueFrom` (`parameterRef` or `secretRef`), and volumes filled from a secret or from parameters, with `rollOnChange` on each reference. A wrong reference is refused with a `ConfigRefError`.
- The launcher refuses a manifest that uses any of them. Nothing resolves a reference or starts a rollout on a change.

## Acceptance

This feature is done when all of the following hold.

A manifest references parameters and secrets as environment variables or files; they are resolved at launch for that instance, secrets through go-xkms key release, and a change rolls the service when the manifest says so
