# The root the node-package tests apply: it starts the released image from the
# outputs of the node module with the docker provider. The tests run a copy of
# it: the committed lock file holds the publisher's checksums of the provider,
# and `tofu init` adds the checksum of the installed package to it.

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
  description = "Name of the container and prefix of its volumes."
  type        = string
}

variable "image" {
  description = "Reference of the released image."
  type        = string
}

variable "trust_domain" {
  description = "SPIFFE trust domain of the node."
  type        = string
}

variable "tls_certificate_pem" {
  description = "Serving certificate; null lets the node's own CA issue it."
  type        = string
  default     = null
}

variable "tls_private_key_pem" {
  description = "Private key of the serving certificate."
  type        = string
  default     = null
  sensitive   = true
}

variable "tls_ca_pem" {
  description = "CA of the serving certificate."
  type        = string
  default     = null
}

variable "seed_base64" {
  description = "Signed seed file, base64-encoded; null places none."
  type        = string
  default     = null
}

variable "mcp_port" {
  description = "Port of MCP; null keeps the module's default."
  type        = number
  default     = null
}

module "node" {
  source = "../../../../../deployments/opentofu/modules/node"

  image               = var.image
  trust_domain        = var.trust_domain
  tls_certificate_pem = var.tls_certificate_pem
  tls_private_key_pem = var.tls_private_key_pem
  tls_ca_pem          = var.tls_ca_pem
  seed_base64         = var.seed_base64
  mcp_port            = var.mcp_port
}

resource "docker_image" "node" {
  name         = module.node.image
  keep_locally = true
}

resource "docker_volume" "node" {
  for_each = { for m in module.node.mounts : m.name => m }

  name = "${var.name}-${each.key}"
}

# The docker provider reads ports back sorted by number only, so 8080/tcp and
# 8080/udp come back in either order and a plan would replace the container.
# The container ignores that order and is replaced when the module's ports change.
resource "terraform_data" "ports" {
  input = module.node.ports
}

resource "docker_container" "node" {
  name  = var.name
  image = docker_image.node.image_id

  # The files go in before the container starts. The provider places them as
  # root and cannot set an owner, so a key gets a mode the image's user reads;
  # only the node's own processes run in the container.
  dynamic "upload" {
    for_each = module.node.files
    content {
      file           = upload.key
      content_base64 = upload.value.content_base64
      permissions    = upload.value.mode
    }
  }

  dynamic "upload" {
    for_each = nonsensitive(keys(module.node.secret_files))
    content {
      file           = upload.value
      content_base64 = module.node.secret_files[upload.value].content_base64
      permissions    = "0444"
    }
  }

  dynamic "volumes" {
    for_each = module.node.mounts
    content {
      volume_name    = docker_volume.node[volumes.value.name].name
      container_path = volumes.value.target
      read_only      = volumes.value.read_only
    }
  }

  # Each port is published on a free port of the engine's loopback address.
  dynamic "ports" {
    for_each = module.node.ports
    content {
      internal = ports.value.port
      protocol = ports.value.protocol
      ip       = "127.0.0.1"
    }
  }

  lifecycle {
    ignore_changes       = [ports]
    replace_triggered_by = [terraform_data.ports]
  }
}
