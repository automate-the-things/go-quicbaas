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
A TLS `_path` input must be an absolute path with no white space and no colon, because the unit's arguments are split at both.
`tls_certificate_pem` and `tls_ca_pem` are refused when they hold a private key, because the user data carries them; give the key with `tls_private_key_pem` or `tls_private_key_path`.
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
A node with a TPM or a virtual TPM unseals with no person. A node with none starts sealed and is unsealed over the API; with the default `sealed_bind_host` that call is made on the node, for example with `docker exec`.

## Seed

The seed file is placed at `/etc/quicbaas/seed` byte for byte. The module does not read, check or sign it.
The configuration does not name it: this release of the daemon does not apply a seed and refuses to start when `bootstrap.seed` is set. A node started today ignores the placed file.

## Tests

`tofu init && tofu test` in this directory checks the render. `make integration-test-node-package` runs that and starts the released image from the module's outputs.

## Cloud-init and the host's unit

`cloud_init_user_data` is the user data of a host that runs the node, one rendering for every cloud. It places the files of the `files` output, `/etc/quicbaas/node.env` and the unit `/etc/systemd/system/quicbaasd.service`, installs the container engine's packages, and starts the unit.
The host brings systemd, cloud-init and a package manager. The unit is also `deployments/node/quicbaasd.service`, for a host set up without cloud-init.

| Input | Default | Meaning |
|---|---|---|
| `container_engine_packages` | `["docker.io"]` | Packages of the container engine the user data installs; an empty list installs none, for a host image that has an engine |
| `tpm_device` | none | Host path of the TPM device passed into the container, for example `/dev/tpmrm0`; without it no device is passed |

| Output | Meaning |
|---|---|
| `cloud_init_user_data` | The cloud-init user data; it holds no private key, and it is null when `tls_private_key_pem` is set |

The unit runs the image named by `QUICBAAS_IMAGE` in `node.env`, by its digest or its tag, with the arguments in `QUICBAAS_RUN_ARGS`: the volume `quicbaas-data` at `/data`, `/etc/quicbaas` read-only, any TLS file given by `_path` read-only at the same path, the module's ports published on the host, and the TPM device where `tpm_device` names it. It restarts the container when it fails (`Restart=on-failure`) and names no seal variable. The image's user is uid 1000: a key given by `tls_private_key_path`, and a TPM device, must be readable by it.

User data can be read through a cloud's metadata service and API, so it never carries a private key. Leave the certificate out, and the node's own CA issues one on the first start, or place the key on the host before the node starts and name it with `tls_private_key_path`. A call that sets `tls_private_key_pem` gets `null` for `cloud_init_user_data`, so that no host starts with a certificate and no key: passing it on, for example to `base64encode`, fails in that call. Its other outputs are rendered as before.

### Unsealing such a host

With a TPM passed in by `tpm_device`, the node unseals on every start with no person. Without one it starts sealed, and its listeners bind `sealed_bind_host`, by default the loopback address inside the container. The operator logs in to the host and unseals with the CLI the image carries:

```sh
sudo docker exec quicbaasd quicbaas --transport grpc --address 127.0.0.1:9090 \
  --tls-ca /data/certs/ca-chain.crt barrier init --barrier-strategy passphrase ...  # the first start
sudo docker exec quicbaasd quicbaas --transport rest --address https://127.0.0.1:8080 \
  --tls-ca /data/certs/ca-chain.crt barrier unseal --passphrase ...                  # every later start
```

The volume keeps the node's state across restarts of the unit and of the host; a restarted node is sealed again until it is unsealed.
