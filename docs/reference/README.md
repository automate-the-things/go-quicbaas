# Reference standards

> **Status: REFERENCE** · Last verified: 2026-12-25

go-quicbaas implements an industry standard wherever one exists and designs nothing in its place. This directory holds copies of the standards that the code in this repository implements. The copy is the text the code is written to. A draft is adopted at one pinned revision, and `ROADMAP.md` Dependencies carries a standards-watch line for it. A new revision, or the final RFC, opens an issue that updates both the copy and the code.

Not listed here:

- standards that a library implements for us, such as JOSE/JWT (go-jose, golang-jwt), WebSocket (coder/websocket), QUIC and HTTP/3 (quic-go), SSH (x/crypto/ssh) and WebAuthn (go-webauthn);
- standards owned by go-xkms or go-qrdb and re-exported through `sdk/go`: ACME, DANE, X.509 and the CA, FIDO2, SPIFFE, key wrap and RATS. Their copies live in the owning repository;
- standards the code only cites.

The set is not complete. Among the standards implemented here without a copy are the OCI Distribution Specification (`pkg/ociregistry/distribution`) and RFC 9207, the `iss` parameter in authorization responses (`pkg/iam`, `oidc.go`).

Each copy is the published text as fetched, with two exceptions: line 757 of `mqtt-v5.0-os.html`, a CSS font declaration, carries a `lab-string-ok` comment so that the `pkg/labstrings` publication gate accepts the font name; and in `draft-ietf-oauth-v2-1-18.txt`, lines 1480, 1504, 1861 and 2656, the example refresh token the draft prints is replaced by a placeholder of the same length (`xxxxxxxxxxxxxxxxxxxxxx`) so that the secret scan passes. The line and page layout is unchanged.

## OAuth 2.0, OAuth 2.1 and OpenID Connect

| File | Standard | Revision | Implementing package |
|---|---|---|---|
| [rfc6749.txt](rfc6749.txt) | The OAuth 2.0 Authorization Framework | RFC 6749, October 2012. Updated by [RFC 8252](rfc8252.txt) (native apps), RFC 8996 (no TLS 1.0 or 1.1) and RFC 9700 (security best current practice). No verified technical erratum. [RFC Editor](https://www.rfc-editor.org/info/rfc6749) | `pkg/iam` (`oidc.go`), `pkg/api/rest` (`iam_oidc.go`) |
| [draft-ietf-oauth-v2-1-18.txt](draft-ietf-oauth-v2-1-18.txt) | The OAuth 2.1 Authorization Framework | Internet-Draft, **pinned at -18** (2026-12-11) | `pkg/iam` (`oidc_app.go` grant profile, `oidc.go` S256-only metadata) |
| [rfc7636.txt](rfc7636.txt) | Proof Key for Code Exchange (PKCE) | RFC 7636, September 2015. No updating RFC. Verified technical erratum 5687 (section 5: the authorization request carries `code_challenge`, not `code_verifier`). [RFC Editor](https://www.rfc-editor.org/info/rfc7636) | `pkg/iam` (`oidc_tokens.go`, `oidc_types.go`) |
| [rfc7009.txt](rfc7009.txt) | OAuth 2.0 Token Revocation | RFC 7009, August 2013 | `pkg/iam` (`oidc.go`), `pkg/api/rest` (`iam_oidc.go`) |
| [rfc7662.txt](rfc7662.txt) | OAuth 2.0 Token Introspection | RFC 7662, October 2015 | `pkg/iam` (`oidc.go`), `pkg/api/rest` (`iam_oidc_introspect.go`), `sdk/go/platformtoken` |
| [rfc8414.txt](rfc8414.txt) | OAuth 2.0 Authorization Server Metadata | RFC 8414, June 2018 | `pkg/iam` (`oidc.go`), `pkg/api/rest` (`iam_oauth_metadata.go`) |
| [rfc9728.txt](rfc9728.txt) | OAuth 2.0 Protected Resource Metadata | RFC 9728, April 2025 | `pkg/api/rest` (`iam_protected_resource_metadata.go`) |
| [rfc7591.txt](rfc7591.txt) | OAuth 2.0 Dynamic Client Registration Protocol | RFC 7591, July 2015 | `pkg/api/rest` (`iam_dynamic_registration.go`), `pkg/iam` (`oidc_app_registration.go`) |
| [rfc7592.txt](rfc7592.txt) | OAuth 2.0 Dynamic Client Registration Management Protocol | RFC 7592, July 2015 | `pkg/api/rest` (`iam_dynamic_registration.go`), `pkg/iam` (`oidc_app_registration.go`) |
| [rfc8252.txt](rfc8252.txt) | OAuth 2.0 for Native Apps (custom-scheme redirect URIs) | RFC 8252, October 2017 | `pkg/api/rest` (`iam_dynamic_registration.go`) |
| [rfc8707.txt](rfc8707.txt) | Resource Indicators for OAuth 2.0 | RFC 8707, February 2020 | `pkg/iam` (`resource_indicators.go`) |
| [rfc8705.txt](rfc8705.txt) | OAuth 2.0 Mutual-TLS Client Authentication and Certificate-Bound Access Tokens | RFC 8705, February 2020 | `pkg/iam` (`oauth2_mtls.go`) |
| [rfc9449.txt](rfc9449.txt) | OAuth 2.0 Demonstrating Proof of Possession (DPoP) | RFC 9449, September 2023 | `pkg/iam/dpop` |
| [rfc7800.txt](rfc7800.txt) | Proof-of-Possession Key Semantics for JWTs (`cnf`) | RFC 7800, April 2016 | `pkg/iam` (`oidc_types.go`) |
| [rfc9068.txt](rfc9068.txt) | JSON Web Token (JWT) Profile for OAuth 2.0 Access Tokens | RFC 9068, October 2021 | `pkg/iam` (`oidc_tokens.go`), `sdk/go/platformtoken` |
| [rfc8176.txt](rfc8176.txt) | Authentication Method Reference Values | RFC 8176, June 2017 | `pkg/iam` (`oidc_tokens.go`) |
| [openid-connect-core-1_0.txt](openid-connect-core-1_0.txt) | OpenID Connect Core 1.0 | 1.0 incorporating errata set 2 | `pkg/iam` (`oidc.go` ID token and UserInfo, `federation_idtoken.go` relying-party validation) |
| [openid-connect-discovery-1_0.txt](openid-connect-discovery-1_0.txt) | OpenID Connect Discovery 1.0 | 1.0 incorporating errata set 2 | `pkg/iam` (`oidc.go`) |

## HTTP

| File | Standard | Revision | Implementing package |
|---|---|---|---|
| [rfc9745.txt](rfc9745.txt) | The Deprecation HTTP Response Header Field | RFC 9745, March 2025 | none: the only implementer, `pkg/api/rest/handlers_seal.go`, was removed (#1559) |
| [rfc8594.txt](rfc8594.txt) | The Sunset HTTP Header Field | RFC 8594, May 2019 | none: the only implementer, `pkg/api/rest/handlers_seal.go`, was removed (#1559) |
| [rfc8288.txt](rfc8288.txt) | Web Linking | RFC 8288, October 2017. No updating RFC. Verified technical erratum 5878 (appendix B.2: parameters whose name ends in `*` are taken from the target attributes). [RFC Editor](https://www.rfc-editor.org/info/rfc8288) | `pkg/sdlc` (`forge_http.go`, `rel="next"` parsing) |
| [rfc6797.txt](rfc6797.txt) | HTTP Strict Transport Security (HSTS) | RFC 6797, November 2012 | `pkg/api/rest` (`middleware.go`) |
| [rfc7617.txt](rfc7617.txt) | The 'Basic' HTTP Authentication Scheme | RFC 7617, September 2015 | `pkg/signalbridge` (`http_transport.go`) |
| [rfc3986.txt](rfc3986.txt) | Uniform Resource Identifier (URI): Generic Syntax | RFC 3986, January 2005. Updated by RFC 7320, which RFC 8820 replaces (URI design and ownership). Verified technical erratum 2525 (section 3.1 refers to RFC 4395 for new schemes). [RFC Editor](https://www.rfc-editor.org/info/rfc3986) | `pkg/api/rest` (`iam_dynamic_registration.go`, scheme syntax) |
| [draft-ietf-webtrans-http3-16.txt](draft-ietf-webtrans-http3-16.txt) | WebTransport over HTTP/3 | Internet-Draft, **pinned at -16** (2026-07-06), adopted by the owner at -16 | none yet: the server endpoint and the `sdk/typescript` QUIC client land under #1534 |

## Software supply chain

| File | Standard | Revision | Implementing package |
|---|---|---|---|
| [slsa-v1.2-verifying-artifacts.txt](slsa-v1.2-verifying-artifacts.txt) | SLSA, Build: Verifying artifacts | v1.2, approved; the source text of branch `releases/v1.2` at commit `ae7fc762`. [slsa.dev](https://slsa.dev/spec/v1.2/verifying-artifacts) | `pkg/service` (`provenance_verifier.go`); the whole of step 1 and step 2 with row `pq-image-admission` |
| [slsa-v1.2-build-provenance.txt](slsa-v1.2-build-provenance.txt) | SLSA, Build: Provenance (predicate type `https://slsa.dev/provenance/v1`) | v1.2, approved; the same commit. [slsa.dev](https://slsa.dev/spec/v1.2/build-provenance) | `pkg/provenance`, `pkg/sdlc` (`provenance.go`) |

Both texts are by the SLSA working group, from <https://github.com/slsa-framework/slsa>, under the Community Specification License 1.0 ([slsa-v1.2-license.txt](slsa-v1.2-license.txt)); older parts of them are under the Apache License 2.0. One editors' comment about a missing diagram is left out of the first.

## Logging, naming and messaging

| File | Standard | Revision | Implementing package |
|---|---|---|---|
| [rfc5424.txt](rfc5424.txt) | The Syslog Protocol | RFC 5424, March 2009 | `pkg/security` (`audit.go`) |
| [rfc1035.txt](rfc1035.txt) | Domain Names: Implementation and Specification (label length) | RFC 1035, November 1987. Updated by, among others, RFC 2181 (a label is 1 to 63 octets), RFC 4343 (case insensitivity), RFC 7766 (DNS over TCP) and RFC 9619 (at most one question in a query). Verified technical errata 562, 2130 and 6601. [RFC Editor](https://www.rfc-editor.org/info/rfc1035) | `pkg/idp/okta` |
| [rfc6761.txt](rfc6761.txt) | Special-Use Domain Names (`.invalid`) | RFC 6761, February 2013 | `pkg/orchestration` (`fleet_reachability.go`) |
| [amqp0-9-1.xml](amqp0-9-1.xml) | AMQP 0-9-1, machine-readable specification | 0-9-1 | `pkg/api/websocket/subprotocol` (`amqp.go`, build tag `quicbaas_amqp`) |
| [stomp-1.2.txt](stomp-1.2.txt) | STOMP Protocol Specification | 1.2 | `pkg/api/websocket/subprotocol` (`stomp.go`, build tag `quicbaas_stomp`) |
| [mqtt-v3.1.1-errata01-os-complete.html](mqtt-v3.1.1-errata01-os-complete.html) | MQTT Version 3.1.1 Plus Errata 01 | OASIS Standard Incorporating Approved Errata 01, 10 December 2015. MQTT 5.0 is the later standard; 3.1.1 stays for 3.1.1 clients | `pkg/api/websocket/subprotocol` (`mqtt.go`, build tag `quicbaas_mqtt`; the packet codec is mochi-mqtt's) |
| [mqtt-v5.0-os.html](mqtt-v5.0-os.html) | MQTT Version 5.0 | OASIS Standard, 7 March 2019 | `pkg/api/websocket/subprotocol` (`mqtt.go`, build tag `quicbaas_mqtt`) |

## Device statements

| File | Standard | Revision | Implementing package |
|---|---|---|---|
| [dmtf.md](dmtf.md) | Security Protocol and Data Model (SPDM), DMTF DSP0274, and Data Object Exchange of the PCI Express Base Specification: named by version, a description and not a copy | DSP0274 1.1.5, 1.2.4, 1.3.3 and 1.4.1; PCI Express 6.0, section 6.30 | planned, row `device-attestation` |

## Model Context Protocol

| File | Standard | Revision | Implementing package |
|---|---|---|---|
| [mcp-2026-07-28-versioning.mdx](mcp-2026-07-28-versioning.mdx) | Model Context Protocol, versioning and compatibility (replaces the lifecycle page and its `initialize` handshake) | 2026-07-28, as corrected by the publisher up to 2026-12-27 (commit `b1d8a2dd799a`) | the server library (mcp-go) serves this revision and the older ones. The code here does not follow it yet and still opens with `initialize`: at 2024-11-05 in `sdk/go/transport/mcp` (`MCPVersion`), `cmd/quicbaas` (`mcp.go`) and `examples/client/mcp`, at 2025-03-26 in `sdk/typescript` (`mcp_rpc.ts`). `pkg/orchestration` (`channel_server.go`) answers `initialize` with 2024-11-05, `cmd/quicbaas` (`channel.go`) with no version |
| [mcp-2026-07-28-discover.mdx](mcp-2026-07-28-discover.mdx) | Model Context Protocol, `server/discover` | 2026-07-28, as corrected by the publisher up to 2026-12-27 (commit `b1d8a2dd799a`) | the server library (mcp-go). No client here calls it, and the two channel servers, `pkg/orchestration` (`channel_server.go`) and `cmd/quicbaas` (`channel.go`), do not answer it |
| [mcp-2026-07-28-schema.ts](mcp-2026-07-28-schema.ts) | Model Context Protocol, message schema | 2026-07-28, as corrected by the publisher up to 2026-12-27 (commit `b1d8a2dd799a`) | the server library (mcp-go). `sdk/go/transport/mcp` and `cmd/quicbaas` still write the messages of 2024-11-05 |

The MCP server and its transport come from go-qrdb (mark3labs/mcp-go). go-quicbaas registers its tools on that server and builds the client's `initialize` and `notifications/initialized` messages. The `quicbaas` channel command (`cmd/quicbaas/channel.go`) is separate: it answers `initialize` and `ping` over stdio with its own code.
