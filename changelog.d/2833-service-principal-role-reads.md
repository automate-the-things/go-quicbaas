### Fixed

- Role reads made for a signed-in user run in that user's tenant on the node's in-process role service, no longer as the platform's service principal, which go-qrdb refuses outside the system tenant (#2833).
