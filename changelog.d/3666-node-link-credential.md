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
  authentication extended key usage, or whose common name is not the node's
  identity, stops the deploy with `FleetNodeCertCheckError` naming what is
  missing, and nothing is written to the node (#3666).
- Enrolment refuses a node whose certificate names the control plane or a
  name another registered node of the tenant holds, with
  `409 agent_name_conflict`; the same node enrolling again is accepted
  (#3666).

### Removed

- The fleet node setting `control_plane_names` is removed: the node accepts
  the node-link credential of any member whose CA its `server-ca.crt` holds,
  not a caller by name. Remove the setting from fleet node configuration
  (#3666).
