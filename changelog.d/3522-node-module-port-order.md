### Fixed

- `deployments/opentofu/modules/node`: a root that starts the node with the docker provider no longer replaces a healthy container when the provider reads 8080/tcp and 8080/udp back in another order; the README shows the pattern, which still replaces the container when the module's ports change (#3522).
