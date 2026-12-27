# Unit configuration

> **Status: NORMATIVE** · Last verified: 2026-12-27
> Planned. Only the part under [On main](#on-main) exists. Plan: [3538](../plans/3538.md).

## Scope

Configuration and secrets for unit containers. Parameters come from the parameter store and secrets from go-xkms key release, resolved at launch for one instance and delivered as environment variables or files; nothing is resolved before the instance's launch is measured.

## On main

- The manifest of `pkg/serviceplane` carries `env` with a `value` or a `valueFrom` (`parameterRef` or `secretRef`), and volumes filled from a secret or from parameters, with `rollOnChange` on each reference. A wrong reference is refused with a `ConfigRefError`.
- The launcher delivers a literal `value` as an environment variable.
- On a node with measured launch, the launcher resolves parameter references for a unit of exactly one container, after the launch is measured and before the container starts. It delivers them as environment variables, or as read-only files each named by the last segment of its path. The service's role must be allowed to read the parameter; a reference that does not resolve fails the launch. Without measured launch, or with more than one container, the manifest is refused.
- The launcher refuses every secret reference.
- When a parameter marked `rollOnChange` changes, the leading node rolls the service's current release again. This covers only a service rolled out as a signed release; one that was only deployed keeps the values it started with.

## Acceptance

This feature is done when all of the following hold.

A manifest references parameters and secrets as environment variables or files; they are resolved at launch for that instance, secrets through go-xkms key release, and a change rolls the service when the manifest says so
