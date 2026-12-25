### Fixed

- **A certificate's issuer chain is checked by signature (go-quicbaas#1661).** Before, the issuers were found by common name alone, so a certificate of a replaced CA got the new CA of the same name as its issuer, and a certificate with the common name of its issuer got an empty chain. Now every link of a returned chain is verified by signature, and a certificate of a replaced CA gets an issuer-not-found error when the old CA certificate is no longer held.
