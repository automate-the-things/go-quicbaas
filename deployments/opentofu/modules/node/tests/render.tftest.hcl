# `tofu test` from the module's directory. The two files in tests/testdata are
# also loaded by the daemon's own configuration loader (test/buildgates), so a
# render equal to one of them is a file the daemon accepts.

variables {
  image        = "registry.example/quicbaasd:v0"
  trust_domain = "example.org"
}

run "defaults" {
  command = plan

  assert {
    condition     = output.config_yaml == file("./tests/testdata/defaults.yaml")
    error_message = "The defaults do not render tests/testdata/defaults.yaml."
  }

  assert {
    condition     = join(",", keys(output.files)) == "/etc/quicbaas/config.yaml"
    error_message = "With the defaults the configuration file is the only file."
  }

  assert {
    condition     = base64decode(output.files["/etc/quicbaas/config.yaml"].content_base64) == output.config_yaml
    error_message = "The placed configuration file is not the rendered text."
  }

  assert {
    condition     = length(output.secret_files) == 0
    error_message = "A secret file is placed though no key was supplied."
  }

  assert {
    condition     = join(",", [for p in output.ports : "${p.name}=${p.port}/${p.protocol}"]) == "rest=8080/tcp,quic=8080/udp,mcp=8888/tcp,grpc=9090/tcp"
    error_message = "The ports are not those of the four network transports."
  }

  assert {
    condition     = output.image == "registry.example/quicbaasd:v0" && output.mounts[0].target == "/data"
    error_message = "The image or the data mount is wrong."
  }
}

run "set_values_appear_in_the_file" {
  command = plan

  variables {
    grpc_port = 19090
    log_level = "debug"
  }

  assert {
    condition     = strcontains(output.config_yaml, "port: 19090\n") && strcontains(output.config_yaml, "level: \"debug\"\n")
    error_message = "A set value is not in the rendered file."
  }
}

run "supplied_certificate_and_seed" {
  command = plan

  variables {
    tls_certificate_pem = "-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\n"
    tls_private_key_pem = "-----BEGIN PLACEHOLDER-----\nno key\n-----END PLACEHOLDER-----\n"
    tls_ca_pem          = "-----BEGIN CERTIFICATE-----\nca\n-----END CERTIFICATE-----\n"
    seed_base64         = "AP/+AQ=="
  }

  assert {
    condition     = output.config_yaml == file("./tests/testdata/tls.yaml")
    error_message = "A supplied certificate does not render tests/testdata/tls.yaml."
  }

  assert {
    condition     = output.files["/etc/quicbaas/seed"].content_base64 == "AP/+AQ=="
    error_message = "The seed is not placed byte for byte."
  }

  assert {
    condition     = !contains(keys(output.files), "/etc/quicbaas/server.key") && output.secret_files["/etc/quicbaas/server.key"].mode == "0600"
    error_message = "The private key is not kept to the sensitive output."
  }
}

run "certificate_by_path" {
  command = plan

  variables {
    tls_certificate_path = "/run/certs/node.crt"
    tls_private_key_path = "/run/certs/node.key"
  }

  assert {
    condition     = strcontains(output.config_yaml, "tls_key_file: \"/run/certs/node.key\"\n") && length(output.files) == 1 && length(output.secret_files) == 0
    error_message = "A certificate given by path is not used in place."
  }
}

run "refuses_a_port_out_of_range" {
  command = plan

  variables {
    rest_port = 70000
  }

  expect_failures = [var.rest_port]
}

run "refuses_a_trust_domain_that_is_not_a_name" {
  command = plan

  variables {
    trust_domain = "spiffe://example.org"
  }

  expect_failures = [var.trust_domain]
}

run "refuses_a_certificate_without_its_key" {
  command = plan

  variables {
    tls_certificate_path = "/run/certs/node.crt"
  }

  expect_failures = [output.config_yaml]
}

# A member of a cluster of three. tests/testdata/cluster.yaml is also loaded by
# the daemon's own configuration loader (test/buildgates).

run "cluster_member" {
  command = plan

  variables {
    node_id       = 2
    deployment_id = 42
    members = {
      "1" = "node-1:63001"
      "2" = "node-2:63001"
      "3" = "node-3:63001"
    }
    member_identities = {
      "1" = "spki:a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
      "2" = "spki:b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
      "3" = "spki:c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
    }
    raft_tls_certificate_path = "/etc/quicbaas/raft/node.crt"
    raft_tls_private_key_path = "/etc/quicbaas/raft/node.key"
    raft_tls_ca_path          = "/etc/quicbaas/raft/ca.crt"
  }

  assert {
    condition     = output.config_yaml == file("./tests/testdata/cluster.yaml")
    error_message = "A cluster member does not render tests/testdata/cluster.yaml."
  }

  assert {
    condition     = join(",", keys(output.files)) == "/etc/quicbaas/config.yaml" && length(output.secret_files) == 0
    error_message = "The Raft certificate and key are paths: the module places no file for them."
  }

  assert {
    condition     = length(output.raft_ports) == 1 && output.raft_ports[0].port == 63001 && output.raft_ports[0].protocol == "udp"
    error_message = "The Raft port is not the port of the node's entry in members."
  }
}

run "no_cluster_input_renders_no_raft_block" {
  command = plan

  assert {
    condition     = !strcontains(output.config_yaml, "raft") && !strcontains(output.config_yaml, "mode:") && length(output.raft_ports) == 0
    error_message = "Without a cluster input the file has a raft block or a server mode."
  }
}

run "member_of_one" {
  command = plan

  variables {
    node_id       = 1
    deployment_id = 42
    members       = { "1" = "node-1:63001" }
  }

  assert {
    condition     = length(output.raft_ports) == 0
    error_message = "A cluster of one member has no Raft listener, but raft_ports names a port."
  }

  assert {
    condition     = strcontains(output.config_yaml, "  join: false\n") && !strcontains(output.config_yaml, "member_identities") && !strcontains(output.config_yaml, "tls_cert_file")
    error_message = "A member without identities or Raft files does not render as given."
  }
}

run "joining_member" {
  command = plan

  variables {
    node_id       = 2
    deployment_id = 42
    join          = true
    members = {
      "1" = "node-1:63001"
      "2" = "node-2:63001"
    }
    member_identities = {
      "1" = "spki:a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
      "2" = "spki:b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
    }
    raft_tls_certificate_path = "/etc/quicbaas/raft/node.crt"
    raft_tls_private_key_path = "/etc/quicbaas/raft/node.key"
    raft_tls_ca_path          = "/etc/quicbaas/raft/ca.crt"
  }

  assert {
    condition     = strcontains(output.config_yaml, "  join: true\n")
    error_message = "A node that joins a running cluster does not render raft.join."
  }
}

run "refuses_a_joining_node_without_other_members" {
  command = plan

  variables {
    node_id       = 4
    deployment_id = 42
    join          = true
    members       = { "4" = "node-4:63001" }
  }

  expect_failures = [var.join]
}

run "refuses_a_node_number_missing_from_the_members" {
  command = plan

  variables {
    node_id       = 4
    deployment_id = 42
    members = {
      "1" = "node-1:63001"
      "2" = "node-2:63001"
      "3" = "node-3:63001"
    }
    member_identities = {
      "1" = "spki:a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
      "2" = "spki:b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
      "3" = "spki:c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
    }
    raft_tls_certificate_path = "/etc/quicbaas/raft/node.crt"
    raft_tls_private_key_path = "/etc/quicbaas/raft/node.key"
    raft_tls_ca_path          = "/etc/quicbaas/raft/ca.crt"
  }

  expect_failures = [var.node_id]
}

run "refuses_a_cluster_without_raft_files" {
  command = plan

  variables {
    node_id       = 1
    deployment_id = 42
    members = {
      "1" = "node-1:63001"
      "2" = "node-2:63001"
    }
    member_identities = {
      "1" = "spki:a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
      "2" = "spki:b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
    }
  }

  expect_failures = [var.raft_tls_certificate_path]
}

run "refuses_a_raft_certificate_without_its_key" {
  command = plan

  variables {
    node_id                   = 1
    deployment_id             = 42
    members                   = { "1" = "node-1:63001" }
    raft_tls_certificate_path = "/etc/quicbaas/raft/node.crt"
    raft_tls_ca_path          = "/etc/quicbaas/raft/ca.crt"
  }

  expect_failures = [var.raft_tls_private_key_path]
}

run "refuses_members_without_their_identities" {
  command = plan

  variables {
    node_id       = 1
    deployment_id = 42
    members = {
      "1" = "node-1:63001"
      "2" = "node-2:63001"
    }
    member_identities         = { "1" = "spki:a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1" }
    raft_tls_certificate_path = "/etc/quicbaas/raft/node.crt"
    raft_tls_private_key_path = "/etc/quicbaas/raft/node.key"
    raft_tls_ca_path          = "/etc/quicbaas/raft/ca.crt"
  }

  expect_failures = [var.member_identities]
}

run "refuses_a_member_without_a_node_number" {
  command = plan

  variables {
    members = { "1" = "node-1:63001" }
  }

  expect_failures = [var.node_id]
}

run "refuses_a_member_with_port_zero" {
  command = plan

  variables {
    node_id       = 1
    deployment_id = 42
    members       = { "1" = "node-1:0" }
  }

  expect_failures = [var.members]
}

run "refuses_a_member_with_a_port_above_the_range" {
  command = plan

  variables {
    node_id       = 1
    deployment_id = 42
    members       = { "1" = "node-1:65536" }
  }

  expect_failures = [var.members]
}

run "member_with_the_highest_port" {
  command = plan

  variables {
    node_id       = 1
    deployment_id = 42
    members       = { "1" = "node-1:65535" }
  }

  assert {
    condition     = strcontains(output.config_yaml, "  raft_address: \"node-1:65535\"\n")
    error_message = "The highest port does not render as given."
  }
}
