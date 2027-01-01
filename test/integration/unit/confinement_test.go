//go:build integration && linux

package unit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
)

// unitUser is a user and group that owns nothing else.
var unitUser = unit.Identity{UID: 61234, GID: 61235}

// probeProfile lists what the Go runtime and the probe need. It leaves out
// mkdirat and setuid, which the probe tries.
func probeProfile() *specs.LinuxSeccomp {
	return &specs.LinuxSeccomp{
		DefaultAction: specs.ActErrno,
		Architectures: []specs.Arch{specs.ArchX86_64, specs.ArchAARCH64},
		Syscalls: []specs.LinuxSyscall{{Action: specs.ActAllow, Names: []string{
			"accept4", "arch_prctl", "bind", "brk", "chdir", "clock_gettime", "clone", "clone3", "close", "connect",
			"dup3", "epoll_create1", "epoll_ctl", "epoll_pwait", "epoll_wait", "eventfd2", "execve", "exit",
			"exit_group", "fcntl", "fstat", "futex", "getdents64", "getegid", "geteuid", "getgid", "getpeername",
			"getpid", "getppid", "getrandom", "getsockname", "getsockopt", "gettid", "getuid", "kill", "listen",
			"lseek", "madvise", "mincore", "mmap", "mprotect", "munmap", "nanosleep", "newfstatat", "openat",
			"pidfd_open", "pidfd_send_signal", "pipe2", "pread64", "prlimit64", "read", "readlinkat", "renameat",
			"renameat2", "restart_syscall", "rseq", "rt_sigaction", "rt_sigprocmask", "rt_sigreturn",
			"sched_getaffinity", "sched_yield", "sendmsg", "sendto", "set_robust_list", "set_tid_address",
			"setsockopt", "sigaltstack", "socket", "tgkill", "uname", "wait4", "waitid", "write",
		}}},
	}
}

// probeUnit is a unit that runs the probe: its definition, to be changed
// before start, and where its files are.
type probeUnit struct {
	def unit.Definition
	// dir holds the program and out, the directory the unit may write.
	dir, out string
	notify   string
	// leaf, when set, is the cgroup the unit is born into.
	leaf *os.File
}

func newProbeUnit(t *testing.T) *probeUnit {
	t.Helper()
	if os.Getenv(privilegedEnv) == "" {
		t.Fatal("needs a privileged container: make integration-test-unit")
	}
	// Not beneath t.TempDir, whose parents another user cannot enter.
	dir, err := os.MkdirTemp("/var/tmp", "unit-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	require.NoError(t, os.Chmod(dir, 0o755))
	p := &probeUnit{dir: dir, out: filepath.Join(dir, "out")}
	require.NoError(t, os.Mkdir(p.out, 0o700))
	require.NoError(t, os.Chown(p.out, int(unitUser.UID), int(unitUser.GID)))
	self, err := os.Executable()
	require.NoError(t, err)
	program := filepath.Join(dir, "probe")
	copyFile(t, self, program, 0o755)
	user := unitUser
	p.def = unit.Definition{
		Name:    "probe",
		Command: program,
		Args:    []string{"an argument"},
		Env:     []string{probeEnv + "=report", probeOutEnv + "=" + filepath.Join(p.out, "report")},
		User:    &user,
		Confinement: &unit.Confinement{
			Program: open(t, program),
			Seccomp: probeProfile(),
			Paths:   []unit.ConfinedPath{{Path: p.out, Writable: true}},
		},
	}
	return p
}

func open(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func copyFile(t *testing.T, from, to string, mode os.FileMode) {
	t.Helper()
	src, err := os.Open(from)
	require.NoError(t, err)
	defer func() { _ = src.Close() }()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	require.NoError(t, err)
	_, err = io.Copy(dst, src)
	require.NoError(t, err)
	require.NoError(t, dst.Close())
	require.NoError(t, os.Chmod(to, mode))
}

func (p *probeUnit) launch(t *testing.T) (unit.Child, error) {
	t.Helper()
	spec := unit.Spec{Definition: p.def, CgroupFD: -1, NotifySocket: p.notify}
	if p.leaf != nil {
		spec.CgroupFD = int(p.leaf.Fd())
	}
	child, err := new(unit.ExecLauncher).Launch(t.Context(), spec)
	if err == nil {
		t.Cleanup(func() {
			_ = child.Signal(syscall.SIGKILL)
			_ = child.Wait()
		})
	}
	return child, err
}

// run launches the unit and waits for its report.
func (p *probeUnit) run(t *testing.T) (int, probeReport) {
	t.Helper()
	child, err := p.launch(t)
	require.NoError(t, err)
	var report probeReport
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(filepath.Join(p.out, "report"))
		return err == nil && json.Unmarshal(data, &report) == nil
	}, 30*time.Second, 20*time.Millisecond, "the unit wrote no report")
	return child.PID(), report
}

// refused launches the unit and asserts that its program never ran.
func (p *probeUnit) refused(t *testing.T) error {
	t.Helper()
	_, err := p.launch(t)
	require.Error(t, err)
	left, readErr := os.ReadDir(p.out)
	require.NoError(t, readErr)
	assert.Empty(t, left, "the program ran")
	return err
}

// status is /proc/<pid>/status by field.
func status(t *testing.T, pid int) map[string]string {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	require.NoError(t, err)
	fields := map[string]string{}
	for line := range strings.Lines(string(data)) {
		name, value, _ := strings.Cut(line, ":")
		fields[name] = strings.Join(strings.Fields(value), " ")
	}
	return fields
}

// mounts is the mount points of a process, each with "ro" or "rw".
func mounts(t *testing.T, pid int) map[string]string {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/mountinfo", pid))
	require.NoError(t, err)
	points := map[string]string{}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		mode, _, _ := strings.Cut(fields[5], ",")
		points[fields[4]] = mode
		assert.Contains(t, fields[5], "nosuid", "mount %s", fields[4])
		assert.NotContains(t, line, " shared:", "mount %s", fields[4])
	}
	return points
}

func TestProcessUnit_HasExactlyThePolicysCapabilities(t *testing.T) {
	for name, tc := range map[string]struct {
		capabilities []string
		mask         uint64
		user         unit.Identity
	}{
		"none":         {nil, 0, unitUser},
		"some":         {[]string{"CAP_NET_BIND_SERVICE", "SYS_TIME", "CAP_BPF"}, 1<<unix.CAP_NET_BIND_SERVICE | 1<<unix.CAP_SYS_TIME | 1<<unix.CAP_BPF, unitUser},
		"root, none":   {nil, 0, unit.Identity{}},
		"root, a few":  {[]string{"CAP_CHOWN"}, 1 << unix.CAP_CHOWN, unit.Identity{}},
		"root's group": {[]string{"CAP_KILL"}, 1 << unix.CAP_KILL, unit.Identity{UID: unitUser.UID}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProbeUnit(t)
			p.def.User = &tc.user
			p.def.Confinement.Capabilities = tc.capabilities
			require.NoError(t, os.Chown(p.out, int(tc.user.UID), int(tc.user.GID)))
			pid, _ := p.run(t)
			got := status(t, pid)
			for _, set := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb"} {
				assert.Equal(t, fmt.Sprintf("%016x", tc.mask), got[set], set)
			}
		})
	}
}

func TestProcessUnit_RunsAsThePolicysUser(t *testing.T) {
	t.Setenv("OF_THE_AGENT", "secret")
	p := newProbeUnit(t)
	pid, report := p.run(t)
	got := status(t, pid)
	uid, gid := strconv.Itoa(int(unitUser.UID)), strconv.Itoa(int(unitUser.GID))
	assert.Equal(t, strings.Join([]string{uid, uid, uid, uid}, " "), got["Uid"])
	assert.Equal(t, strings.Join([]string{gid, gid, gid, gid}, " "), got["Gid"])
	assert.Empty(t, got["Groups"])
	assert.Equal(t, []string{p.def.Command, "an argument"}, report.Args)
	assert.ElementsMatch(t, p.def.Env, report.Env, "nothing of the agent's environment")
	links, err := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", pid))
	require.NoError(t, err)
	for _, link := range links {
		target, err := os.Readlink(link)
		require.NoError(t, err)
		if n, _ := strconv.Atoi(filepath.Base(link)); n > 2 {
			assert.True(t, strings.HasPrefix(target, "anon_inode:[event"), "descriptor %d is %s", n, target)
		}
	}
}

func TestProcessUnit_SeccompRefusesAnUnlistedCall(t *testing.T) {
	p := newProbeUnit(t)
	pid, report := p.run(t)
	assert.Equal(t, "2", status(t, pid)["Seccomp"], "a filter")
	assert.Equal(t, unix.EPERM.Error(), report.Mkdir, "the directory is the unit's to write; only the filter refuses")

	allowed := newProbeUnit(t)
	calls := &allowed.def.Confinement.Seccomp.Syscalls[0]
	calls.Names = append(calls.Names, "mkdirat")
	_, report = allowed.run(t)
	assert.Equal(t, "ok", report.Mkdir)
}

func TestProcessUnit_SeesOnlyItsPaths(t *testing.T) {
	p := newProbeUnit(t)
	shown := filepath.Join(p.dir, "shown")
	require.NoError(t, os.MkdirAll(filepath.Join(shown, "below"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(p.dir, "hidden"), nil, 0o644))
	p.def.Confinement.Paths = append(p.def.Confinement.Paths,
		unit.ConfinedPath{Path: shown}, unit.ConfinedPath{Path: "/dev/null", Writable: true})
	pid, report := p.run(t)

	assert.Equal(t, map[string]string{
		"/": "ro", "/dev/null": "rw", p.out: "rw", p.def.Command: "ro", shown: "ro",
	}, mounts(t, pid))
	want := []string{
		"/", "/dev", "/dev/null", "/var", "/var/tmp", p.dir, p.def.Command, p.out,
		shown, filepath.Join(shown, "below"),
	}
	assert.ElementsMatch(t, want, report.Files, "what the unit sees")

	// The same from outside, where no filter or permission hides a file.
	root := fmt.Sprintf("/proc/%d/root", pid)
	var held []string
	require.NoError(t, filepath.WalkDir(root+"/", func(path string, _ fs.DirEntry, err error) error {
		held = append(held, filepath.Join("/", strings.TrimPrefix(path, root)))
		return err
	}))
	assert.ElementsMatch(t, append(want, filepath.Join(p.out, "report")), held, "what its root holds")
}

func TestProcessUnit_ReadOnlyPathRefusesAWrite(t *testing.T) {
	p := newProbeUnit(t)
	readOnly := filepath.Join(p.dir, "ro")
	require.NoError(t, os.Mkdir(readOnly, 0o777))
	require.NoError(t, os.Chmod(readOnly, 0o777))
	// Beneath a path the unit may write, a path of its own stays read-only.
	within := filepath.Join(p.out, "within")
	require.NoError(t, os.Mkdir(within, 0o777))
	require.NoError(t, os.Chmod(within, 0o777))
	p.def.Confinement.Paths = append(p.def.Confinement.Paths, unit.ConfinedPath{Path: readOnly}, unit.ConfinedPath{Path: within})
	p.def.Env = append(p.def.Env, probeWriteEnv+"="+strings.Join([]string{readOnly, within, p.out, "/"}, " "))
	_, report := p.run(t)
	erofs := unix.EROFS.Error()
	assert.Equal(t, erofs, report.Writes[readOnly])
	assert.Equal(t, erofs, report.Writes[within])
	assert.Equal(t, "ok", report.Writes[p.out])
	assert.NotEqual(t, "ok", report.Writes["/"])
	assert.NoFileExists(t, filepath.Join(readOnly, "written"))
	assert.FileExists(t, filepath.Join(p.out, "written"))
}

func TestProcessUnit_NoNetworkHasLoopbackOnly(t *testing.T) {
	networkOf := func(pid int) string {
		link, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", pid))
		require.NoError(t, err)
		return link
	}
	p := newProbeUnit(t)
	pid, report := p.run(t)
	assert.NotEqual(t, networkOf(os.Getpid()), networkOf(pid))
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/net/dev", pid))
	require.NoError(t, err)
	var interfaces []string
	for line := range strings.Lines(string(data)) {
		if name, _, ok := strings.Cut(line, ":"); ok {
			interfaces = append(interfaces, strings.TrimSpace(name))
		}
	}
	// A kernel may add its own tunnel devices to a new namespace; they are
	// down and lead nowhere.
	assert.Contains(t, interfaces, "lo")
	assert.False(t, slices.ContainsFunc(interfaces, func(n string) bool { return strings.HasPrefix(n, "eth") }))
	assert.Equal(t, "ok", report.Loopback)

	granted := newProbeUnit(t)
	granted.def.Confinement.HostNetwork = true
	pid, _ = granted.run(t)
	assert.Equal(t, networkOf(os.Getpid()), networkOf(pid))
}

func TestProcessUnit_CannotGainAPrivilege(t *testing.T) {
	p := newProbeUnit(t)
	tools := filepath.Join(p.dir, "tools")
	require.NoError(t, os.Mkdir(tools, 0o755))
	setuid := filepath.Join(tools, "setuid")
	copyFile(t, p.def.Command, setuid, 0o755|os.ModeSetuid)
	p.def.Confinement.Paths = append(p.def.Confinement.Paths, unit.ConfinedPath{Path: tools})
	p.def.Env = append(p.def.Env, probeExecEnv+"="+setuid)
	calls := &p.def.Confinement.Seccomp.Syscalls[0]
	calls.Names = append(calls.Names, "setuid")
	pid, report := p.run(t)
	assert.Equal(t, "1", status(t, pid)["NoNewPrivs"])
	assert.Equal(t, strconv.Itoa(int(unitUser.UID)), report.Exec, "a set-user-id program of root's")
	assert.Equal(t, unix.EPERM.Error(), report.SetUID)
}

// TestProcessUnit_IsBornIntoItsLeaf proves that the child step does not take
// the unit out of the cgroup that holds its limits.
func TestProcessUnit_IsBornIntoItsLeaf(t *testing.T) {
	p := newProbeUnit(t)
	leaf, err := os.MkdirTemp("/sys/fs/cgroup", "unit-")
	require.NoError(t, err)
	// Registered before the launch, so it runs once the unit has ended.
	t.Cleanup(func() { assert.NoError(t, os.Remove(leaf)) })
	p.leaf = open(t, leaf)
	pid, _ := p.run(t)
	data, err := os.ReadFile(filepath.Join(leaf, "cgroup.procs"))
	require.NoError(t, err)
	assert.Equal(t, []string{strconv.Itoa(pid)}, strings.Fields(string(data)))
}

// TestProcessUnit_ALaunchCutShortLeavesNothing ends the launch's context while
// the child step confines itself.
func TestProcessUnit_ALaunchCutShortLeavesNothing(t *testing.T) {
	p := newProbeUnit(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	_, err := new(unit.ExecLauncher).Launch(ctx, unit.Spec{Definition: p.def, CgroupFD: -1})
	var failed *unit.UnitLaunchError
	require.ErrorAs(t, err, &failed)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	_, err = syscall.Wait4(-1, nil, syscall.WNOHANG, nil)
	require.ErrorIs(t, err, syscall.ECHILD, "the child step is left")
	left, err := os.ReadDir(p.out)
	require.NoError(t, err)
	assert.Empty(t, left, "the program ran")
}

func TestProcessUnit_RunsTheOpenedFile(t *testing.T) {
	replace := func(p *probeUnit) {
		require.NoError(t, os.WriteFile(p.def.Command, []byte("another program"), 0o755))
	}
	p := newProbeUnit(t)
	require.NoError(t, os.Rename(p.def.Command, p.def.Command+".old"))
	replace(p)
	_, report := p.run(t)
	assert.Equal(t, p.def.Command, report.Args[0])

	// The kernel mounts no deleted file. The unit does not start, rather than
	// run what took its place.
	p = newProbeUnit(t)
	require.NoError(t, os.Remove(p.def.Command))
	replace(p)
	require.ErrorIs(t, p.refused(t), unix.ENOENT)
}

func TestProcessUnit_WhatCannotBeConfinedDoesNotStart(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(t *testing.T, p *probeUnit)
		step   string
		cause  error
	}{
		"missing path": {func(_ *testing.T, p *probeUnit) {
			p.def.Confinement.Paths = append(p.def.Confinement.Paths, unit.ConfinedPath{Path: "/no/such/path"})
		}, "view", unix.ENOENT},
		"a link the unit could have made": {func(t *testing.T, p *probeUnit) {
			dir := filepath.Join(p.dir, "theirs")
			require.NoError(t, os.Mkdir(dir, 0o755))
			require.NoError(t, os.Symlink("/etc", filepath.Join(dir, "link")))
			require.NoError(t, os.Chown(dir, int(unitUser.UID), int(unitUser.GID)))
			p.def.Confinement.Paths = append(p.def.Confinement.Paths, unit.ConfinedPath{Path: filepath.Join(dir, "link")})
		}, "view", nil},
		"a read-only device": {func(_ *testing.T, p *probeUnit) {
			p.def.Confinement.Paths = append(p.def.Confinement.Paths, unit.ConfinedPath{Path: "/dev/null"})
		}, "view", nil},
		"a program that is none": {func(t *testing.T, p *probeUnit) {
			text := filepath.Join(p.dir, "text")
			require.NoError(t, os.WriteFile(text, []byte("text"), 0o755))
			p.def.Command, p.def.Confinement.Program = text, open(t, text)
		}, "start the program", unix.ENOEXEC},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProbeUnit(t)
			tc.change(t, p)
			err := p.refused(t)
			var failed *unit.ConfinementStepError
			require.ErrorAs(t, err, &failed)
			assert.Equal(t, tc.step, failed.Step)
			if tc.cause != nil {
				assert.ErrorIs(t, err, tc.cause)
			}
		})
	}
}

// TestProcessUnit_FollowsRootsLinks proves that a path through a symbolic link
// only root can change is shown under the name the policy gives it.
func TestProcessUnit_FollowsRootsLinks(t *testing.T) {
	p := newProbeUnit(t)
	base, err := os.MkdirTemp("/usr", "unit-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	require.NoError(t, os.Chmod(base, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(base, "v2/lib"), 0o755))
	require.NoError(t, os.Symlink("v2", filepath.Join(base, "current")))
	linked := filepath.Join(base, "current/lib")
	p.def.Confinement.Paths = append(p.def.Confinement.Paths, unit.ConfinedPath{Path: linked})
	pid, _ := p.run(t)
	assert.Contains(t, mounts(t, pid), linked)
}

// TestProcessUnit_IsSupervised runs a confined unit under the Supervisor: it
// reports ready on the socket in its view and is stopped as any other.
func TestProcessUnit_IsSupervised(t *testing.T) {
	p := newProbeUnit(t)
	sup := unit.New(unit.Config{
		Units:        []unit.Definition{p.def},
		ReadyTimeout: 30 * time.Second,
		StopTimeout:  10 * time.Second,
		RuntimeDir:   filepath.Join(p.dir, "run"),
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	require.NoError(t, os.Mkdir(filepath.Join(p.dir, "run"), 0o700))
	require.NoError(t, sup.StartAll(ctx))
	pid, err := sup.PID(p.def.Name)
	require.NoError(t, err)
	assert.Equal(t, "2", status(t, pid)["Seccomp"])
	require.NoError(t, sup.Shutdown(ctx))
	assert.ErrorIs(t, syscall.Kill(pid, 0), syscall.ESRCH)
}
