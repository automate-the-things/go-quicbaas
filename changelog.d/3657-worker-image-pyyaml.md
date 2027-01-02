### Changed

- The Software Factory worker image installs Debian's `python3-yaml`, and its build fails if `python3 -c 'import yaml'` fails: the template's build-gate tests import yaml (#3657).
