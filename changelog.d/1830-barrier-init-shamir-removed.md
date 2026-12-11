### Removed

- The system Shamir initialise surface is removed: the `quicbaas barrier init-shamir` CLI verb, its REST routes, the gRPC `BarrierShamirInitialize` RPC and its request message, the MCP tool and the TypeScript SDK's `initializeShamir`. Shamir initialisation runs during `quicbaasd init --barrier-strategy shamir`. The Go SDK's `BarrierInitializeShamir` stays and answers `CodeUnimplemented` (#1830).
