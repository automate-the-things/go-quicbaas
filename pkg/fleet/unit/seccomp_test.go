package unit

import (
	"encoding/binary"
	"math"
	"testing"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// decide is what filter returns for one call. bpf.VM loads words big endian,
// as a packet's, so each word is written that way at its own offset.
func decide(t *testing.T, filter *seccompFilter, audit, nr uint32, args ...uint64) uint32 {
	t.Helper()
	insns, ok := bpf.Disassemble(filter.Program)
	require.True(t, ok)
	vm, err := bpf.NewVM(insns)
	require.NoError(t, err)
	data := make([]byte, 64)
	binary.BigEndian.PutUint32(data[seccompNrOffset:], nr)
	binary.BigEndian.PutUint32(data[seccompArchOffset:], audit)
	for i, arg := range args {
		binary.BigEndian.PutUint32(data[seccompArgsOffset+8*i:], uint32(arg&math.MaxUint32))
		binary.BigEndian.PutUint32(data[seccompArgsOffset+8*i+4:], uint32(arg>>32))
	}
	ret, err := vm.Run(data)
	require.NoError(t, err)
	return uint32(ret)
}

func allowing(names ...string) specs.LinuxSyscall {
	return specs.LinuxSyscall{Names: names, Action: specs.ActAllow}
}

func TestSeccomp_DecidesAsTheProfileSays(t *testing.T) {
	nosys := uint(unix.ENOSYS)
	profile := &specs.LinuxSeccomp{
		DefaultAction: specs.ActErrno,
		Architectures: []specs.Arch{specs.ArchX86_64, specs.ArchAARCH64},
		Syscalls: []specs.LinuxSyscall{
			allowing("execve", "read", "no_such_call"),
			{Names: []string{"clone3"}, Action: specs.ActErrno, ErrnoRet: &nosys},
			{Names: []string{"ptrace"}, Action: specs.ActKillProcess},
			{Names: []string{"kexec_load"}, Action: specs.ActKill},
			{Names: []string{"personality"}, Action: specs.ActLog},
			{Names: []string{"socket"}, Action: specs.ActAllow, Args: []specs.LinuxSeccompArg{
				{Index: 0, Value: unix.AF_UNIX, Op: specs.OpEqualTo},
				{Index: 1, Value: 0xf, ValueTwo: unix.SOCK_STREAM, Op: specs.OpMaskedEqual},
			}},
			allowing("write"),
		},
	}
	for goarch, arch := range seccompArchs {
		t.Run(goarch, func(t *testing.T) {
			filter, err := compileSeccomp(profile, arch)
			require.NoError(t, err)
			on := func(name string, args ...uint64) uint32 {
				return decide(t, filter, arch.audit, arch.syscalls[name], args...)
			}
			eperm := uint32(unix.SECCOMP_RET_ERRNO | unix.EPERM)
			assert.EqualValues(t, unix.SECCOMP_RET_ALLOW, on("read"))
			assert.EqualValues(t, unix.SECCOMP_RET_ALLOW, on("write"), "a rule after one with conditions")
			assert.EqualValues(t, unix.SECCOMP_RET_ERRNO|unix.ENOSYS, on("clone3"))
			assert.EqualValues(t, uint32(unix.SECCOMP_RET_KILL_PROCESS), on("ptrace"))
			assert.EqualValues(t, unix.SECCOMP_RET_KILL_THREAD, on("kexec_load"))
			assert.EqualValues(t, unix.SECCOMP_RET_LOG, on("personality"))
			assert.Equal(t, eperm, on("mount"), "the default")
			assert.EqualValues(t, unix.SECCOMP_RET_ALLOW, on("socket", unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC))
			assert.Equal(t, eperm, on("socket", unix.AF_INET, unix.SOCK_STREAM))
			assert.Equal(t, eperm, on("socket", unix.AF_UNIX, unix.SOCK_DGRAM))
			assert.Equal(t, eperm, on("socket", 1<<32|unix.AF_UNIX, unix.SOCK_STREAM), "the high word counts")

			assert.EqualValues(t, uint32(unix.SECCOMP_RET_KILL_PROCESS),
				decide(t, filter, unix.AUDIT_ARCH_I386, arch.syscalls["read"]), "a call of another architecture")
		})
	}
	amd64 := seccompArchs["amd64"]
	filter, err := compileSeccomp(profile, amd64)
	require.NoError(t, err)
	assert.EqualValues(t, uint32(unix.SECCOMP_RET_KILL_PROCESS),
		decide(t, filter, amd64.audit, x32Bit|amd64.syscalls["read"]), "an x32 call")
}

func TestSeccomp_ComparesWholeArguments(t *testing.T) {
	arch := seccompArchs["amd64"]
	const pivot = uint64(5<<32 | 7)
	values := []uint64{
		0, 7, 5 << 32, 5<<32 | 6, pivot, 5<<32 | 8, 6 << 32, 4<<32 | 9, 6<<32 | 7, math.MaxUint64,
	}
	for op, holds := range map[specs.LinuxSeccompOperator]func(v uint64) bool{
		specs.OpNotEqual:     func(v uint64) bool { return v != pivot },
		specs.OpLessThan:     func(v uint64) bool { return v < pivot },
		specs.OpLessEqual:    func(v uint64) bool { return v <= pivot },
		specs.OpEqualTo:      func(v uint64) bool { return v == pivot },
		specs.OpGreaterEqual: func(v uint64) bool { return v >= pivot },
		specs.OpGreaterThan:  func(v uint64) bool { return v > pivot },
		specs.OpMaskedEqual:  func(v uint64) bool { return v&pivot == 5<<32 },
	} {
		filter, err := compileSeccomp(&specs.LinuxSeccomp{
			DefaultAction: specs.ActErrno,
			Syscalls: []specs.LinuxSyscall{allowing("execve"), {
				Names: []string{"prctl"}, Action: specs.ActAllow,
				Args: []specs.LinuxSeccompArg{{Index: 2, Value: pivot, ValueTwo: map[bool]uint64{true: 5 << 32}[op == specs.OpMaskedEqual], Op: op}},
			}},
		}, arch)
		require.NoError(t, err)
		for _, v := range values {
			got := decide(t, filter, arch.audit, arch.syscalls["prctl"], 0, 0, v) == unix.SECCOMP_RET_ALLOW
			assert.Equal(t, holds(v), got, "%s %#x", op, v)
		}
	}
}

func TestSeccomp_TheMostRestrictiveRuleDecides(t *testing.T) {
	arch := seccompArchs["amd64"]
	filter, err := compileSeccomp(&specs.LinuxSeccomp{
		DefaultAction: specs.ActAllow,
		Syscalls: []specs.LinuxSyscall{
			allowing("mount", "bpf"),
			{Names: []string{"mount"}, Action: specs.ActErrno},
			{Names: []string{"bpf"}, Action: specs.ActErrno},
			{Names: []string{"bpf"}, Action: specs.ActKillProcess},
		},
	}, arch)
	require.NoError(t, err)
	assert.EqualValues(t, unix.SECCOMP_RET_ERRNO|unix.EPERM, decide(t, filter, arch.audit, arch.syscalls["mount"]))
	assert.EqualValues(t, uint32(unix.SECCOMP_RET_KILL_PROCESS), decide(t, filter, arch.audit, arch.syscalls["bpf"]))
}

func TestSeccomp_RefusesWhatItCannotEnforce(t *testing.T) {
	big := uint(maxErrno + 1)
	one := uint(1)
	arg := func(args ...specs.LinuxSeccompArg) []specs.LinuxSyscall {
		return []specs.LinuxSyscall{allowing("execve"), {Names: []string{"prctl"}, Action: specs.ActAllow, Args: args}}
	}
	execve := []specs.LinuxSyscall{allowing("execve")}
	for name, tc := range map[string]struct {
		profile *specs.LinuxSeccomp
		says    string
	}{
		"none":              {nil, "no profile"},
		"no action":         {&specs.LinuxSeccomp{}, "is not supported"},
		"listener":          {&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, ListenerPath: "/x"}, "listener"},
		"notify":            {&specs.LinuxSeccomp{DefaultAction: specs.ActNotify}, "SCMP_ACT_NOTIFY"},
		"trace":             {&specs.LinuxSeccomp{DefaultAction: specs.ActTrace}, "SCMP_ACT_TRACE"},
		"flag":              {&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Flags: []specs.LinuxSeccompFlag{specs.LinuxSeccompFlagWaitKillableRecv}}, "WAIT_KILLABLE"},
		"not native":        {&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Architectures: []specs.Arch{specs.ArchAARCH64}}, "do not include"},
		"compat":            {&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Architectures: []specs.Arch{specs.ArchX86_64, specs.ArchX86}}, "SCMP_ARCH_X86 is not supported"},
		"errno too high":    {&specs.LinuxSeccomp{DefaultAction: specs.ActErrno, DefaultErrnoRet: &big}, "above"},
		"errno on allow":    {&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, DefaultErrnoRet: &one}, "takes no errno"},
		"unknown refused":   {&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Syscalls: []specs.LinuxSyscall{{Names: []string{"mountt"}, Action: specs.ActErrno}}}, `"mountt"`},
		"nameless rule":     {&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Syscalls: []specs.LinuxSyscall{{Action: specs.ActErrno}}}, "names no system call"},
		"argument 6":        {&specs.LinuxSeccomp{DefaultAction: specs.ActErrno, Syscalls: arg(specs.LinuxSeccompArg{Index: 6, Op: specs.OpEqualTo})}, "has six"},
		"operator":          {&specs.LinuxSeccomp{DefaultAction: specs.ActErrno, Syscalls: arg(specs.LinuxSeccompArg{Op: "~"})}, "operator"},
		"same argument":     {&specs.LinuxSeccomp{DefaultAction: specs.ActErrno, Syscalls: arg(specs.LinuxSeccompArg{Op: specs.OpEqualTo}, specs.LinuxSeccompArg{Op: specs.OpNotEqual})}, "two conditions"},
		"outside the mask":  {&specs.LinuxSeccomp{DefaultAction: specs.ActErrno, Syscalls: arg(specs.LinuxSeccompArg{Op: specs.OpMaskedEqual, Value: 1, ValueTwo: 2})}, "outside its mask"},
		"no execve":         {&specs.LinuxSeccomp{DefaultAction: specs.ActErrno, Syscalls: []specs.LinuxSyscall{allowing("read")}}, "execve"},
		"execve refused":    {&specs.LinuxSeccomp{DefaultAction: specs.ActAllow, Syscalls: append([]specs.LinuxSyscall{{Names: []string{"execve"}, Action: specs.ActErrno}}, execve...)}, "execve"},
		"too long a filter": {&specs.LinuxSeccomp{DefaultAction: specs.ActErrno, Syscalls: repeat(allowing("execve"), maxFilterLen)}, "more than the kernel takes"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := compileSeccomp(tc.profile, seccompArchs["amd64"])
			var refused *SeccompProfileError
			require.ErrorAs(t, err, &refused)
			assert.Contains(t, refused.Error(), tc.says)
		})
	}
	// A call only another architecture has does not exist here to refuse.
	_, err := compileSeccomp(&specs.LinuxSeccomp{
		DefaultAction: specs.ActAllow,
		Syscalls:      []specs.LinuxSyscall{{Names: []string{"open"}, Action: specs.ActErrno}},
	}, seccompArchs["arm64"])
	require.NoError(t, err)
}

func repeat(call specs.LinuxSyscall, n int) []specs.LinuxSyscall {
	out := make([]specs.LinuxSyscall, n)
	for i := range out {
		out[i] = call
	}
	return out
}
