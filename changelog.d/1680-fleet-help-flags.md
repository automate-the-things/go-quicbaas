### Fixed

- The help of `quicbaas fleet serve --allowed-mount-root` says what the mount
  policy admits without the flag: the requesting tenant's own workspaces under
  the projects root and the signing sockets the agent relays (#1680).
- The help of `quicbaas fleet placement declare --actuate` says what the flag
  does today: it changes the disposition the drift report gives, and no work
  moves because the server does not run the actuator (#1680).
- The help of `--openvino-url` and `--vllm-url` says that `--backends` selects
  the backend, and `--ollama-url` names both backends that use it (#1680).
- The help of `--image-map`, `--image-registry` and `--auto-pull`, and the
  fleet node's sample environment, say which key the map takes, which images
  get the registry prefix and which images are pulled at startup (#1680).
- The `fleet serve` flag table in the fleet CLI guide says the same (#1680).
