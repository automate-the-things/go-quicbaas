### Removed

- **The trusted-firmware device KMS backend `avr` (#3433).** go-xkms
  v0.67.0-alpha removed its AVR backend, and QuicBaaS follows it: the `avr`
  backend type, the `kms.avr` block (`device`, `baud`, `key_cn`,
  `request_timeout`) and quicbaasd's serial transport for it are gone, along
  with the Go SDK's `KMSBackendAVR` and `KMSAVRConfig`. A `kms.backend` or
  `crypto.backend` of `avr` is now refused as an unknown backend.
