### Changed

- The secure-analyzer self-test runs as three CI legs (planted, hardware, clean), one `make secure-analyzer-self-test-<stage>` target each, and its hardware-unit proof runs only `make secure-analyzer-integration`, whose five unit passes over an unchanged tree already run in their own legs.
