### Fixed

- A cluster node with an unknown `discovery.type` now refuses to start, and the error names the accepted values. It used to run as `static` and find no peers (#4267).
- `HybridSearch` and `SearchByMetadata` of the vector service now work over gRPC. They used to answer `Unimplemented` (#4267).
- Over gRPC, `HybridSearch` and `SearchByMetadata` refuse a filter they cannot apply with `InvalidArgument`: an operator other than equality, a list in `values`, a `filter_expression`, an empty key, the same key twice, and a `filter_operator` other than `AND`. They used to ignore it and answer another question (#4267).
- A vector stored under a text ID now comes back under that ID also without `include_metadata`. It used to come back under its internal number (#4267).
- `HybridSearch` over gRPC refuses a `reranking_algorithm` other than `none`, as no reranking exists. It used to answer `reranking_applied: true` (#4267).
- `HybridSearch` returns metadata only with `include_metadata` (#4267).
- The `total_count` of `SearchByMetadata` and of a vector list is the number of all matches. It used to be the number of results on the page (#4267).
- The pages of `SearchByMetadata` continue: `next_cursor` is the offset of the next page, to send back as `offset`, and is empty on the last page. Results come in the order of the vector IDs, so the pages neither repeat nor miss a match while no matching vector is added or removed between them. The cursor used to be always empty, and the order of a filtered search was not fixed (#4267).
- `ListVectors` over gRPC continues from its `page_token` and refuses one that is not valid with `InvalidArgument`. It used to ignore the token and return the first page. A vector list over REST has no `next_page_token` after a full last page (#4267).
- `SearchByMetadata` over gRPC and the embedded client returns up to 10000 results a page and refuses a larger `limit`. It used to cut a limit above 1000 to 1000 without an error. REST still cuts it to 1000 (#4267).
- The help of `quicbaasd node` names the setting that gives a cluster its members: `QUICBAAS_RAFT_JOIN_ADDRESSES`, with one `id=host:port` entry for each member. It used to name `--join-addresses`, which adds no member (#4267).
