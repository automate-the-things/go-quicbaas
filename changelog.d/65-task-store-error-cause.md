### Fixed

- A task store backend failure keeps the key-value store's error as its
  cause. `TaskStoreError` gains `Cause`, and `errors.Is` and `errors.As` reach
  both `ErrTaskStoreBackend` and the cause; `TaskStoreError.Unwrap` now returns
  `[]error`, so `errors.Unwrap` returns nil for it (#65).
