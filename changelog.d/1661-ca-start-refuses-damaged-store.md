### Fixed

- Server start-up refuses a CA store it cannot load: a new certificate
  authority is created only when the store holds none, and any other load
  failure stops the start with a typed error (`server.ErrCAStoreUnloadable`)
  that wraps the cause. A store that holds part of a CA is refused the
  same way, naming each missing certificate or key (#1661).
- A CA that loads is adopted only when the store holds the certificate and
  signing key of every configured identity, and each certificate is a CA
  certificate signed by its parent whose signing key is the one it
  certifies. A CA certificate kept under a name the configuration no longer
  gives, or any CA key, whatever its name or algorithm, keeps a new CA from
  being created;
  an unreadable issued certificate no longer blocks a healthy CA (#1661).
- The cluster CA reaches its replicated stores through the running qrdb node
  at start-up instead of crashing, and is never created at start-up: a node
  whose stores hold none of the staged hierarchy refuses to start with
  `server.ErrCAStoreUnloadable`, naming the hierarchy not staged (#1661).
- A cluster node that joins after the first one imports the cluster CA
  hierarchy its go-xkms enrollment delivered, authenticated by the trust
  anchor it enrolled against, and loads the original root; the server's TLS serving
  key is created and exported in the node-local keystore; and a sealed
  cluster node serves its unseal listeners with its enrollment credentials,
  opening the cluster CA once it is unsealed (#1661).
- The unseal listeners of a sealed cluster node apply the configured client
  authentication, so mutual TLS made mandatory by `security.require_mtls` or
  `security.tls_client_auth` is mandatory before the unseal too. They serve
  the configured API certificate and trust the configured client CA when
  `security.tls_cert_file`, `security.tls_key_file` or
  `security.tls_ca_file` is set, refusing to start when that material cannot
  be loaded; otherwise they serve the enrollment certificate only when a
  client can verify it as a server for the unseal address (or, with every
  bind host unspecified, when it names a DNS name or IP address), trusting
  only the enrollment anchors for clients, and refuse to start naming
  `server.sealed_bind_host` when it cannot (#1661).
- A sealed cluster node defers its CA before opening the CA stores or
  resolving the root key password, so a credential-backed password no longer
  stops the unseal listeners from starting; the password is resolved through
  the node once it is unsealed. The CA stays unavailable to modules until the
  deferred cluster CA is bound (#1661).
- An enrolled cluster CA hierarchy that differs from the certificates a node
  holds is refused when the node imports it (#1661).
- A cluster enrollment that fails after provisioning stops the enrollment
  advertiser it started (#1661).
- The enrolled and staged cluster CA certificates are checked together
  before any staged certificate is written, and two different certificates
  with the same common name refuse start-up (#1661).
- A damaged or half-present generated API certificate or key refuses start-up
  with an error naming the file (#1661).
- The unseal listeners no longer read an auto-provisioned CA file before the
  CA has written it (#1661).
- A joining node takes the cluster intermediate only from the chain of the
  certificate its enrollment delivered, and only when it chains to the root
  delivered at enrollment. QuicBaaS keeps no replicated copy of the cluster
  CA hierarchy (#1661).
