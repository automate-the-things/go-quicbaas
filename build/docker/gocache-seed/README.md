# Empty Go build cache seed

The integration image builds (`build/docker/devcontainer/Dockerfile` and
`test/integration/Dockerfile`) start their Go build cache from the `gocache`
build context (#3481). The Makefile passes `IT_GOCACHE_DIR` as that context;
this directory is its default, so a build with no saved cache starts empty.
CI restores the hosted Go cache main saved into a directory of its own and
passes that instead. Keep this directory free of anything but this file.
