### Fixed

- A cluster node with an unknown `discovery.type` now refuses to start, and the error names the accepted values. It used to run as `static` and find no peers (#4267).
- `HybridSearch` and `SearchByMetadata` of the vector service now work over gRPC. They used to answer `Unimplemented` (#4267).
- Over gRPC, `HybridSearch` and `SearchByMetadata` refuse a filter they cannot apply with `InvalidArgument`: an operator other than equality, a list in `values`, a `filter_expression`, an empty key, the same key twice, and a `filter_operator` other than `AND`. They used to ignore it and answer another question (#4267).
- A vector stored under a text ID now comes back under that ID also without `include_metadata`. It used to come back under its internal number (#4267).
- `HybridSearch` over gRPC refuses a `reranking_algorithm` other than `none`, as no reranking exists. It used to answer `reranking_applied: true` (#4267).
- `HybridSearch` returns metadata only with `include_metadata` (#4267).
