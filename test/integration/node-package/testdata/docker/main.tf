# The root the node-package tests apply: it starts the released image from the
# outputs of the node module with the docker provider.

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

module "node" {
  source = "../../../../../deployments/opentofu/modules/node"

  image        = var.image
  trust_domain = var.trust_domain
}

resource "docker_image" "node" {
  name         = module.node.image
  keep_locally = true
}

resource "docker_volume" "node" {
  for_each = { for m in module.node.mounts : m.name => m }

  name = "${var.name}-${each.key}"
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
}
