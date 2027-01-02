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
}

variable "tls_certificate_path" {
  description = "Path on the node of a serving certificate that is already there; the module places no file for it."
  type        = string
  default     = null

  validation {
    condition     = var.tls_certificate_path == null || can(regex("^/", var.tls_certificate_path))
    error_message = "tls_certificate_path must be an absolute path on the node."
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
    condition     = var.tls_private_key_path == null || can(regex("^/", var.tls_private_key_path))
    error_message = "tls_private_key_path must be an absolute path on the node."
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
}

variable "tls_ca_path" {
  description = "Path on the node of a CA file that is already there; the module places no file for it."
  type        = string
  default     = null

  validation {
    condition     = var.tls_ca_path == null || can(regex("^/", var.tls_ca_path))
    error_message = "tls_ca_path must be an absolute path on the node."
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

# Cluster membership. Without node_id the node is standalone and none of these
# is rendered. Every node of a cluster gets the same members and
# member_identities; the module decides nothing about who founds the cluster.

variable "node_id" {
  description = "This node's number in the cluster (raft.node_id), a key of members. Setting it renders server.mode: cluster."
  type        = number
  default     = null

  validation {
    condition     = var.node_id == null || try(var.node_id >= 1 && floor(var.node_id) == var.node_id, false)
    error_message = "node_id must be a whole number from 1."
  }

  validation {
    condition     = var.node_id == null ? length(var.members) == 0 : try(contains(keys(var.members), tostring(var.node_id)), false)
    error_message = "node_id must be a key of members, which is set together with it: every node is in the one member list."
  }
}

variable "deployment_id" {
  description = "Number shared by every node of one cluster, which keeps it apart from other clusters on the same network (raft.deployment_id). Set with node_id."
  type        = number
  default     = null

  validation {
    condition     = var.deployment_id == null || try(var.deployment_id >= 1 && floor(var.deployment_id) == var.deployment_id, false)
    error_message = "deployment_id must be a whole number from 1."
  }

  validation {
    condition     = (var.deployment_id == null) == (var.node_id == null)
    error_message = "deployment_id and node_id are set together."
  }
}

variable "members" {
  description = "Raft address (host:port) of every member of the cluster by node number, the same on every node (raft.join_addresses; this node's entry is its raft.raft_address)."
  type        = map(string)
  default     = {}
  nullable    = false

  validation {
    condition     = alltrue([for id in keys(var.members) : can(regex("^[1-9][0-9]*$", id))])
    error_message = "The keys of members must be node numbers from 1."
  }

  validation {
    condition = alltrue([
      for address in values(var.members) :
      can(regex("^[^[:space:]=,:]+:[0-9]+$", address)) && !startswith(address, "0.0.0.0:")
    ])
    error_message = "Each member must be host:port with a host the other members reach, not a wildcard address."
  }

  validation {
    condition = alltrue([
      for address in values(var.members) :
      try(tonumber(regex(":([0-9]+)$", address)[0]) >= 1 && tonumber(regex(":([0-9]+)$", address)[0]) <= 65535, false)
    ])
    error_message = "The port of each member must be from 1 to 65535."
  }
}

variable "join" {
  description = "Whether this node joins a cluster that is already running instead of forming it with the other members (raft.join)."
  type        = bool
  default     = false
  nullable    = false

  validation {
    condition     = !var.join || var.node_id != null
    error_message = "join is set together with node_id."
  }

  # A node that is its own only member has no Raft transport and joins nothing.
  validation {
    condition     = !var.join || length(var.members) > 1
    error_message = "join needs the other members: members must hold more than the joining node."
  }
}

variable "member_identities" {
  description = "Raft member identity (spki:<sha256-hex> of the member's Raft certificate key) of every member by node number, the same on every node (raft.member_identities)."
  type        = map(string)
  default     = {}
  nullable    = false

  validation {
    condition     = alltrue([for id, identity in var.member_identities : can(regex("^[1-9][0-9]*$", id)) && can(regex("^spki:[0-9a-f]{64}$", identity))])
    error_message = "member_identities maps node numbers to identities of the form spki:<64 lower-case hex digits>."
  }

  # go-qrdb admits a member of a cluster of more than one by its identity only.
  validation {
    condition = (
      toset(keys(var.member_identities)) == toset(keys(var.members)) ||
      (length(var.member_identities) == 0 && length(var.members) <= 1)
    )
    error_message = "member_identities names the identity of every member of members, and of no other node."
  }
}

variable "raft_tls_certificate_path" {
  description = "Path on the node of its Raft certificate (raft.tls_cert_file). Set with raft_tls_private_key_path and raft_tls_ca_path; required when members holds more than one entry."
  type        = string
  default     = null

  validation {
    condition     = var.raft_tls_certificate_path == null || can(regex("^/", var.raft_tls_certificate_path))
    error_message = "raft_tls_certificate_path must be an absolute path on the node."
  }

  validation {
    condition     = var.raft_tls_certificate_path == null || var.node_id != null
    error_message = "raft_tls_certificate_path is set together with node_id."
  }

  # Without the files the daemon makes its own certificate, whose key is not
  # the identity the other members pin, so they never admit the node.
  validation {
    condition     = length(var.members) <= 1 || var.raft_tls_certificate_path != null
    error_message = "The members of a cluster of more than one need the Raft certificate, its key and the CA: set raft_tls_certificate_path, raft_tls_private_key_path and raft_tls_ca_path."
  }
}

variable "raft_tls_private_key_path" {
  description = "Path on the node of the private key of its Raft certificate (raft.tls_key_file). The module takes no key contents: the key never enters the state."
  type        = string
  default     = null

  validation {
    condition     = var.raft_tls_private_key_path == null || can(regex("^/", var.raft_tls_private_key_path))
    error_message = "raft_tls_private_key_path must be an absolute path on the node."
  }

  validation {
    condition     = (var.raft_tls_private_key_path == null) == (var.raft_tls_certificate_path == null)
    error_message = "A Raft certificate and its private key are set together."
  }
}

variable "raft_tls_ca_path" {
  description = "Path on the node of the CA certificates that sign the members' Raft certificates (raft.tls_ca_file)."
  type        = string
  default     = null

  validation {
    condition     = var.raft_tls_ca_path == null || can(regex("^/", var.raft_tls_ca_path))
    error_message = "raft_tls_ca_path must be an absolute path on the node."
  }

  validation {
    condition     = (var.raft_tls_ca_path == null) == (var.raft_tls_certificate_path == null)
    error_message = "A Raft certificate and the CA of the members' certificates are set together."
  }
}
