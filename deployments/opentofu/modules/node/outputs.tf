output "config_yaml" {
  description = "Text of the node's configuration file, /etc/quicbaas/config.yaml. It holds no secret."
  value       = local.config_yaml

  precondition {
    condition     = length(distinct([var.rest_port, var.grpc_port, var.mcp_port])) == 3
    error_message = "rest_port, grpc_port and mcp_port must differ."
  }

  precondition {
    condition     = var.tls_certificate_pem == null || var.tls_certificate_path == null
    error_message = "Set tls_certificate_pem or tls_certificate_path, not both."
  }

  precondition {
    condition     = var.tls_private_key_pem == null || var.tls_private_key_path == null
    error_message = "Set tls_private_key_pem or tls_private_key_path, not both."
  }

  precondition {
    condition     = local.tls_supplied == (var.tls_private_key_pem != null || var.tls_private_key_path != null)
    error_message = "A serving certificate and its private key are set together."
  }

  precondition {
    condition     = var.tls_ca_pem == null || var.tls_ca_path == null
    error_message = "Set tls_ca_pem or tls_ca_path, not both."
  }

  # Without a supplied certificate the node writes its own chain to tls_ca_file.
  precondition {
    condition     = local.tls_supplied || !local.ca_supplied
    error_message = "A CA is set only together with a serving certificate."
  }
}

output "image" {
  description = "Reference of the image to start, with its default command."
  value       = var.image
}

output "files" {
  description = "Files to place on the node before it starts, by absolute path: contents in base64, mode, and the uid and gid of the image's user."
  value = {
    for path, content in local.public_contents : path => {
      content_base64 = content
      mode           = "0644"
      uid            = 1000
      gid            = 1000
    } if content != null
  }
}

output "secret_files" {
  description = "Files that hold a private key, in the form of the files output."
  sensitive   = true
  value = {
    for path in local.secret_paths : path => {
      content_base64 = var.tls_private_key_pem == null ? "" : base64encode(var.tls_private_key_pem)
      mode           = "0600"
      uid            = 1000
      gid            = 1000
    }
  }
}

output "mounts" {
  description = "Persistent storage the node needs, empty before the first start."
  value = [
    { name = "data", target = "/data", read_only = false },
  ]
}

output "ports" {
  description = "Ports the node listens on, in ascending order of port and protocol."
  value = [
    for key in local.listeners : {
      name     = split("/", key)[2]
      port     = tonumber(split("/", key)[0])
      protocol = split("/", key)[1]
    }
  ]
}

# User data never carries a private key, so a call that gives the key by its
# contents gets null and no host starts with a certificate and no key. A
# precondition cannot refuse it: OpenTofu evaluates every output, read or not.
# Only whether the key is set is unmarked; the key never reaches this output.
output "cloud_init_user_data" {
  description = "Cloud-init user data, one rendering for every host: it places the files, /etc/quicbaas/node.env and the unit quicbaasd.service, installs container_engine_packages and starts the unit. It holds no private key, and it is null when tls_private_key_pem is set."
  value       = nonsensitive(var.tls_private_key_pem != null) ? null : local.cloud_init_user_data
}
