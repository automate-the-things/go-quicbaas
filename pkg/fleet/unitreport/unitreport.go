// Package unitreport is what a node agent says about the units it supervises.
// It holds no supervision and imports only the standard library, so the agent
// can name a report and its refusals on platforms that run no units.
package unitreport

import (
	"errors"
	"time"
)

var (
	// ErrUnknownUnit is the class of an error about a unit the node does not
	// have.
	ErrUnknownUnit = errors.New("unit: unknown unit")
	// ErrRefused is the class of an error about a request the node's present
	// state does not allow: a dependency that is not ready, a restart budget
	// that is spent, a dependency cycle, a supervisor that has stopped.
	ErrRefused = errors.New("unit: request refused")
)

// Report is the state of one unit.
type Report struct {
	Unit  string `json:"unit"`
	Class string `json:"class,omitempty"`
	// State is stopped, starting, running, backoff, exhausted or failed.
	State string `json:"state"`
	// Restarts is how many times the supervisor has launched the unit again
	// by itself.
	Restarts int `json:"restarts"`
	// LastExit is how the unit's last launch ended, nil when none has. It is
	// kept while the unit runs again.
	LastExit *Exit `json:"last_exit,omitempty"`
	// ExitHookError is why the unit's last exit hook failed, empty when it
	// did not.
	ExitHookError string `json:"exit_hook_error,omitempty"`
}

// Exit is how one launch of a unit ended.
type Exit struct {
	// PID is the process that ended, zero when the launch started none.
	PID int `json:"pid"`
	// Cause is why the launch ended, empty when the unit was asked to stop.
	Cause string    `json:"cause,omitempty"`
	At    time.Time `json:"at"`
}
