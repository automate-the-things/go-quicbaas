### Added

- The Go SDK package `sdk/go/unit` lets a unit report to its node agent: `Notify` sends readiness, status and stopping, `WatchdogInterval` reads the interval the node set, and `KeepAlive` reports within it until its context ends (#3366)
