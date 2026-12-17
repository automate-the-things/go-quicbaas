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
  hierarchy the cluster published, authenticated by the trust anchor it
  enrolled against, and loads the original root; the server's TLS serving
  key is created and exported in the node-local keystore; and a sealed
  cluster node serves its unseal listeners with its enrollment credentials,
  opening the cluster CA once it is unsealed (#1661).
