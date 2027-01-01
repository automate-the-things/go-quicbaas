### Fixed

- **A policy read over REST carries the stored policy document
  (go-quicbaas#4262).** The REST policy get and list answers gain
  `spec_yaml`, the complete stored policy that gRPC and the embedded
  transport already return, base64-encoded as the create and update bodies
  take it. The create and update answers, which are the policy read back,
  carry it too. The Go SDK hands it on as `Policy.SpecYAML`, so a REST client can
  read a policy with its `when` and `unless` conditions, edit the document
  and store it again. No other field of the answers changes, and the MCP
  policy tools answer as before.
