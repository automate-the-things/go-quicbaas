### Changed

- CI builds the integration node image and the test-runner image, with every integration test binary pre-built, once per run in the new `integration-image` job; each Integration shard loads them and runs `make integration-test IT_PREBUILT=1`, building no image of its own. `make integration-images` is the new target that builds both images.
