### Fixed

- KMS `DeleteKey` now reports what it does: the key is destroyed at once, so the reply says `deleted` with the present time, where it used to say `pending_deletion` with a date 7 to 30 days away. A request with `pending_window_days` other than 0 is refused with "not implemented" (HTTP 501, gRPC `Unimplemented`) and the key is kept, until a real recovery window exists. The Go SDK's REST and MCP transports now send a requested window instead of dropping it, and `quicbaas kms key delete` no longer asks for one. (#4206)
