//go:build !race && !integration

package server

// raceEnabled reports whether the test binary was built with the race detector.
const raceEnabled = false
