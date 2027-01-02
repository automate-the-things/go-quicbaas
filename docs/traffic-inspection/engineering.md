# Traffic inspection

> **Status: NORMATIVE** · Scope: go-quicbaas · Last verified: 2026-12-24
> Conflicts with this document are defects. Fix them here first.
> Planned. None of this is on main. Plan: [4020](../plans/4020.md).

How a tenant sees inside its own outbound TLS: the switch, the tenant's
inspection authority, what the inspecting point checks and records, the
detection engines, and the tools that build an allow list. Rows
`traffic-inspection`, `plugin-egress`, `plugin-secrets` and `unit-network`
cite it and do not restate it.

Planned: none of this page is built. The policy kind `inspection`, the extension
point `inspection-engine`, the record, the tools of §8 and the inspecting code
do not exist yet, and no outbound TLS is inspected. The page is the contract
they are to be built to; [plans/4020.md](../plans/4020.md) orders the work.

Related contracts: egress and secrets by handle
([plugin-host/engineering.md](../plugin-host/engineering.md) §10); the policy
model ([service-policy/engineering.md](../service-policy/engineering.md)); the
capability grant
([plugin-capabilities/engineering.md](../plugin-capabilities/engineering.md));
the unit runtime contract
([native-descriptor/engineering.md](../native-descriptor/engineering.md) §4.7);
the cryptographic agility contract (go-xkms `docs/crypto-agility/engineering.md`).

## 1. Two states

Every hop is encrypted in both.

| Hop | Inspection off (the default) | Inspection on |
|---|---|---|
| Workload to host | The workload's own TLS to the outside host. For a plugin it is carried inside the channel's mutual TLS 1.3 | The workload's TLS to the inspecting point, which answers with a minted certificate. For a plugin it is carried inside the channel's mutual TLS 1.3 |
| Host to outside host | The same session, end to end | The inspecting point's own TLS 1.3 session, the real certificate checked first |
| What the platform decides by | Host and port | Host, port, method and path |

Plaintext exists in one place: the memory of the inspecting code, while a
request passes. Nothing is stored but the record (§6), and the record holds
no body.

## 2. The switch

The switch is the tenant's consent: go-quicbaas ends a tenant's outbound TLS
for inspection only while that tenant's administrator consents (the project owner's decision (company ruling 2386)). The consent is a policy document of kind `inspection`
([policy model](../service-policy/engineering.md) §2), signed by the
tenant's key like every other.

| Field | Holds | Default |
|---|---|---|
| `selector` | The workloads it applies to: a plugin id, or a selector of the policy model | Every workload of the tenant |
| `destinations` | The hosts it applies to | Every approved host |
| `mode` | `on` or `off` | `off` when no document exists |
| `bypass` | Hosts never inspected | Empty |
| `engines` | The detection engines that see the traffic (§7), each with what happens when it fails: `refuse` or `pass` | None; `refuse` |
| `budgets` | Requests a minute and bytes a day, for each destination | None |

- Inspection is off by default. A tenant's administrator turns it on for
  the tenant, for a plugin or for a destination.
- Nobody else can. The operator's configuration has no setting that requires
  inspection, turns it on or keeps it on; a document of this kind exists in
  the tenant it is for and nowhere else, and its bypass list is the
  tenant's.
- A rule by method or path on a host (§5) in the tenant's own document or
  grant is the tenant's consent for that host and turns inspection on for it.
  In a document of the operator, or in a manifest the tenant has not granted,
  it turns nothing on.
- The tenant's administrators withdraw the consent at any time, for all or
  for a part, and it takes effect at once. A control-plane member tells every
  node agent on the node link. Open inspected connections of that tenant are
  closed, the inspection bundle is removed from its instances, and each
  inspecting point destroys its signing key, its signing certificate and the
  certificates it minted for that tenant (§3). From then on a connection is
  carried untouched. A host with a rule by method or path is refused until
  the rule goes, since the rule cannot be held without inspection. A node
  that reaches no member inspects nothing, because it cannot write the
  record (§6).
- A deployment may ask for the consent at sign-up. A sign-up plan can name
  inspection; the sign-up shows it before the plan is taken, and the tenant
  that takes the plan consents, in the name of its first administrator. That
  consent is a document like any other and is withdrawn like any other. A plan
  changed later gives no consent for a tenant that is there. What a provider
  does when a tenant withdraws is the provider's own act on the tenant's
  lifecycle.
- The consent is shown as a claim in the manifest of the tenant's services
  (`unit-manifest-claims`): inspection off, or on with the tenant's consent.
- Every change of the switch is in the tenant's own audit log with the
  administrator who made it and what it covers. It is a new
  generation for the tenant's instances, because their bundle changes (§3).
- A destination that pins a key of its own or asks the workload for a
  client certificate cannot be inspected. It goes on the bypass list or is
  refused.
- Never inspected, whatever is written: a name at or under a trusted domain
  of the deployment. Traffic to the platform's own names ends in the
  platform's proxies with genuine certificates.

## 3. The tenant's authority

The authority is go-xkms's (`inspection-authority`). go-quicbaas holds no
authority key and verifies no chain of its own.

- A tenant has at most one inspection authority, made when the tenant first
  turns inspection on, separate from its identity authority. Its key stays
  in go-xkms.
- An inspecting point's key is generated and held in go-xkms's key backend
  on the point's node, through `sdk/go`. It is never exported, lives as long
  as its signing certificate and is destroyed with it.
- The point obtains a signing certificate for that key through a
  control-plane member. The certificate lives one hour,
  signs server certificates only, and is issued only while the node's
  attestation is good. The member lists the host names that tenant approved
  for the workloads on that node, and they become the certificate's name
  constraints. Where the tenant's rules allow any host there is no finite
  list; the certificate then has no name constraint and the record says so.
- A certificate for a name is minted by go-xkms's certificate authority
  code, through `sdk/go`, signing with the point's key in the key backend.
  go-quicbaas generates no key, signs no certificate and holds no
  certificate issuer of its own.
- A minted certificate lives no longer than the signing certificate and is
  kept for its name until it expires.
- The key types, signatures and hashes of the signing certificate and of a
  minted certificate are identified parameters of go-xkms
  `inspection-authority`, negotiated per the cryptographic agility contract
  (go-xkms `docs/crypto-agility/engineering.md`). This page fixes none.
- The host delivers the tenant's inspection authority certificate to an
  instance as the inspection bundle of the unit runtime contract
  ([native-descriptor/engineering.md](../native-descriptor/engineering.md)
  §4.7): a file of its own beside the identity files, only for that
  tenant's instances and only while inspection is on for them. It holds no
  key and is never added to the trust bundle, which an instance uses to
  check the platform or another unit.
- An instance checks an inspected host's certificate against the
  inspection bundle. A host that is not inspected, one on the bypass list
  or outside the document's `destinations` (§2), presents its own
  certificate, and the instance checks it against the roots it already
  uses for outside hosts, exactly as with inspection off. The inspection
  bundle is added beside those roots and replaces none of them.
- When the tenant's inspection authority is destroyed (go-xkms
  `inspection-authority`), its key is destroyed with it: no signing
  certificate is issued under it again, and nothing new chains to it. A
  control-plane member tells every node agent on the node link
  (`node-link`). Each agent removes the inspection bundle from that
  tenant's instances at once, without waiting for a refresh, and each
  inspecting point destroys its signing key and certificate for that
  tenant and the certificates it minted. From then that tenant's inspected
  connections are refused, and the authority is no longer part of the unit
  runtime contract of its instances.
- Removing the file does not make a running instance forget a root it
  already read, which is why the points' certificates are destroyed in the
  same step: nothing is left that could present a certificate under the
  authority. A node the member cannot reach holds its signing certificate
  for no longer than that certificate lives, one hour, and cannot renew
  it.
- When an inspecting point cannot renew its signing certificate, inspected
  connections are refused. Nothing falls back to uninspected.

## 4. An inspected connection

1. The workload asks for a connection to an approved host, or opens one
   that the network under the node steers to an inspecting point.
2. The connection must open with a TLS handshake that names the approved
   host. Anything else to an inspected destination is refused.
3. The inspecting point resolves the name and checks the address as the
   egress path does ([extension host](../plugin-host/engineering.md) §10),
   opens TLS 1.3 to the outside host, and checks its certificate against
   go-xkms's roots and, where the manifest pins a key, against the pin. A
   failure refuses the connection; nothing is passed with a warning.
4. Only then does it answer the workload with a certificate minted for that
   name.
5. It reads each request, applies the rules (§5) and the budgets, hands it
   to the engines (§7), writes the record (§6) and sends it on.

QUIC to an inspected destination is refused, so a client uses TLS.

## 5. Rules by method and path

A `host` peer of a `workload-network` egress rule may carry an `http` block
([policy model](../service-policy/engineering.md) §4): the methods and the
path prefixes allowed.

- A path is normalised once before it is matched. A request whose path does
  not normalise cleanly is refused.
- HTTP/1.1 and HTTP/2 are read. After a WebSocket upgrade the stream is
  carried as bytes.
- A manifest's `egress` entry may carry the same block as the publisher's
  request; a tenant's grant narrows it and never widens it.
- A request with a secret's handle is made by a control-plane member
  ([extension host](../plugin-host/engineering.md) §10). The member applies
  the same rules, budgets and record; nothing is minted, because the member
  is the TLS client. The member hands such a request to the tenant's
  detection engines as well (§7), with the secret redacted at the place
  the member put it; an engine never receives the value. Of the response
  to such a request an engine receives what §7 states.

## 6. The record and the budgets

| State | One record for | Holds |
|---|---|---|
| Inspection on | Each request | The time, the plugin or unit, the tenant, the host, the method, the path without its query, the status, the sizes |
| Inspection off | Each connection | The time, the plugin or unit, the tenant, the host, the port, the bytes, the duration |

- No record holds a body or a query.
- A record is an entry in the tenant's audit log (`audit-logging`). It is
  kept for the audit log's retention and counts in the tenant's usage.
  Those who may read that log in the tenant read it, and nobody on the
  system side does.
- The operator sees counts: for each tenant the number of inspected
  connections, of requests and of refusals. A count names no host, method,
  path or workload.
- An inspected connection whose record cannot be written is refused.
  Nothing passes unrecorded.
- A budget is requests a minute and bytes a day for a destination and a
  tenant. Over budget is refused and recorded.

## 7. Detection engines

An engine is a provider of the extension point `inspection-engine`
([extension host](../plugin-host/engineering.md) §2), consumed at `node`
and, for a request with a secret's handle, at `cluster` by the
control-plane member that sends it.

- An engine is a plugin of a verified publisher. Only the tenant can grant
  it, because it sees the tenant's plaintext.
- It receives each request and response as they pass and returns a verdict:
  allow or refuse. It changes nothing.
- If it fails or does not answer in time, the traffic is refused, unless
  the tenant's document says `pass` for that engine.
- An engine sees what an inspecting point on a node reads, and each request
  with a secret's handle that a control-plane member sends (§5). The
  verdict and the failure mode are the same as on a node.
- The member redacts by place and never by a search for the value. It put
  the secret into the request itself, at the place the manifest declares
  (a named header after a fixed prefix, basic authentication, or a field
  of the body), so it builds the engine's copy with a marker of fixed form
  at that place before any encoding is applied. The basic credential is
  the marker and not an encoding of user and secret; a form field or a
  JSON field holds the marker; a body the member compresses is compressed
  after the marker is set.
- The engine's copy is a message of its own and not the bytes that are
  sent. Its `Content-Length`, the length of its `Authorization` value and
  its framing are those of the copy with the marker. The engine learns
  neither the value, an encoding of it, its length nor a digest of it.
- The response to a request with a secret's handle can carry a credential
  made with the secret, such as the token a login returns. The secret's
  entry in the manifest names, in its field `redact`, the parts of the
  response that are redacted, in the body and in the headers
  ([plugin manifest](../plugin-manifest/engineering.md) §3). The member
  redacts them by place, with the same marker, lengths and framing as in
  the request, and hands the engine that copy. Where the entry names none,
  an engine receives the status only: no headers and no body. Headers and
  body stand alone: a half for which `redact` names nothing is not handed
  over. Where a named part cannot be located, or the member cannot read
  the response in the declared form, an engine receives the status only.
  The plugin
  that sent the request receives the response as the
  [extension host](../plugin-host/engineering.md) §10 states.
- Version 1 ships the point and no engine of ours.

## 8. Building an allow list

| Tool | For whom | What it does |
|---|---|---|
| The refused list | A tenant's administrator | A live feed of refused requests for each plugin and tenant: the host and port, and with inspection on the method and path; how often, first and last seen |
| Allow | A tenant's administrator | For one entry: proposes the narrowest rule that would have allowed it, shows it, and on confirmation writes it as a signed change to the tenant's grant |
| Learning, publisher | A plugin's developer | In the test host, `quicbaas plugin run --learn` records every destination the plugin reaches and writes the manifest's `egress` list for review |
| Learning, tenant | A tenant's administrator | For a stated time, one hour by default and 24 at most, what the tenant's own rules would refuse is permitted and recorded. At the end rules are proposed; nothing applies until the administrator approves. Starting and ending it is audited |

- None of them goes beyond the plugin's signed manifest and the operator's
  ceiling ([capability grant](../plugin-capabilities/engineering.md) §7). A
  request outside the manifest is in the list, flagged, and cannot be
  allowed: the publisher ships a version that asks for it.
- The always-refused addresses, the operator's deny list and the rule for
  private addresses hold during learning.
- An entry shows a host's registered domain and its plain form. Entries are
  grouped, so one request is not buried under many.
- The same tools serve a tenant's own units and their `workload-network`
  documents.

## 9. Where it runs

| Workload | Its way out | Inspected by |
|---|---|---|
| A plugin instance | The host's egress path | The host on its node |
| A unit on a node with no network attacher: any container, and the sandbox of an agent session | The same egress path (`unit-network`). The unit dials as usual; the host answers names inside it and carries the connection | The host on its node |
| A request with a secret's handle | A control-plane member | That member (§5), which also hands it to the tenant's engines with the secret redacted at its place, and of the response what §7 states |
| A workload with a network interface of its own | The network under the node | A gateway of the layer that supplies that network, with this same package |

- The inspection code is one package, pure Go, linked by the host's egress
  path and exported through `sdk/go` so that a layer above links the same
  code. There is no second implementation. It holds no cryptographic code
  of its own: keys and signing are go-xkms's (§3).
- A plugin, a container and an agent session's sandbox take the same path, the same documents, the same record and the same tools of §8. What differs is only how the connection reaches the host: a plugin asks on its channel, any other unit dials.
- A connection is inspected once, by the point that knows whose it is.
- A connection that is not inspected never reaches the package. Address and
  port rules and steering stay where they are.
- Inspection runs where the instance's memory can already be read: the
  host on the node for a container, inside the guest for a virtual machine.
  For a tenant on confidential nodes it runs on the tenant's own nodes.

## 10. Other rules

- Outbound traffic stops for an instance whose evidence stops being good.
  For a node whose attestation fails, its signing certificate is not
  renewed and its link is dropped at once.
- The operator's admission policy may carry a deny list of hosts, in the
  `egress` field of the `plugin-admission` policy kind
  ([capability grant](../plugin-capabilities/engineering.md) §7). It wins
  over every allow. It is not a `workload-network` document: those still
  only add up, and none of them lifts a denied host.
- For a workload that is not a plugin package, the ceiling and the deny list
  are the operator's configuration
  ([policy model](../service-policy/engineering.md) §5), which a tenant's
  documents only tighten. Neither turns inspection on.
- An agent session's allow list starts with the host of its model
  provider, written into the session's unit template by the orchestrator
  from the provider account; the tenant's `workload-network` documents add
  the rest.
- Where the network under the node provides one, outbound traffic leaves
  from a fixed source address.

## 11. Level and figures

At version 1 of the platform the `inspection` policy kind, the `http` block,
the record, the extension point `inspection-engine` and the verbs of §8 are
at level `stable` (SPEC row `public-surface-stability`).

The row's acceptance records, measured on the reference hardware: new
inspected connections a second, requests a second on open connections and
bulk transfer, each for one core, and the delay added to a request.
