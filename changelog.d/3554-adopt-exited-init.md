### Fixed

- Adopting a container an earlier agent process left refuses one whose init has exited but is not reaped yet, and the adoption and the reclaim of leftover containers no longer overlap (#3554).
