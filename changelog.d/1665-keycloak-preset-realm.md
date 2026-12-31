### Fixed

- `quicbaas iam provider create` and `provider operator` with `--provider keycloak` use the realm that `--domain` names: `keycloak.example.com/realms/myrealm` gives the issuer `https://keycloak.example.com/realms/myrealm`, and a server alone keeps the realm `master`. A trailing slash is dropped, and a domain with no realm name after `/realms`, or with text after the realm name, is refused (#1665).
