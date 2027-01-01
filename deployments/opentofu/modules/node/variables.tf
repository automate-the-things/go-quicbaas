variable "image" {
  description = "Reference of the released quicbaasd image, with a tag or a digest."
  type        = string
  nullable    = false

  validation {
    condition     = can(regex("^[^[:space:]]+$", var.image))
    error_message = "image must be an image reference without spaces."
  }
}

variable "trust_domain" {
  description = "SPIFFE trust domain of the node's identities (iam.spiffe_trust_domain)."
  type        = string
  nullable    = false

  validation {
    condition     = can(regex("^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$", var.trust_domain))
    error_message = "trust_domain must be a lower-case domain name, for example \"example.org\"."
  }
}

variable "host" {
  description = "Address the REST, gRPC, QUIC and MCP listeners bind to once the node is unsealed."
  type        = string
  default     = "0.0.0.0"
  nullable    = false
}

variable "sealed_bind_host" {
  description = "Address the listeners bind to while the node is sealed. The default keeps the unseal calls on the node itself; set a routable address only when an operator must unseal over the network."
  type        = string
  default     = "127.0.0.1"
  nullable    = false
}

variable "rest_port" {
  description = "Port of REST (TCP) and of QUIC (UDP)."
  type        = number
  default     = 8080
  nullable    = false

  validation {
    condition     = var.rest_port >= 1024 && var.rest_port <= 65535 && floor(var.rest_port) == var.rest_port
    error_message = "rest_port must be a whole number from 1024 to 65535: the image's user binds no lower port."
  }
}

variable "grpc_port" {
  description = "Port of gRPC (TCP)."
  type        = number
  default     = 9090
  nullable    = false

  validation {
    condition     = var.grpc_port >= 1024 && var.grpc_port <= 65535 && floor(var.grpc_port) == var.grpc_port
    error_message = "grpc_port must be a whole number from 1024 to 65535: the image's user binds no lower port."
  }
}

variable "mcp_port" {
  description = "Port of MCP (TCP)."
  type        = number
  default     = 8888
  nullable    = false

  validation {
    condition     = var.mcp_port >= 1024 && var.mcp_port <= 65535 && floor(var.mcp_port) == var.mcp_port
    error_message = "mcp_port must be a whole number from 1024 to 65535: the image's user binds no lower port."
  }
}

variable "log_level" {
  description = "Log level of the node: debug, info, warn or error."
  type        = string
  default     = "info"
  nullable    = false

  validation {
    condition     = contains(["debug", "info", "warn", "error"], var.log_level)
    error_message = "log_level must be debug, info, warn or error."
  }
}

variable "tls_certificate_pem" {
  description = "PEM contents of the serving certificate and its chain; the module places the file. Without a certificate the node's own CA issues one on the first start."
  type        = string
  default     = null

  validation {
    condition     = var.tls_certificate_pem == null || can(regex("-----BEGIN CERTIFICATE-----", var.tls_certificate_pem))
    error_message = "tls_certificate_pem must hold a PEM certificate."
  }

  validation {
    condition     = !can(regex("PRIVATE KEY", var.tls_certificate_pem))
    error_message = "tls_certificate_pem must hold no private key, because the user data carries it; give the key with tls_private_key_pem or tls_private_key_path."
  }
}

variable "tls_certificate_path" {
  description = "Path on the node of a serving certificate that is already there; the module places no file for it."
  type        = string
  default     = null

  validation {
    condition     = var.tls_certificate_path == null || can(regex("^/[^[:space:]:]+$", var.tls_certificate_path))
    error_message = "tls_certificate_path must be an absolute path on the node with no white space and no colon: the unit's arguments are split at both."
  }
}

variable "tls_private_key_pem" {
  description = "PEM contents of the serving certificate's private key. It is stored in the OpenTofu state; tls_private_key_path keeps it out."
  type        = string
  default     = null
  sensitive   = true

  validation {
    condition     = var.tls_private_key_pem == null || can(regex("-----BEGIN [A-Z ]+-----", var.tls_private_key_pem))
    error_message = "tls_private_key_pem must hold PEM text; give a path with tls_private_key_path."
  }
}

variable "tls_private_key_path" {
  description = "Path on the node of a private key that is already there; the module places no file for it and the key never enters the state."
  type        = string
  default     = null

  validation {
    condition     = var.tls_private_key_path == null || can(regex("^/[^[:space:]:]+$", var.tls_private_key_path))
    error_message = "tls_private_key_path must be an absolute path on the node with no white space and no colon: the unit's arguments are split at both."
  }
}

variable "tls_ca_pem" {
  description = "PEM contents of the CA certificates the node trusts beside its own CA (security.tls_ca_file). Used with a serving certificate only."
  type        = string
  default     = null

  validation {
    condition     = var.tls_ca_pem == null || can(regex("-----BEGIN CERTIFICATE-----", var.tls_ca_pem))
    error_message = "tls_ca_pem must hold a PEM certificate."
  }

  validation {
    condition     = !can(regex("PRIVATE KEY", var.tls_ca_pem))
    error_message = "tls_ca_pem must hold no private key, because the user data carries it; give the key with tls_private_key_pem or tls_private_key_path."
  }
}

variable "tls_ca_path" {
  description = "Path on the node of a CA file that is already there; the module places no file for it."
  type        = string
  default     = null

  validation {
    condition     = var.tls_ca_path == null || can(regex("^/[^[:space:]:]+$", var.tls_ca_path))
    error_message = "tls_ca_path must be an absolute path on the node with no white space and no colon: the unit's arguments are split at both."
  }
}

variable "seed_base64" {
  description = "An already signed seed file in base64, for example filebase64(\"seed\"). It is placed byte for byte; the module does not read, check or sign it."
  type        = string
  default     = null

  validation {
    condition = var.seed_base64 == null || (
      can(regex("^[A-Za-z0-9+/]+={0,2}$", var.seed_base64)) && try(length(var.seed_base64) % 4, 1) == 0
    )
    error_message = "seed_base64 must be the seed file in standard base64 and not empty."
  }
}

# The cloud-init user data and the host's unit.

variable "container_engine_packages" {
  description = "Packages of the container engine the cloud-init user data installs. An empty list installs none, for a host image that has an engine."
  type        = list(string)
  default     = ["docker.io"]
  nullable    = false

  validation {
    condition     = alltrue([for p in var.container_engine_packages : can(regex("^[a-z0-9][a-z0-9+.:=~-]*$", p))])
    error_message = "container_engine_packages must hold package names."
  }
}

variable "tpm_device" {
  description = "Path on the host of the TPM device passed into the container, for example /dev/tpmrm0. Without it no device is passed."
  type        = string
  default     = null

  validation {
    condition     = var.tpm_device == null || can(regex("^/dev/[^[:space:]]+$", var.tpm_device))
    error_message = "tpm_device must be a device path under /dev."
  }
}
