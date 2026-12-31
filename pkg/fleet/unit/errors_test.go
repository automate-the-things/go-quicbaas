package unit

import (
	"errors"
	"io/fs"
	"testing"
)

func TestErrors_WrappingErrorsUnwrapToTheirCause(t *testing.T) {
	cause := fs.ErrNotExist
	for _, err := range []error{
		&UnitLaunchError{Unit: "a", Cause: cause},
		&ChildStepError{Step: "a", Cause: cause},
		&ExitHookError{Unit: "a", Cause: cause},
		&UnitExitedError{Unit: "a", Cause: cause},
		&RestartBudgetExhaustedError{Unit: "a", Last: cause},
		&CgroupError{Path: "p", Op: "mkdir", Cause: cause},
		&NotifySocketError{Path: "p", Op: "bind", Cause: cause},
		&NotifySendError{Socket: "p", Cause: cause},
		&SocketDirError{Path: "p", Op: "mkdir", Cause: cause},
	} {
		if !errors.Is(err, cause) {
			t.Errorf("%T does not unwrap to its cause", err)
		}
		if err.Error() == "" {
			t.Errorf("%T has an empty message", err)
		}
	}
}

func TestErrors_DependencyCycleNamesItsUnits(t *testing.T) {
	err := &DependencyCycleError{Units: []string{"a", "b", "a"}}
	if got, want := err.Error(), "unit: dependency cycle: a -> b -> a"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}
