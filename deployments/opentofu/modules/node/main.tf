# The module renders text and creates nothing: it declares no provider and no
# resource. The root that calls it starts the node from the outputs.

locals {
  config_dir = "/etc/quicbaas" # the released image reads config.yaml here

  tls_supplied = var.tls_certificate_pem != null || var.tls_certificate_path != null
  ca_supplied  = var.tls_ca_pem != null || var.tls_ca_path != null

  # A supplied path is used as it is; supplied contents go to the module's path.
  certificate_path = var.tls_certificate_path != null ? var.tls_certificate_path : "${local.config_dir}/server.crt"
  private_key_path = var.tls_private_key_path != null ? var.tls_private_key_path : "${local.config_dir}/server.key"
  ca_path          = var.tls_ca_path != null ? var.tls_ca_path : "${local.config_dir}/ca.crt"

  config_yaml = templatefile("${path.module}/templates/config.yaml.tftpl", {
    host             = var.host
    sealed_bind_host = var.sealed_bind_host
    rest_port        = var.rest_port
    grpc_port        = var.grpc_port
    mcp_port         = var.mcp_port
    trust_domain     = var.trust_domain
    log_level        = var.log_level
    tls_supplied     = local.tls_supplied
    ca_supplied      = local.ca_supplied
    certificate_path = local.certificate_path
    private_key_path = local.private_key_path
    ca_path          = local.ca_path
  })

  # The files with no secret in them, by path. Null contents: not placed.
  public_contents = {
    "${local.config_dir}/config.yaml" = base64encode(local.config_yaml)
    "${local.config_dir}/server.crt"  = var.tls_certificate_pem == null ? null : base64encode(var.tls_certificate_pem)
    "${local.config_dir}/ca.crt"      = var.tls_ca_pem == null ? null : base64encode(var.tls_ca_pem)
    "${local.config_dir}/seed"        = var.seed_base64
  }

  # Sorted by port, then protocol. The docker provider reads ports back by port only (README.md).
  listeners = sort([
    format("%05d/tcp/rest", var.rest_port),
    format("%05d/udp/quic", var.rest_port),
    format("%05d/tcp/grpc", var.grpc_port),
    format("%05d/tcp/mcp", var.mcp_port),
  ])

  # The key is placed when a certificate is supplied and its key has no path.
  secret_paths = local.tls_supplied && var.tls_private_key_path == null ? [local.private_key_path] : []
}
