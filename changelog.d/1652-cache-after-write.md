### Fixed

- An eventually consistent read returns the new value after a batch put, a batch delete or a transaction: these writes now drop the cached value of every key they wrote, also when the write reports an error. A put or a delete that reports an error drops its cached key too, and a read or a put that overlaps another write of the key no longer puts an older value back in the cache (#1652).
