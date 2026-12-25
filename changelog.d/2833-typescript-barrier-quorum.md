### Changed

- Breaking: the TypeScript SDK drives the barrier through the holder quorum
  (go-quicbaas#2833). `barrier.unsealWithShare`, `barrier.unsealWithShares`,
  `barrier.rekey`, `barrier.recoverWithKeys` and `barrier.generateRootToken`
  are removed with their request and response types, because the server no
  longer has their routes. `barrier.quorumBegin` and `barrier.quorumSubmit`
  replace them. `quorumSubmit` carries a share, so it rejects with
  `BarrierShareRequiresTLSError` on an endpoint that is not `https://`.
