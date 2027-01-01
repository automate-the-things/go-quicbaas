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

run "refuses_a_certificate_path_with_a_space" {
  command = plan

  variables {
    tls_certificate_path = "/run/my certs/node.crt"
    tls_private_key_path = "/run/certs/node.key"
  }

  expect_failures = [var.tls_certificate_path]
}

run "refuses_a_private_key_path_with_a_colon" {
  command = plan

  variables {
    tls_certificate_path = "/run/certs/node.crt"
    tls_private_key_path = "/run/certs:old/node.key"
  }

  expect_failures = [var.tls_private_key_path]
}

run "refuses_a_ca_path_with_a_space" {
  command = plan

  variables {
    tls_certificate_path = "/run/certs/node.crt"
    tls_private_key_path = "/run/certs/node.key"
    tls_ca_path          = "/run/my certs/ca.crt"
  }

  expect_failures = [var.tls_ca_path]
}

run "refuses_a_certificate_with_a_key_behind_it" {
  command = plan

  variables {
    tls_certificate_pem  = "-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\nPRIVATE KEY placeholder\n"
    tls_private_key_path = "/run/certs/node.key"
  }

  expect_failures = [var.tls_certificate_pem]
}

run "refuses_a_ca_text_with_a_key_behind_it" {
  command = plan

  variables {
    tls_certificate_path = "/run/certs/node.crt"
    tls_private_key_path = "/run/certs/node.key"
    tls_ca_pem           = "-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\nPRIVATE KEY placeholder\n"
  }

  expect_failures = [var.tls_ca_pem]
}

# The cloud-init user data and the host's unit.

run "cloud_init_user_data_defaults" {
  command = plan

  assert {
    condition     = output.cloud_init_user_data == file("./tests/testdata/cloud-init.yaml")
    error_message = "The defaults do not render tests/testdata/cloud-init.yaml."
  }

  assert {
    condition = alltrue(concat(
      [for m in output.mounts : strcontains(output.cloud_init_user_data, "--volume quicbaas-${m.name}:${m.target} ")],
      [for p in output.ports : strcontains(output.cloud_init_user_data, "--publish ${p.port}:${p.port}/${p.protocol}")],
    ))
    error_message = "The unit's arguments do not carry every mount and port of the module."
  }

  assert {
    condition     = !strcontains(output.cloud_init_user_data, "--device")
    error_message = "A device is passed though tpm_device is not set."
  }
}

run "cloud_init_passes_the_named_tpm_device" {
  command = plan

  variables {
    tpm_device = "/dev/tpmrm0"
  }

  assert {
    condition     = strcontains(output.cloud_init_user_data, " --device /dev/tpmrm0\n")
    error_message = "The TPM device named by tpm_device is not passed into the container."
  }
}

run "cloud_init_installs_no_package_for_an_empty_list" {
  command = plan

  variables {
    container_engine_packages = []
  }

  assert {
    condition     = !strcontains(output.cloud_init_user_data, "packages:")
    error_message = "An empty container_engine_packages still installs packages."
  }
}

run "cloud_init_mounts_a_key_given_by_path" {
  command = plan

  variables {
    tls_certificate_pem  = "-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\n"
    tls_private_key_path = "/run/certs/node.key"
  }

  assert {
    condition     = strcontains(output.cloud_init_user_data, "--volume /run/certs/node.key:/run/certs/node.key:ro") && !strcontains(output.cloud_init_user_data, "server.key")
    error_message = "A key given by path is not mounted, or the user data names a placed key."
  }
}

run "cloud_init_user_data_is_null_with_a_key_by_contents" {
  command = plan

  variables {
    tls_certificate_pem = "-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\n"
    tls_private_key_pem = "-----BEGIN PLACEHOLDER-----\nno key\n-----END PLACEHOLDER-----\n"
  }

  assert {
    condition     = output.cloud_init_user_data == null
    error_message = "With tls_private_key_pem set the user data is rendered, and the host would start with a certificate and no key."
  }

  assert {
    condition     = !issensitive(output.cloud_init_user_data)
    error_message = "With tls_private_key_pem set the user data output is sensitive."
  }

  assert {
    condition     = output.secret_files["/etc/quicbaas/server.key"].mode == "0600"
    error_message = "The other outputs of a call that sets tls_private_key_pem are not rendered."
  }
}

run "cloud_init_user_data_with_a_key_by_path" {
  command = plan

  variables {
    tls_certificate_pem  = "-----BEGIN CERTIFICATE-----\ncert\n-----END CERTIFICATE-----\n"
    tls_private_key_path = "/run/certs/node.key"
  }

  assert {
    condition     = output.cloud_init_user_data != null && strcontains(output.cloud_init_user_data, "/etc/quicbaas/server.crt")
    error_message = "With the key given by path the user data is not rendered."
  }

  assert {
    condition     = !issensitive(output.cloud_init_user_data)
    error_message = "With the key given by path the user data output is sensitive."
  }
}
