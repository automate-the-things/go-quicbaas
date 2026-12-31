package unit

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unitreport"
)

// A unit over its budget is reported with its state, its last exit and its
// restart count, beside the units that run, in the order of their names.
func TestSupervisor_ReportsNamesAUnitOverItsBudget(t *testing.T) {
	down := fakeUnit("web")
	down.Class = "job"
	launcher := newFakeLauncher()
	s, clock, fake := fakeNode(t, Config{
		Units:         []Definition{down, fakeUnit("db"), fakeUnit("cache")},
		RestartBudget: 1,
		Launchers:     map[string]Launcher{"job": launcher},
	})
	for _, name := range []string{"web", "db"} {
		require.NoError(t, s.Start(testCtx(t), name))
	}
	fake.next(t, "db")
	launcher.next(t, "web").exit(errFakeCrash)
	clock.fire(t, testBackoff)
	launcher.next(t, "web").exit(errFakeCrash)
	awaitState(t, s, "web", Exhausted)

	cause := (&UnitExitedError{Unit: "web", Cause: errFakeCrash}).Error()
	assert.Equal(t, []unitreport.Report{
		{Unit: "cache", State: "stopped"},
		{Unit: "db", State: "running"},
		{
			Unit: "web", Class: "job", State: "exhausted", Restarts: 1,
			LastExit: &unitreport.Exit{PID: os.Getpid(), Cause: cause, At: clock.Now()},
		},
	}, s.Reports())

	require.NoError(t, s.Stop(testCtx(t), "db"))
	exit := s.Reports()[1].LastExit
	require.NotNil(t, exit)
	assert.Empty(t, exit.Cause, "a unit that was asked to stop has no cause")
}

func TestSupervisor_ReportsOfANodeWithoutUnitsIsEmpty(t *testing.T) {
	s, _, _ := fakeNode(t, Config{})
	reports := s.Reports()
	assert.NotNil(t, reports)
	assert.Empty(t, reports)
}

// The texts of a report are valid UTF-8 of at most maxReportText bytes.
func TestSupervisor_ReportsCutsItsTexts(t *testing.T) {
	long := errors.New(strings.Repeat("é", maxReportText))
	hook := errors.New("bad \xff byte")
	s, _, launcher := fakeNode(t, Config{
		Units:    []Definition{fakeUnit("a")},
		ExitHook: func(context.Context, Exit) error { return hook },
	})
	require.NoError(t, s.Start(testCtx(t), "a"))
	launcher.next(t, "a").exit(long)
	awaitState(t, s, "a", Backoff)

	report := s.Reports()[0]
	require.NotNil(t, report.LastExit)
	whole := (&UnitExitedError{Unit: "a", Cause: long}).Error()
	assert.True(t, strings.HasPrefix(whole, report.LastExit.Cause))
	assert.True(t, utf8.ValidString(report.LastExit.Cause))
	assert.LessOrEqual(t, len(report.LastExit.Cause), maxReportText)
	assert.Contains(t, report.ExitHookError, "bad \uFFFD byte")
}

func TestReportText(t *testing.T) {
	fill := strings.Repeat("a", maxReportText-1)
	for name, tc := range map[string]struct{ in, want string }{
		"short":                    {"exit status 1", "exit status 1"},
		"exactly the bound":        {fill + "b", fill + "b"},
		"one byte over":            {fill + "bc", fill + "b"},
		"a rune across the bound":  {fill + "é", fill},
		"invalid":                  {"a\xffb", "a\uFFFDb"},
		"invalid across the bound": {fill + "\xff", fill},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, reportText(errors.New(tc.in)))
		})
	}
	assert.Empty(t, reportText(nil))
}

// The errors a caller has to tell apart answer for their class, and stay
// what they were.
func TestErrors_AnswerForTheirReportClass(t *testing.T) {
	cause := errors.New("cause")
	for _, tc := range []struct {
		err              error
		unknown, refused bool
	}{
		{err: &UnknownUnitError{Unit: "a"}, unknown: true},
		{err: &DependencyNotReadyError{Unit: "a", Dependency: "b", Cause: cause}, refused: true},
		{err: &SupervisorStoppedError{}, refused: true},
		{err: &RestartBudgetExhaustedError{Unit: "a", Last: cause}, refused: true},
		{err: &DependencyCycleError{Units: []string{"a", "a"}}, refused: true},
		{err: &UnitLaunchError{Unit: "a", Cause: cause}},
		{err: &UnitTeardownError{Unit: "a", Cause: cause}},
	} {
		assert.Equal(t, tc.unknown, errors.Is(tc.err, unitreport.ErrUnknownUnit), "%T", tc.err)
		assert.Equal(t, tc.refused, errors.Is(tc.err, unitreport.ErrRefused), "%T", tc.err)
		if errors.Unwrap(tc.err) != nil {
			assert.ErrorIs(t, tc.err, cause, "%T", tc.err)
		}
	}
}
