# Unit configuration

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-10
> Conflicts with this document are defects. Fix them here first.

## Scope

Configuration and secrets for unit containers. Parameters come from the parameter store and secrets from go-xkms key release, resolved at launch for one instance and delivered as environment variables or files; nothing is resolved before the instance's launch is measured.

## Acceptance

A manifest references parameters and secrets as environment variables or files; they are resolved at launch for that instance, secrets through go-xkms key release, and a change rolls the service when the manifest says so
