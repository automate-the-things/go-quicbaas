- config: `seal.mode`, `seal.preference_order`, `seal.recovery_enabled`,
  `seal.recovery_threshold`, `seal.recovery_total` and
  `crypto.subsystems.barrier_aead` are removed. Nothing read them; a config file
  that still sets one loads as before (#1650).
