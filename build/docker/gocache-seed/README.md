# Empty Go build cache seed

The integration image builds (`build/docker/devcontainer/Dockerfile` and
`test/integration/Dockerfile`) start their Go build cache from a build context
named `gocache`. The `IT_GOCACHE_DIR` variable names the directory passed as
that context. This directory is its default, in the Makefile and in the compose
files `build/docker/devcontainer/compose.yaml` and
`test/integration/docker-compose.integration.yml`, so a build that sets nothing
starts with an empty cache.

To start from a saved cache, export one and pass it to a later build:

```bash
make it-image-gocache IT_GOCACHE_OUT=/path/to/cache
make docker-build-integration-image IT_GOCACHE_DIR=/path/to/cache
```

The cache holds compile results only; the binaries are always built from the
sources of the build at hand.

Keep nothing here but this file. A test in `test/buildgates` fails if there is
anything else.
