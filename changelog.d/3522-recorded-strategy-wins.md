### Fixed

- `seal.strategy: auto` chooses a seal strategy only at the first start; afterwards the strategy the barrier was initialized with decides, and a node whose recorded strategy is missing stays sealed with an error that names it (#3522).
