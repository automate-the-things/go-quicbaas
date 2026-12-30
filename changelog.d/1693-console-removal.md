### Removed

- The web console's sources, build and tests left this repository (#1693).
  They now live in automate-the-things/quicbaas-console. The Makefile targets
  `build-frontend`, `build-ui`, `install-frontend`, `test-frontend`,
  `test-e2e`, `test-e2e-acp`, `test-e2e-live`, `test-e2e-docker`,
  `test-e2e-acp-docker`, `e2e-test`, `integration-test-gui` and `dev-gui` are
  gone, along with the Playwright and Docker e2e suites, the CI frontend test
  step, the toolchain image's frontend npm seed and `cmd/quicbaas/wails.json`.
  The Go embedding and serving code (`cmd/quicbaas/gui_desktop.go`,
  `pkg/api/rest/ui/embed.go`), the `desktop`, `production`, `webkit2_41` and
  `rest` build tags and `make build-cli` stay. Each embed directory
  (`cmd/quicbaas/frontend/dist`, `pkg/api/rest/ui/dist`) holds a placeholder
  `index.html`: copy the console's `dist/` into both before a release build.
