### Fixed

- The secret scan of the worker images' layers reads every file, whatever mode a layer gives its folder. A folder of mode 0644 stopped the scan with a permission error and one of mode 0555 could not be removed afterwards, so the worker image workflow failed and published nothing. Both worker image workflows now give their own user access to the unpacked copy of each layer; the modes in the image do not change (#4769).
