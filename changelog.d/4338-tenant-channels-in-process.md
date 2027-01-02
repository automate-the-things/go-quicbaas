### Fixed

- A caller inside the process is refused when it creates a task, starts a job, publishes an event or lists the fleet nodes for another tenant, also when its context carries only an identity or an authenticated subject. Such a caller was taken for a background job (#4338).
- A caller whose request names its own tenant is refused when its context routes the store to another tenant. The record was written into the store of that other tenant (#4338).
- A job start checks the caller also when it names a task or no project. Only a start with a project and without a task was checked (#4338).
- A client of the notification hub that belongs to one tenant is refused a channel of another tenant and keeps its earlier subscriptions. It could hold channels of both (#4338).
- A broadcast that names no channel reaches only the clients that belong to no tenant. It went to the subscribers of every tenant (#4338).
- The deduplication statistics of a channel the caller does not have are refused as not found, with deduplication on and off. They were answered with zero counts (#4338).
- A channel that existed before the messaging service stopped is not found after the service starts again. It was answered from remembered metadata (#4338).
- Concurrent reads of the same channel or of its deduplication statistics no longer write to a shared value (#4338).
- The gRPC call for deduplication statistics answers not found when the channel is deleted while the call runs. It answered with an internal error (#4338).
