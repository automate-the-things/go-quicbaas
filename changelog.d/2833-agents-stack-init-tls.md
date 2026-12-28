### Fixed

- `make integration-test-agents` now starts its node from an empty volume
  (#2833). A test compose override builds the integration node image, whose
  entrypoint initialises the barrier with the harness test passphrase; the
  target then unseals it over the API. The node runs standalone with a test
  configuration and the fixture certificates, its health check calls the curl
  its image installs, and the suite and the agent containers reach it over
  https with the fixture CA checked. The agents compose file for manual use
  and the product image are unchanged. The test override carries the seal
  settings of the agents stack, and the suite is given the fixture
  administrator's certificate and key as issued on the host.
