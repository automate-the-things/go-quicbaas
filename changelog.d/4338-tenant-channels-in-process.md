### Fixed

- A caller inside the process that carries an identity of one tenant is refused when it creates a task, starts a job, publishes an event or lists the fleet nodes for another tenant. Such a caller was taken for a background job when its request had no tenant bound (#4338).
- A broadcast that names no channel reaches only the clients that belong to no tenant. It went to the subscribers of every tenant (#4338).
- The deduplication statistics of a channel the caller does not have are refused as not found, with deduplication on and off. They were answered with zero counts (#4338).
