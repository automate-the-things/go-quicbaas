### Fixed

- The TypeScript SDK's `TenantBarrierInitResponse` matches the share-free answer the server sends for a tenant Shamir initialization: it drops the never-sent `shares` field and gains `share_count` (#1888).
