package unit

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// confinedUnit is a complete definition of a unit that runs this test binary
// confined. In a test process it cannot start.
func confinedUnit(t *testing.T) Definition {
	t.Helper()
	program, err := os.Open(os.Args[0])
	require.NoError(t, err)
	t.Cleanup(func() { _ = program.Close() })
	return Definition{
		Name:    "confined",
		Command: "/opt/unit",
		Args:    []string{"arg"},
		Env:     []string{"A=1", "A=2"},
		User:    &Identity{UID: 1234, GID: 2345},
		Confinement: &Confinement{
			Program:      program,
			Capabilities: []string{"CAP_NET_BIND_SERVICE", "NET_BIND_SERVICE", "BPF"},
			Seccomp:      &specs.LinuxSeccomp{DefaultAction: specs.ActAllow},
		},
	}
}

func TestChild_OrderOfSteps(t *testing.T) {
	var names []string
	for _, step := range childSteps {
		names = append(names, step.name)
	}
	assert.Equal(t, []string{
		"network", "view", "file limit", "capability bounding set", "user and group", "capabilities",
		"parent-death signal", "no new privileges", "seccomp filter and program",
	}, names)

	var ran []string
	record := func(name string) childStep {
		return childStep{name, func(*childState) error { ran = append(ran, name); return nil }}
	}
	step, err := runSteps([]childStep{record("a"), record("b"), record("c")}, &childState{})
	assert.Equal(t, []string{"a", "b", "c"}, ran)
	assert.Empty(t, step)
	assert.Error(t, err, "the last step does not return")
}

func TestChild_AFailedStepStartsNothing(t *testing.T) {
	for failing := range childSteps {
		var ran []string
		steps := make([]childStep, len(childSteps))
		for i, step := range childSteps {
			steps[i] = childStep{step.name, func(*childState) error {
				ran = append(ran, step.name)
				if i == failing {
					return unix.EPERM
				}
				return nil
			}}
		}
		name, err := runSteps(steps, &childState{})
		require.ErrorIs(t, err, unix.EPERM)
		assert.Equal(t, childSteps[failing].name, name)
		assert.Len(t, ran, failing+1, "steps after the one that failed")
	}
}

func TestChild_ReportsReachTheLauncher(t *testing.T) {
	for name, tc := range map[string]struct {
		report, step, says string
		cause              error
	}{
		"became the program": {report: `{"Ready":true}`},
		"ended early":        {step: "run the child step", says: "ended before the unit was confined"},
		"no report":          {report: `{"Rea`, step: "run the child step", says: "read its report"},
		"a step failed":      {report: `{"Step":"view","Detail":"/x: open: no such file or directory","Errno":2}`, step: "view", says: "view: /x: open: no such file or directory", cause: unix.ENOENT},
		"no error number":    {report: `{"Step":"view","Detail":"a device"}`, step: "view", says: "a device"},
		"the program failed": {report: `{"Ready":true}{"Step":"start the program","Errno":   8}`, step: "start the program", says: "exec format error", cause: unix.ENOEXEC},
	} {
		t.Run(name, func(t *testing.T) {
			err := readStatus("u", strings.NewReader(tc.report))
			if tc.step == "" {
				require.NoError(t, err)
				return
			}
			var failed *ConfinementStepError
			require.ErrorAs(t, err, &failed)
			assert.Equal(t, tc.step, failed.Step)
			assert.Contains(t, err.Error(), tc.says)
			if tc.cause != nil {
				assert.ErrorIs(t, err, tc.cause)
			}
		})
	}
}

// lastStepsEnv makes this test binary run the steps that need no right, on
// the config and the status pipe of the child step.
const lastStepsEnv = "UNIT_LAST_STEPS"

func TestLastStepsChild(t *testing.T) {
	if os.Getenv(lastStepsEnv) == "" {
		t.Skip("helper child only")
	}
	runtime.LockOSThread()
	st := &childState{status: os.NewFile(childStatusFD, "status")}
	unix.CloseOnExec(childStatusFD)
	if err := json.NewDecoder(os.NewFile(childConfigFD, "config")).Decode(&st.cfg); err != nil {
		t.Fatal(err)
	}
	step, err := runSteps([]childStep{
		{"file limit", restoreFileLimit}, {"parent-death signal", followParent},
		{"no new privileges", refuseNewPrivileges}, {"program", startProgram},
	}, st)
	t.Fatalf("%s: %v", step, err)
}

// runLastSteps starts command through the steps that need no right, with a
// soft limit of 64 open files.
func runLastSteps(t *testing.T, cfg childConfig) (string, error) {
	t.Helper()
	configR, configW, err := os.Pipe()
	require.NoError(t, err)
	statusR, statusW, err := os.Pipe()
	require.NoError(t, err)
	defer func() { _ = statusR.Close() }()
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `ulimit -Sn 64; exec "$0" -test.run='^TestLastStepsChild$'`, os.Args[0])
	cmd.Env = []string{lastStepsEnv + "=1", "GODEBUG=asyncpreemptoff=1"}
	cmd.ExtraFiles = []*os.File{configR, statusW}
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Start())
	_ = configR.Close()
	_ = statusW.Close()
	require.NoError(t, sendConfig(configW, &cfg))
	err = readStatus("u", statusR)
	_ = cmd.Wait()
	return out.String(), err
}

func TestChild_LastStepsStartTheProgram(t *testing.T) {
	filter, err := compileNativeSeccomp(&specs.LinuxSeccomp{
		DefaultAction: specs.ActAllow,
		Syscalls:      []specs.LinuxSyscall{{Names: []string{"mkdir", "mkdirat"}, Action: specs.ActErrno}},
	})
	require.NoError(t, err)
	dir := t.TempDir()
	cfg := childConfig{
		Command: "/bin/sh",
		Args: []string{"/bin/sh", "-c", `ulimit -Sn; echo "$A"; mkdir "$DIR/made" 2>/dev/null || echo refused
while read -r name value; do case "$name" in NoNewPrivs:|Seccomp:) echo "$name$value";; esac; done </proc/self/status`},
		Env:       []string{"A=of the unit", "DIR=" + dir, "PATH=/usr/bin:/bin"},
		Filter:    filter,
		ParentPID: os.Getpid(),
	}
	out, err := runLastSteps(t, cfg)
	require.NoError(t, err)
	assert.Equal(t, "64\nof the unit\nrefused\nNoNewPrivs:1\nSeccomp:2\n", out)
	assert.NoDirExists(t, filepath.Join(dir, "made"))

	missing := cfg
	missing.Command = filepath.Join(dir, "none")
	_, err = runLastSteps(t, missing)
	var failed *ConfinementStepError
	require.ErrorAs(t, err, &failed)
	assert.Equal(t, "start the program", failed.Step)
	require.ErrorIs(t, err, unix.ENOENT)

	orphan := cfg
	orphan.ParentPID = 1 << 30
	out, err = runLastSteps(t, orphan)
	require.Error(t, err)
	assert.Contains(t, out, "the supervisor has ended")

	for _, broken := range []func(*childConfig){
		func(c *childConfig) { c.Filter = nil },
		func(c *childConfig) { c.Command = "a\x00b" },
		func(c *childConfig) { c.Args = []string{"a\x00b"} },
		func(c *childConfig) { c.Env = []string{"a\x00b"} },
	} {
		bad := cfg
		broken(&bad)
		_, err = runLastSteps(t, bad)
		require.Error(t, err)
	}
}

func TestView_HoldsOnlyWhatIsNamed(t *testing.T) {
	view, err := planView("/opt/app/bin/unit", "/run/units/u.sock", []ConfinedPath{
		{Path: "/var/lib/u-old"}, {Path: "/var/lib/u/keys"}, {Path: "/var/lib/u", Writable: true},
		{Path: "/opt/app"},
	})
	require.NoError(t, err)
	assert.Equal(t, []viewMount{
		{Path: "/opt/app", Create: true},
		{Path: "/opt/app/bin/unit", Program: true},
		{Path: "/run/units/u.sock", Create: true},
		{Path: "/var/lib/u", Writable: true, Create: true},
		{Path: "/var/lib/u-old", Create: true},
		{Path: "/var/lib/u/keys"},
	}, view)

	view, err = planView("/opt/unit", "", nil)
	require.NoError(t, err)
	assert.Equal(t, []viewMount{{Path: "/opt/unit", Program: true, Create: true}}, view)

	// The program lies over a path of the policy that is the same file.
	view, err = planView("/opt/unit", "", []ConfinedPath{{Path: "/opt/unit", Writable: true}})
	require.NoError(t, err)
	assert.Equal(t, []viewMount{{Path: "/opt/unit", Writable: true, Create: true}, {Path: "/opt/unit", Program: true}}, view)

	for _, path := range []string{"", "/", "relative", "/a/../b", "/a/"} {
		_, err := planView("/opt/unit", "", []ConfinedPath{{Path: path}})
		assert.Error(t, err, "path %q", path)
		_, err = planView(path, "", nil)
		assert.Error(t, err, "program %q", path)
	}
	_, err = planView("/opt/unit", "", []ConfinedPath{{Path: "/a"}, {Path: "/a", Writable: true}})
	assert.ErrorContains(t, err, "twice")
}

func TestView_FollowsNoLinkAUnitCouldMake(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "real"), 0o755))
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink("/etc", link))
	_, err = resolveTrusted(link)
	require.ErrorContains(t, err, "symbolic link")
	_, err = resolveTrusted(link + "/passwd")
	require.Error(t, err)

	got, err := resolveTrusted(filepath.Join(dir, "real"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "real"), got)
	_, err = resolveTrusted(filepath.Join(dir, "none"))
	require.ErrorIs(t, err, os.ErrNotExist)

	// /proc is root's, and so are its links.
	got, err = resolveTrusted("/proc/mounts")
	require.NoError(t, err)
	assert.Contains(t, got, "/mounts")
}

func TestLauncher_UnprivilegedAgentRefusesConfinement(t *testing.T) {
	RunChild() // returns: this is no child step
	// Whoever runs the test, this thread has no right left; it ends with the
	// goroutine that locked it.
	runtime.LockOSThread()
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var none [2]unix.CapUserData
	require.NoError(t, unix.Capset(&hdr, &none[0]))

	def := confinedUnit(t)
	_, err := new(ExecLauncher).Launch(t.Context(), Spec{Definition: def, CgroupFD: -1})
	var unavailable *ConfinementUnavailableError
	require.ErrorAs(t, err, &unavailable)
	assert.Equal(t, []string{
		"CAP_SETGID", "CAP_SETUID", "CAP_SETPCAP", "CAP_NET_BIND_SERVICE", "CAP_NET_ADMIN", "CAP_SYS_ADMIN", "CAP_BPF",
	}, unavailable.Missing)
	assert.ErrorContains(t, err, "CAP_SYS_ADMIN")

	def.Confinement.HostNetwork = true
	_, err = new(ExecLauncher).Launch(t.Context(), Spec{Definition: def, CgroupFD: -1})
	require.ErrorAs(t, err, &unavailable)
	assert.NotContains(t, unavailable.Missing, "CAP_NET_ADMIN")

	childStepReady.Store(false)
	defer childStepReady.Store(true)
	_, err = new(ExecLauncher).Launch(t.Context(), Spec{Definition: def, CgroupFD: -1})
	require.ErrorAs(t, err, &unavailable)
	assert.Contains(t, unavailable.Missing[0], "RunChild")
}

func TestLauncher_IncompleteConfinementRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Definition)
		says   string
	}{
		"no user":            {func(d *Definition) { d.User = nil }, "no user"},
		"no program":         {func(d *Definition) { d.Confinement.Program = nil }, "no opened program"},
		"unknown capability": {func(d *Definition) { d.Confinement.Capabilities = []string{"CAP_ALL"} }, `"CAP_ALL"`},
		"the root":           {func(d *Definition) { d.Confinement.Paths = []ConfinedPath{{Path: "/"}} }, `path "/"`},
	} {
		t.Run(name, func(t *testing.T) {
			def := confinedUnit(t)
			tc.change(&def)
			_, err := new(ExecLauncher).Launch(t.Context(), Spec{Definition: def, CgroupFD: -1})
			var invalid *ConfinementInvalidError
			require.ErrorAs(t, err, &invalid)
			assert.Contains(t, err.Error(), tc.says)
		})
	}
	def := confinedUnit(t)
	def.Confinement.Seccomp = nil
	_, err := new(ExecLauncher).Launch(t.Context(), Spec{Definition: def, CgroupFD: -1})
	var profile *SeccompProfileError
	require.ErrorAs(t, err, &profile)
}

func TestLauncher_ConfinedUnitIsToldOnlyItsOwn(t *testing.T) {
	t.Setenv("OF_THE_AGENT", "secret")
	def := confinedUnit(t)
	cfg, err := confine(Spec{Definition: def, CgroupFD: -1, NotifySocket: "/run/u.sock"}, []string{"A=0", "B=base"})
	require.NoError(t, err)
	assert.Equal(t, []string{"B=base", "A=2", NotifySocketEnv + "=/run/u.sock"}, cfg.Env)
	assert.Equal(t, []string{"/opt/unit", "arg"}, cfg.Args)
	assert.Equal(t, []int{unix.CAP_NET_BIND_SERVICE, unix.CAP_BPF}, cfg.Capabilities)
	assert.Equal(t, uint32(1234), cfg.UID)
	assert.Equal(t, uint32(2345), cfg.GID)

	attr := sysProcAttr(Spec{Definition: def, CgroupFD: -1})
	assert.Nil(t, attr.Credential, "the child step gives the identity up itself")
	assert.EqualValues(t, syscall.CLONE_NEWNS|syscall.CLONE_NEWNET, attr.Cloneflags)
	def.Confinement.HostNetwork = true
	assert.EqualValues(t, syscall.CLONE_NEWNS, sysProcAttr(Spec{Definition: def, CgroupFD: -1}).Cloneflags)
}

func TestLauncher_ProgramMustBeAFile(t *testing.T) {
	dir, err := os.Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = dir.Close() }()
	_, err = cloneProgram(dir)
	require.ErrorContains(t, err, "not a regular file")
	closed, err := os.Open(os.Args[0])
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	_, err = cloneProgram(closed)
	require.True(t, errors.Is(err, os.ErrClosed))
}
