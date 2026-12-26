### Changed

- Vector calls run as the caller who made them, so they now need the caller's own go-qrdb vector permission, in the caller's own tenant. The load of the indexes at start and the index of the retrieval service stay the platform's own work, and the platform's service principal holds only the vector permissions these two need (#2833).
