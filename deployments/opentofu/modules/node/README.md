# OpenTofu module: node

Renders what a go-quicbaas node needs: its one configuration file and the files, mounts, ports and image to start it with.
The module creates nothing. It declares no provider and no resource, and it does not call the platform. The root that calls it starts the node.

## Use

```hcl
module "node" {
  source = "./deployments/opentofu/modules/node"

  image        = "registry.example/quicbaasd:v1.2.3"
  trust_domain = "example.org"
}
```

A complete root for the docker provider is `test/integration/node-package/testdata/docker/main.tf`.

The docker provider reads a container's ports back sorted by port number only, so `8080/tcp` and `8080/udp` come back in either order, and a plan would replace a healthy container.
A root that publishes `ports` with `docker_container` ignores that order and is replaced through a resource that holds the module's ports:

```hcl
resource "terraform_data" "ports" {
  input = module.node.ports
}

resource "docker_container" "node" {
  # ...
  lifecycle {
    ignore_changes       = [ports]
    replace_triggered_by = [terraform_data.ports]
  }
}
```

## Inputs

| Name | Default | Meaning |
|---|---|---|
| `image` | required | The released image |
| `trust_domain` | required | SPIFFE trust domain of the node's identities |
| `host` | `0.0.0.0` | Address the listeners bind to once the node is unsealed |
| `sealed_bind_host` | `127.0.0.1` | Address the listeners bind to while the node is sealed |
| `rest_port` | `8080` | REST (TCP) and QUIC (UDP) |
| `grpc_port` | `9090` | gRPC |
| `mcp_port` | `8888` | MCP |
| `log_level` | `info` | `debug`, `info`, `warn` or `error` |
| `tls_certificate_pem` or `tls_certificate_path` | none | Serving certificate; without one the node's own CA issues it on the first start |
| `tls_private_key_pem` or `tls_private_key_path` | none | Private key of that certificate; set together with it |
| `tls_ca_pem` or `tls_ca_path` | none | CA certificates to trust, only with a serving certificate |
| `seed_base64` | none | An already signed seed file, for example `filebase64("seed")` |

A `_pem` input holds the contents, and the module places the file. A `_path` input names a file that is already on the node, and the module places nothing for it.
`tls_private_key_pem` is stored in the OpenTofu state. Encrypt the state, or use `tls_private_key_path`, which keeps the key out of it.

## Outputs

| Name | Meaning |
|---|---|
| `config_yaml` | Text of `/etc/quicbaas/config.yaml`; it holds no secret |
| `image` | The image to start with its default command |
| `files` | Files to place before the start, by path: `content_base64`, `mode`, `uid`, `gid` |
| `secret_files` | The same for the private key; sensitive |
| `mounts` | Persistent storage: `name`, `target`, `read_only` |
| `ports` | Listening ports: `name`, `port`, `protocol` |

## Seal

The configuration sets `seal.strategy: auto`, and the module has no input for a seal credential.
A node with a TPM or a virtual TPM unseals with no person. A node with none starts sealed. An operator initialises it once: stop the node, run `quicbaasd init` with this configuration file on its data volume, and start it again. `server.mode: cluster` is the mode the image's default command runs in, and `quicbaasd init` reads it from the file.
After that the node is unsealed over the API at each start; with the default `sealed_bind_host` that call is made on the node, for example with `docker exec`.

## Seed

The seed file is placed at `/etc/quicbaas/seed` byte for byte. The module does not read, check or sign it.
The configuration does not name it: this release of the daemon does not apply a seed and refuses to start when `bootstrap.seed` is set. A node started today ignores the placed file.

## Tests

`tofu init && tofu test` in this directory checks the render. `make integration-test-node-package` runs that and starts the released image from the module's outputs.
