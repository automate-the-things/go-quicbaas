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
A node with a TPM or a virtual TPM unseals with no person. A node with none starts sealed and is unsealed over the API; with the default `sealed_bind_host` that call is made on the node, for example with `docker exec`.

## Seed

The seed file is placed at `/etc/quicbaas/seed` byte for byte. The module does not read, check or sign it.
The configuration does not name it: this release of the daemon does not apply a seed and refuses to start when `bootstrap.seed` is set. A node started today ignores the placed file.

## Tests

`tofu init && tofu test` in this directory checks the render. `make integration-test-node-package` runs that and starts the released image from the module's outputs.

## Cluster

Without `node_id` the node is standalone and the file has no `raft` block. With it, the module renders `server.mode: cluster` and the `raft` block from these inputs:

| Name | Default | Renders | Meaning |
|---|---|---|---|
| `node_id` | none | `raft.node_id` | This node's number, a key of `members` |
| `deployment_id` | none | `raft.deployment_id` | One number for every node of the cluster; set with `node_id` |
| `members` | `{}` | `raft.join_addresses`, and this node's entry as `raft.raft_address` | Raft address (`host:port`) of every member by node number |
| `join` | `false` | `raft.join` | The node joins a running cluster instead of forming it with the other members; `members` then holds more than this node |
| `member_identities` | `{}` | `raft.member_identities` | Identity of every member by node number, `spki:<sha256-hex>` of its Raft certificate's public key (`qrdbd node-identity --cert` prints it) |
| `raft_tls_certificate_path` | none | `raft.tls_cert_file` | Path on the node of its Raft certificate; required when `members` holds more than one entry |
| `raft_tls_private_key_path` | none | `raft.tls_key_file` | Path on the node of that certificate's private key; set with the certificate |
| `raft_tls_ca_path` | none | `raft.tls_ca_file` | Path on the node of the CA of the members' Raft certificates; set with the certificate |

Every node of a cluster gets the same `members` and `member_identities`: the module decides nothing about who founds the cluster.
A plan refuses a `node_id` that is not a key of `members`, a member whose port is not from 1 to 65535, `join` without another member, and a Raft certificate, key and CA that are not set together.
With more than one member it also refuses members without an identity each and a node without the Raft certificate, key and CA: the certificate the daemon would make itself has a key that the other members do not pin.
The Raft private key is a path only. The module takes no key contents, so the key is never an input, an output or a part of the state; the host places it.
The output `raft_ports` names the Raft listener (UDP) the other members must reach. It is empty unless `members` holds more than one entry, because a node without other members has no Raft listener.

Three nodes:

```hcl
locals {
  members = {
    "1" = "node-1.example.org:63001"
    "2" = "node-2.example.org:63001"
    "3" = "node-3.example.org:63001"
  }
  member_identities = {
    "1" = "spki:<sha256-hex of node 1>"
    "2" = "spki:<sha256-hex of node 2>"
    "3" = "spki:<sha256-hex of node 3>"
  }
}

module "node" {
  source   = "./deployments/opentofu/modules/node"
  for_each = local.members

  image        = "registry.example/quicbaasd:v1.2.3"
  trust_domain = "example.org"

  node_id                   = tonumber(each.key)
  deployment_id             = 42
  members                   = local.members
  member_identities         = local.member_identities
  raft_tls_certificate_path = "/etc/quicbaas/raft/node.crt"
  raft_tls_private_key_path = "/etc/quicbaas/raft/node.key"
  raft_tls_ca_path          = "/etc/quicbaas/raft/ca.crt"
}
```

Each member starts sealed unless it has a TPM, and is unsealed over the API. Unseal the members of a new or fully sealed cluster together: an unsealed member boots in full, that boot needs a Raft leader and so a majority of unsealed members, and a member that finds no leader within 15 seconds exits. A complete root for the docker provider is `test/integration/node-package/testdata/cluster/main.tf`.
