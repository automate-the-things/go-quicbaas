package unit

import (
	"errors"
	"io/fs"
	"testing"
)

func TestErrors_WrappingErrorsUnwrapToTheirCause(t *testing.T) {
	cause := fs.ErrNotExist
	for _, err := range []error{
		&ErrUnitLaunch{Unit: "a", Cause: cause},
		&ErrUnitExited{Unit: "a", Cause: cause},
		&ErrRestartBudgetExhausted{Unit: "a", Last: cause},
		&ErrCgroup{Path: "p", Op: "mkdir", Cause: cause},
		&ErrNotifySocket{Path: "p", Op: "bind", Cause: cause},
		&ErrNotifySend{Socket: "p", Cause: cause},
		&ErrSocketDir{Path: "p", Op: "mkdir", Cause: cause},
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
	err := &ErrDependencyCycle{Units: []string{"a", "b", "a"}}
	if got, want := err.Error(), "unit: dependency cycle: a -> b -> a"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}
