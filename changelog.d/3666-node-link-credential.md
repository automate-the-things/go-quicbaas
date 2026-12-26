### Changed

- The control plane no longer dials a fleet node's runtime link with its
  listener certificate. Each member dials with a dedicated node-link client
  credential its platform CA issues to it, for client authentication only,
  carrying a control-plane extension that no certificate signing request can
  carry; a fleet node accepts only a caller presenting that credential, so an
  agent, session or other node certificate from the same CA is refused
  whatever names it carries (#3666).
- Fleet node certificates are issued under a dedicated fleet-node profile,
  which the control plane registers on its CA, signing for client and server
  authentication: the node presents the same certificate when it enrols and
  when the control plane dials it. A hostname another party holds is left out
  of the certificate instead of refusing the deploy (#3666).
- The control plane pins the key a node enrolled with: a node whose
  certificate names its registered identity but carries another key is
  refused before any call, and a node whose certificate names another
  identity is refused with a `*RemoteBackendNodeIdentityError` (#3666).
- `quicbaas fleet deploy` writes the CA of every control-plane member into
  the node's `server-ca.crt`, next to the issuing CA's chain, so any member
  of a cluster can dial the node (#3666).
- A fleet node enrolled before this change holds a certificate without the
  server extended key usage, or a registration without an enrolled key, and
  is refused on the node link. Enrol each existing node again, or deploy it
  again with `quicbaas fleet deploy`, to receive a certificate and
  registration the control plane dials (#3666).
- `quicbaas fleet deploy` checks the issued node certificate before it
  installs anything: a certificate without the client or server
  authentication extended key usage, or that does not name the node's
  identity as the node link verifies it, stops the deploy with `FleetNodeCertCheckError` naming what is
  missing, and nothing is written to the node (#3666).
- Enrolment refuses a node whose certificate names the control plane or a
  name another registered node of the tenant holds, with
  `409 agent_name_conflict`; the same node enrolling again is accepted
  (#3666).
- Enrolment reserves the node's certificate names before it creates any
  application, grant, client or certificate identity, so a refused enrolment
  writes none of them (#3666).
- The fleet registry reserves each certificate name with one guarded create
  owned by the node ID: of two nodes registering the same name at once, one
  is refused with `ErrFleetNodeNameTaken`; the owner registering again keeps
  the name, and removing the node releases it (#3666).
- Registration metadata keys starting `cert_` come only from the node's
  certificate; a request body that supplies them has them dropped (#3666).
- A spawn placed on a fleet node whose node-link TLS, credential or backend
  cannot be built fails with `*RemoteNodeUnusableError`
  (`ErrRemoteNodeUnusable`) and never runs on a local backend (#3666).
- The control plane files a node's backend under the binding it was built
  for, reading both under one lock; a backend built before the node's binding
  changed is discarded and built again (#3666).
- The control plane reuses its node-link client credential only while the CA
  that issued it is still its CA; after a CA change the next dial uses a
  credential from the new CA (#3666).
- A fleet node gives its workers the MCP client certificate and key named by
  `--mcp-cert` and `--mcp-key` (`mcp_cert_file`, `mcp_key_file`), which must
  be a client-authentication-only pair with a key other than the node's, and
  MCP session certificates carry client authentication as their only
  extended key usage (#3666).
- A node registered again through heartbeat recovery records the same
  certificate metadata as enrolment, so the control plane reaches it by its
  enrolled key (#3666).
- A fleet node reuses its cached enrolment credentials only while its node
  certificate carries the key they were enrolled with, and enrols again after
  a new key is installed (#3666).
- Certificates signed for a request on an ordinary profile never carry the
  control plane's node-link marker, also when the request asks for it
  (#3666).

- The CA refuses to sign a certificate under the fleet-node profile that
  carries a name on the control plane's own certificate, whichever caller
  asks for it (#3666).
- Enrolment is refused before anything is written when the node's
  certificate names can not be checked (#3666).
- A failed enrolment releases the certificate names it reserved (#3666).
- The control plane issues its node-link client credential and adopts a new
  CA under one lock (#3666).
- The key a node enrolled with is recorded from the certificate the node
  presented to the enrolment endpoint (#3666).
- The node-link tests check that a node link receives a foreign CA's
  certificate and refuses it for its issuer (#3666).
- A certificate issued under the fleet-node profile carries no wildcard
  name (#3666).
- Each read of the control plane's client-CA state takes one snapshot under
  its lock (#3666).
- A fleet node registration keeps no `cert_` metadata key from the caller's
  request (#3666).
- A registration that fails after reserving names releases them within a
  bounded time, also when its request was cancelled; a stored record the
  reservation scan cannot read refuses the registration (#3666).
- Deploy, enrolment and heartbeat recovery check a fleet node certificate with
  one shared check, whose refusal says "redeploy the node" (#3666).
- A fleet node verifies a runtime caller's client certificate against the
  member CA bundle named by `--member-ca` (`member_ca_file`) alone, which
  `quicbaas fleet deploy` writes to `member-ca.crt`; a node started without
  that bundle refuses to start (#3666).
- The server no longer exports a method to dial a fleet node; the control
  plane dials nodes only through its remote backend resolver (#3666).
- A fleet node certificate request no longer exports the field that limits
  the certificate to client authentication; only the server's own MCP
  certificate issuance sets it (#3666).
- The ceremony CA adapter and the cluster client-CA configuration read the
  platform CA and the member CA bundles from the same locked snapshot as the
  node link (#3666).
- Enrolment is refused, with nothing stored, when a stored fleet node record
  of the tenant has no tenant field or a tenant field that differs from the
  tenant of its key (#3666).
- BREAKING: nodes deployed by an earlier alpha build have no `--member-ca`
  bundle and must be redeployed with `quicbaas fleet deploy` (#3666).

### Removed

- The fleet node setting `control_plane_names` is removed: the node accepts
  the node-link credential of any member whose CA its `member-ca.crt` holds,
  not a caller by name. Remove the setting from fleet node configuration
  (#3666).
