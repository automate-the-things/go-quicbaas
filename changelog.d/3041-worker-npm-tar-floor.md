### Security

- The worker image floors npm's bundled tar at 8.0.2 through NPM_BUNDLED_DEPENDENCY_FLOORS, clearing the 17 HIGH findings the image scan reported in tar 7.5.22; a floor may now cross npm's own major, and the image probe has npm pack and install a tarball offline (#3041).
