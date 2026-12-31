### Fixed

- **First boot under seal.strategy auto follows the TPM the node selected
  (go-quicbaas#3522).** A system barrier the TPM left sealed is now refused.
  Before, first boot tried to initialize that barrier with the operator's
  passphrase.
