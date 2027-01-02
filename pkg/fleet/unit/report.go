package unit

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unitreport"
)

// maxReportText is the most bytes of one error text that Reports returns.
const maxReportText = 256

// Exit is how one launch of a unit ended.
type Exit struct {
	// Unit and Class name the unit.
	Unit  string
	Class string
	// PID is the process that ended, zero when the launch started none.
	PID int
	// Cause is why the launch ended: a UnitExitedError, a
	// WatchdogMissedError, or why the unit did not start or become ready.
	// Nil means the supervisor was asked to stop the unit.
	Cause error
	// At is when the launch ended.
	At time.Time
}

// Report is what the supervisor knows about one unit.
type Report struct {
	State State
	// LastExit is how the unit's last launch ended, nil when none has. It is
	// kept while the unit runs again.
	LastExit *Exit
	// Restarts is how many times the supervisor has launched the unit again
	// by itself since the unit was added. A Start is not counted and does
	// not reset it, unlike the restart budget.
	Restarts int
	// ExitHookError is the ExitHookError of the unit's last exit hook, nil
	// when that hook succeeded or none has ended.
	ExitHookError error
}

// Report returns a unit's state, its last exit and its restart count, all
// read at one moment.
func (s *Supervisor) Report(name string) (Report, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.units[name]
	if !ok {
		return Report{}, &UnknownUnitError{Unit: name}
	}
	report := Report{State: u.state, Restarts: u.relaunches, ExitHookError: u.hookErr}
	if u.lastExit != nil {
		exit := *u.lastExit
		report.LastExit = &exit
	}
	return report, nil
}

// Reports returns the report of every unit of the node, sorted by name, all
// read at one moment.
func (s *Supervisor) Reports() []unitreport.Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	reports := make([]unitreport.Report, 0, len(s.units))
	for name, u := range s.units {
		report := unitreport.Report{
			Unit:          name,
			Class:         u.def.Class,
			State:         u.state.String(),
			Restarts:      u.relaunches,
			ExitHookError: reportText(u.hookErr),
		}
		if u.lastExit != nil {
			report.LastExit = &unitreport.Exit{
				PID:   u.lastExit.PID,
				Cause: reportText(u.lastExit.Cause),
				At:    u.lastExit.At,
			}
		}
		reports = append(reports, report)
	}
	slices.SortFunc(reports, func(a, b unitreport.Report) int { return strings.Compare(a.Unit, b.Unit) })
	return reports
}

// reportText is err's message as valid UTF-8, cut at maxReportText bytes on a
// rune boundary; empty for a nil error.
func reportText(err error) string {
	if err == nil {
		return ""
	}
	text := strings.ToValidUTF8(err.Error(), string(utf8.RuneError))
	if len(text) <= maxReportText {
		return text
	}
	end := maxReportText
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

// noteExit records how a launch of u ended. ctx is the run's: a launch that
// ended because the run was stopped has no cause.
func (s *Supervisor) noteExit(ctx context.Context, u *supervised, pid int, cause error) Exit {
	if ctx.Err() != nil && errors.Is(cause, ctx.Err()) {
		cause = nil
	}
	exit := Exit{Unit: u.def.Name, Class: u.def.Class, PID: pid, Cause: cause, At: s.cfg.Clock.Now()}
	s.mu.Lock()
	defer s.mu.Unlock()
	u.lastExit = &exit
	return exit
}

// noteRelaunch counts a launch the supervisor makes by itself.
func (s *Supervisor) noteRelaunch(u *supervised) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u.relaunches++
}
