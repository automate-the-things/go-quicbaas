# The root TestNodePackage_ModuleClusterOfThree applies: three calls of the node
# module, one per member, and the released image started from each call's
# outputs on one docker network. Every call gets the same member list and the
# same identities. The tests run a copy of it, as they do the docker root.
#
# The module takes no Raft key: it renders the path. This root, which stands
# for the hosts, places each member's Raft certificate, key and CA at those
# paths itself.

terraform {
  required_version = ">= 1.13.0"

  required_providers {
    docker = {
      source  = "kreuzwerker/docker"
      version = "4.7.0"
    }
  }
}

variable "name" {
  description = "Prefix of the containers, their volumes and the network; a member's container and host name is the prefix, a dash and its number."
  type        = string
}

variable "image" {
  description = "Reference of the released image."
  type        = string
}

variable "trust_domain" {
  description = "SPIFFE trust domain of the nodes."
  type        = string
}

variable "member_identities" {
  description = "Raft member identity of each member by node number."
  type        = map(string)
}

variable "raft_ca_pem" {
  description = "CA of the members' Raft certificates."
  type        = string
}

variable "raft_certificates_pem" {
  description = "Raft certificate of each member by node number."
  type        = map(string)
}

variable "raft_private_keys_pem" {
  description = "Private key of each member's Raft certificate by node number."
  type        = map(string)
  sensitive   = true
}

locals {
  raft_port = 63001
  members   = { for id in ["1", "2", "3"] : id => "${var.name}-${id}:${local.raft_port}" }

  raft_dir = "/etc/quicbaas/raft"
  raft_files = {
    certificate = "${local.raft_dir}/node.crt"
    private_key = "${local.raft_dir}/node.key"
    ca          = "${local.raft_dir}/ca.crt"
  }

  # The three calls, by node number.
  nodes = {
    "1" = module.node_1
    "2" = module.node_2
    "3" = module.node_3
  }
}

module "node_1" {
  source = "../../../../../deployments/opentofu/modules/node"

  image                     = var.image
  trust_domain              = var.trust_domain
  node_id                   = 1
  deployment_id             = 42
  members                   = local.members
  member_identities         = var.member_identities
  raft_tls_certificate_path = local.raft_files.certificate
  raft_tls_private_key_path = local.raft_files.private_key
  raft_tls_ca_path          = local.raft_files.ca
}

module "node_2" {
  source = "../../../../../deployments/opentofu/modules/node"

  image                     = var.image
  trust_domain              = var.trust_domain
  node_id                   = 2
  deployment_id             = 42
  members                   = local.members
  member_identities         = var.member_identities
  raft_tls_certificate_path = local.raft_files.certificate
  raft_tls_private_key_path = local.raft_files.private_key
  raft_tls_ca_path          = local.raft_files.ca
}

module "node_3" {
  source = "../../../../../deployments/opentofu/modules/node"

  image                     = var.image
  trust_domain              = var.trust_domain
  node_id                   = 3
  deployment_id             = 42
  members                   = local.members
  member_identities         = var.member_identities
  raft_tls_certificate_path = local.raft_files.certificate
  raft_tls_private_key_path = local.raft_files.private_key
  raft_tls_ca_path          = local.raft_files.ca
}

resource "docker_image" "node" {
  name         = module.node_1.image
  keep_locally = true
}

resource "docker_network" "cluster" {
  name = var.name
}

resource "docker_volume" "data" {
  for_each = local.nodes

  name = "${var.name}-${each.key}-data"
}

resource "docker_container" "node" {
  for_each = local.nodes

  name     = "${var.name}-${each.key}"
  hostname = "${var.name}-${each.key}"
  image    = docker_image.node.image_id

  networks_advanced {
    name    = docker_network.cluster.name
    aliases = ["${var.name}-${each.key}"]
  }

  dynamic "upload" {
    for_each = each.value.files
    content {
      file           = upload.key
      content_base64 = upload.value.content_base64
      permissions    = upload.value.mode
    }
  }

  # The host's Raft files. The provider places them as root and cannot set an
  # owner, so the key gets a mode the image's user reads; only the node's own
  # processes run in the container.
  upload {
    file        = local.raft_files.certificate
    content     = var.raft_certificates_pem[each.key]
    permissions = "0644"
  }

  upload {
    file        = local.raft_files.ca
    content     = var.raft_ca_pem
    permissions = "0644"
  }

  upload {
    file        = local.raft_files.private_key
    content     = var.raft_private_keys_pem[each.key]
    permissions = "0444"
  }

  volumes {
    volume_name    = docker_volume.data[each.key].name
    container_path = one([for m in each.value.mounts : m.target if m.name == "data"])
  }

  # The node ports on free ports of the engine's loopback address. The Raft
  # port is reached on the network only, by the other members.
  dynamic "ports" {
    for_each = each.value.ports
    content {
      internal = ports.value.port
      protocol = ports.value.protocol
      ip       = "127.0.0.1"
    }
  }
}

output "containers" {
  description = "Container name of each member by node number."
  value       = { for id, c in docker_container.node : id => c.name }
}
