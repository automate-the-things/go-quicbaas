### Changed

- **Policy documents are named `iam.quicbaas.automatethethings.com/v1`
  (go-quicbaas#4336).** A policy document submitted with any other
  `apiVersion`, `iam.quicbaas.io/v1` and `abac.quicbaas.io/v1` included,
  is refused over REST, gRPC, MCP, the embedded transport and the command
  line with an invalid-argument error that states the name it needs. A
  document without one is still given it. Change the `apiVersion` line of
  your policy files before you apply them again. Policies already stored
  are not affected: they are evaluated as before, whatever name they were
  stored under.
- **Registry annotations are named `com.automatethethings.quicbaas.registry.*`
  (go-quicbaas#4336).** The registry signs manifests under these names and
  no longer writes or reads a signature under `org.letstrust.registry.*`.
  An image signed by an earlier version reads as not signed until it is
  pushed and signed again. A push drops a caller's signature annotations
  under both sets of names. An image an earlier registry stored encrypted
  is still refused.
- **Error and runbook links point to
  `docs.quicbaas.automatethethings.com` (go-quicbaas#4336).** This covers
  the `error_uri` of the IAM REST errors and the `runbook_url` of the
  Prometheus alerts.
