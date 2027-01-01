package unit

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// lastStepsEnv makes this test binary run the steps that need no right, on
// the config and the status pipe of the child step.
const lastStepsEnv = "UNIT_LAST_STEPS"

// TestMain runs the last steps in place of the tests where runLastSteps
// started this binary.
func TestMain(m *testing.M) {
	if os.Getenv(lastStepsEnv) != "" {
		fmt.Fprintln(os.Stderr, lastSteps())
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// lastSteps becomes the program of the config, or returns why it did not.
func lastSteps() error {
	runtime.LockOSThread()
	st := &childState{status: os.NewFile(childStatusFD, "status")}
	unix.CloseOnExec(childStatusFD)
	if err := json.NewDecoder(os.NewFile(childConfigFD, "config")).Decode(&st.cfg); err != nil {
		return err
	}
	step, err := runSteps([]childStep{
		{"file limit", restoreFileLimit}, {"parent-death signal", followParent},
		{"no new privileges", refuseNewPrivileges}, {"program", startProgram},
	}, st)
	return fmt.Errorf("%s: %w", step, err)
}
