### Fixed

- **A service manifest with configuration no launch accepts is refused at
  deploy (go-quicbaas#3538).** An environment name that starts with `#` or
  holds a space or a control character, a literal value with a line break or
  a NUL byte, a parameter path that is not in the store's form (`web/conf`,
  `/web/conf/`, `/web/../conf`), and a `parameters` volume whose mount path is
  `/`, is not clean, holds a comma, a double quote or a line break, or repeats
  another one's are now an invalid manifest. Before, the service was stored
  and its grants were issued, and its launch then failed.
