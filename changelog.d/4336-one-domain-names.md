### Changed

- **Policy documents carry the project's domain in their `apiVersion`
  (go-quicbaas#4336).** `iam.quicbaas.io/v1` becomes
  `iam.quicbaas.automatethethings.com/v1`, and `abac.quicbaas.io/v1`
  becomes `abac.quicbaas.automatethethings.com/v1`. Both new names are
  accepted and mean the same. A document submitted with any other name,
  the two old ones included, is refused over REST, gRPC, MCP, the embedded
  transport, the command line and in a batch import, with an
  invalid-argument error that states the names it may carry. A document
  without one is still given `iam.quicbaas.automatethethings.com/v1`.
  Change the `apiVersion` line of your policy files before you apply them
  again. Policies already stored are not affected: they are evaluated as
  before, whatever name they were stored under. An update over gRPC now
  stores the `apiVersion` and `kind` of the document it is sent, as REST
  does, so sending a policy's document corrects a record stored under an
  old name.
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
