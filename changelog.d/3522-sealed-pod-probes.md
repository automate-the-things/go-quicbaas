### Fixed

- On Kubernetes, a sealed pod answers its startup and liveness probes and is no longer restarted while it waits for its operator. The probes run inside the pod and verify the server certificate, so the certificate in `quicbaas-server-tls` must be issued by the CA in `quicbaas-raft-tls` and name the IP address `127.0.0.1`; replace one that does not before you apply the manifests. (#3522)
