package unit

//go:generate go run gen_syscalls.go

import (
	"fmt"
	"math"
	"runtime"
	"slices"

	specs "github.com/opencontainers/runtime-spec/specs-go"
	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// maxFilterLen is the most instructions the kernel takes in one filter
// (BPF_MAXINSNS).
const maxFilterLen = 4096

// maxErrno is the highest error number a filter can return (MAX_ERRNO).
const maxErrno = 4095

// x32Bit marks the x32 calls of amd64, which share the audit architecture of
// the native ones (__X32_SYSCALL_BIT).
const x32Bit = 0x40000000

// Offsets into struct seccomp_data.
const (
	seccompNrOffset   = 0
	seccompArchOffset = 4
	seccompArgsOffset = 16
)

// seccompArch is one architecture a filter is compiled for. Both are little
// endian, so the low word of an argument comes first.
type seccompArch struct {
	audit    uint32
	name     specs.Arch
	syscalls map[string]uint32
	// compat are the other architectures a process of this machine can make
	// calls of, which the filter always kills.
	compat []specs.Arch
	x32    bool
}

// seccompArchs are the architectures by GOARCH.
var seccompArchs = map[string]*seccompArch{
	"amd64": {
		audit: unix.AUDIT_ARCH_X86_64, name: specs.ArchX86_64, syscalls: syscallsAMD64,
		compat: []specs.Arch{specs.ArchX86, specs.ArchX32}, x32: true,
	},
	"arm64": {
		audit: unix.AUDIT_ARCH_AARCH64, name: specs.ArchAARCH64, syscalls: syscallsARM64,
		compat: []specs.Arch{specs.ArchARM},
	},
}

// seccompFilter is a compiled profile: the program and the flags it is
// installed with.
type seccompFilter struct {
	Program []bpf.RawInstruction
	Flags   uint32
}

// seccompRule is one system call of a profile with its conditions and what
// the filter returns when they hold.
type seccompRule struct {
	nr   uint32
	args []specs.LinuxSeccompArg
	ret  uint32
}

func badProfile(format string, args ...any) error {
	return &SeccompProfileError{Reason: fmt.Sprintf(format, args...)}
}

// compileNativeSeccomp compiles profile for this machine.
func compileNativeSeccomp(profile *specs.LinuxSeccomp) (*seccompFilter, error) {
	arch := seccompArchs[runtime.GOARCH]
	if arch == nil {
		return nil, badProfile("no system call table for %s", runtime.GOARCH)
	}
	return compileSeccomp(profile, arch)
}

// compileSeccomp turns a profile in the OCI form into a filter that does
// exactly what the profile says, or refuses it: nothing of a profile is
// dropped where that would let through a call the profile refuses. Of several
// rules that match one call the most restrictive decides. A call of another
// architecture kills the process.
func compileSeccomp(profile *specs.LinuxSeccomp, arch *seccompArch) (*seccompFilter, error) {
	if profile == nil {
		return nil, badProfile("no profile")
	}
	if profile.ListenerPath != "" || profile.ListenerMetadata != "" {
		return nil, badProfile("a listener is not supported")
	}
	if err := checkArchitectures(profile.Architectures, arch); err != nil {
		return nil, err
	}
	flags, err := seccompFlags(profile.Flags)
	if err != nil {
		return nil, err
	}
	def, err := seccompReturn(profile.DefaultAction, profile.DefaultErrnoRet)
	if err != nil {
		return nil, err
	}
	rules, err := seccompRules(profile.Syscalls, def, arch)
	if err != nil {
		return nil, err
	}
	insns := assembleRules(rules, def, arch)
	if len(insns) > maxFilterLen {
		return nil, badProfile("%d filter instructions, more than the kernel takes (%d)", len(insns), maxFilterLen)
	}
	raw, err := bpf.Assemble(insns)
	if err != nil {
		return nil, fmt.Errorf("assemble seccomp filter: %w", err)
	}
	if !permits(rules, def, arch.syscalls["execve"]) {
		return nil, badProfile("execve is not allowed, so the unit's program cannot be started")
	}
	return &seccompFilter{Program: raw, Flags: flags}, nil
}

// checkArchitectures refuses a profile that leaves out the machine's own
// architecture, or that lists one whose calls a process here could make and
// the filter kills. An architecture no process here can have is ignored, so
// one profile serves nodes of several.
func checkArchitectures(archs []specs.Arch, native *seccompArch) error {
	if len(archs) == 0 {
		return nil
	}
	if !slices.Contains(archs, native.name) {
		return badProfile("the architectures do not include %s", native.name)
	}
	for _, a := range archs {
		if slices.Contains(native.compat, a) {
			return badProfile("architecture %s is not supported beside %s", a, native.name)
		}
	}
	return nil
}

func seccompFlags(flags []specs.LinuxSeccompFlag) (uint32, error) {
	var out uint32
	for _, f := range flags {
		switch f {
		case specs.LinuxSeccompFlagLog:
			out |= unix.SECCOMP_FILTER_FLAG_LOG
		case specs.LinuxSeccompFlagSpecAllow:
			out |= unix.SECCOMP_FILTER_FLAG_SPEC_ALLOW
		case "SECCOMP_FILTER_FLAG_TSYNC":
			// The filter is installed by the one thread that goes on to
			// become the unit, so there is no other thread to reach.
		default:
			return 0, badProfile("flag %s is not supported", f)
		}
	}
	return out, nil
}

// seccompReturn is what the filter returns for action.
func seccompReturn(action specs.LinuxSeccompAction, errno *uint) (uint32, error) {
	if action == specs.ActErrno {
		code := uint32(unix.EPERM)
		if errno != nil {
			if *errno > maxErrno {
				return 0, badProfile("errno %d is above %d", *errno, maxErrno)
			}
			code = uint32(*errno) // #nosec G115 -- at most maxErrno
		}
		return unix.SECCOMP_RET_ERRNO | code, nil
	}
	if errno != nil {
		return 0, badProfile("action %s takes no errno", action)
	}
	switch action {
	case specs.ActKillProcess:
		return unix.SECCOMP_RET_KILL_PROCESS, nil
	case specs.ActKill, specs.ActKillThread:
		return unix.SECCOMP_RET_KILL_THREAD, nil
	case specs.ActTrap:
		return unix.SECCOMP_RET_TRAP, nil
	case specs.ActLog:
		return unix.SECCOMP_RET_LOG, nil
	case specs.ActAllow:
		return unix.SECCOMP_RET_ALLOW, nil
	}
	return 0, badProfile("action %q is not supported", action)
}

// runsCall reports whether ret lets the call through.
func runsCall(ret uint32) bool {
	return ret == unix.SECCOMP_RET_ALLOW || ret == unix.SECCOMP_RET_LOG
}

// strictness orders filter returns from the most restrictive (lowest) up, as
// the kernel does between filters: by the action part as a signed number.
func strictness(ret uint32) int32 {
	return int32(ret & unix.SECCOMP_RET_ACTION_FULL) // #nosec G115 -- the kernel's own reading
}

// seccompRules resolves the calls of a profile, the most restrictive first.
func seccompRules(calls []specs.LinuxSyscall, def uint32, arch *seccompArch) ([]seccompRule, error) {
	var rules []seccompRule
	for _, call := range calls {
		ret, err := seccompReturn(call.Action, call.ErrnoRet)
		if err != nil {
			return nil, err
		}
		if err := checkArgs(call); err != nil {
			return nil, err
		}
		if len(call.Names) == 0 {
			return nil, badProfile("a rule names no system call")
		}
		for _, name := range call.Names {
			nr, ok := arch.syscalls[name]
			if !ok {
				if !runsCall(ret) && runsCall(def) && !knownSyscall(name) {
					// Leaving the rule out would let the call through.
					return nil, badProfile("unknown system call %q in a rule that refuses it", name)
				}
				continue
			}
			rules = append(rules, seccompRule{nr: nr, args: call.Args, ret: ret})
		}
	}
	slices.SortStableFunc(rules, func(a, b seccompRule) int {
		return int(int64(strictness(a.ret)>>16) - int64(strictness(b.ret)>>16))
	})
	return rules, nil
}

// knownSyscall reports whether some supported architecture has the call.
func knownSyscall(name string) bool {
	for _, arch := range seccompArchs {
		if _, ok := arch.syscalls[name]; ok {
			return true
		}
	}
	return false
}

func checkArgs(call specs.LinuxSyscall) error {
	seen := make(map[uint]bool, len(call.Args))
	for _, arg := range call.Args {
		if arg.Index > 5 {
			return badProfile("argument %d of %v: a system call has six", arg.Index, call.Names)
		}
		if seen[arg.Index] {
			return badProfile("two conditions on argument %d of %v", arg.Index, call.Names)
		}
		seen[arg.Index] = true
		switch arg.Op {
		case specs.OpNotEqual, specs.OpLessThan, specs.OpLessEqual, specs.OpEqualTo, specs.OpGreaterEqual, specs.OpGreaterThan:
		case specs.OpMaskedEqual:
			if arg.ValueTwo&^arg.Value != 0 {
				return badProfile("argument %d of %v can never equal a value outside its mask", arg.Index, call.Names)
			}
		default:
			return badProfile("operator %q is not supported", arg.Op)
		}
	}
	return nil
}

// permits reports whether the call nr can run at all: some rule or the
// default lets it through and no unconditional rule refuses it first.
func permits(rules []seccompRule, def, nr uint32) bool {
	for _, r := range rules {
		if r.nr != nr {
			continue
		}
		if runsCall(r.ret) {
			return true
		}
		if len(r.args) == 0 {
			return false
		}
	}
	return runsCall(def)
}

// assembleRules lays the filter out: the architecture check, the rules in
// order, then the default.
func assembleRules(rules []seccompRule, def uint32, arch *seccompArch) []bpf.Instruction {
	loadNr := bpf.LoadAbsolute{Off: seccompNrOffset, Size: 4}
	kill := bpf.RetConstant{Val: unix.SECCOMP_RET_KILL_PROCESS}
	out := []bpf.Instruction{
		bpf.LoadAbsolute{Off: seccompArchOffset, Size: 4},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: arch.audit, SkipTrue: 1},
		kill,
		loadNr,
	}
	if arch.x32 {
		out = append(out, bpf.JumpIf{Cond: bpf.JumpGreaterOrEqual, Val: x32Bit, SkipFalse: 1}, kill)
	}
	for _, r := range rules {
		conds := conditions(r.args)
		// A call that is not this rule's skips the conditions and the return.
		skip := uint8(len(conds) + 1) // #nosec G115 -- at most six conditions of six instructions
		out = append(out, bpf.JumpIf{Cond: bpf.JumpEqual, Val: r.nr, SkipFalse: skip})
		out = append(out, conds...)
		out = append(out, bpf.RetConstant{Val: r.ret})
		if len(conds) > 0 {
			// The conditions loaded an argument in the number's place. The
			// call's own number skips no further than here.
			out = append(out, loadNr)
		}
	}
	return append(out, bpf.RetConstant{Val: def})
}

// failSkip marks a jump that leaves the rule because a condition does not
// hold; conditions replaces it with the distance.
const failSkip = math.MaxUint8

// conditions compiles the conditions of a rule; all must hold to fall through
// to the instruction after them, and else the rule's return is skipped.
func conditions(args []specs.LinuxSeccompArg) []bpf.Instruction {
	var out []bpf.Instruction
	for _, arg := range args {
		out = append(out, condition(arg)...)
	}
	for i, ins := range out {
		jump, ok := ins.(bpf.JumpIf)
		if !ok {
			continue
		}
		past := uint8(len(out) - i) // #nosec G115 -- at most 36: past the rest and the return
		if jump.SkipTrue == failSkip {
			jump.SkipTrue = past
		}
		if jump.SkipFalse == failSkip {
			jump.SkipFalse = past
		}
		out[i] = jump
	}
	return out
}

// condition compiles one condition on a 64-bit argument, compared as two
// words.
func condition(arg specs.LinuxSeccompArg) []bpf.Instruction {
	off := seccompArgsOffset + 8*uint32(arg.Index) // #nosec G115 -- the index is at most 5
	loadLo := bpf.LoadAbsolute{Off: off, Size: 4}
	loadHi := bpf.LoadAbsolute{Off: off + 4, Size: 4}
	hi, lo := uint32(arg.Value>>32), uint32(arg.Value&math.MaxUint32) // #nosec G115 -- the two words
	switch arg.Op {
	case specs.OpNotEqual:
		return []bpf.Instruction{
			loadHi, bpf.JumpIf{Cond: bpf.JumpEqual, Val: hi, SkipFalse: 2},
			loadLo, bpf.JumpIf{Cond: bpf.JumpEqual, Val: lo, SkipTrue: failSkip},
		}
	case specs.OpGreaterThan, specs.OpGreaterEqual:
		last := bpf.JumpGreaterThan
		if arg.Op == specs.OpGreaterEqual {
			last = bpf.JumpGreaterOrEqual
		}
		return []bpf.Instruction{
			loadHi,
			bpf.JumpIf{Cond: bpf.JumpGreaterThan, Val: hi, SkipTrue: 3},
			bpf.JumpIf{Cond: bpf.JumpEqual, Val: hi, SkipFalse: failSkip},
			loadLo, bpf.JumpIf{Cond: last, Val: lo, SkipFalse: failSkip},
		}
	case specs.OpLessThan, specs.OpLessEqual:
		last := bpf.JumpGreaterOrEqual
		if arg.Op == specs.OpLessEqual {
			last = bpf.JumpGreaterThan
		}
		return []bpf.Instruction{
			loadHi,
			bpf.JumpIf{Cond: bpf.JumpGreaterThan, Val: hi, SkipTrue: failSkip},
			bpf.JumpIf{Cond: bpf.JumpEqual, Val: hi, SkipFalse: 2},
			loadLo, bpf.JumpIf{Cond: last, Val: lo, SkipTrue: failSkip},
		}
	case specs.OpMaskedEqual:
		wantHi, wantLo := uint32(arg.ValueTwo>>32), uint32(arg.ValueTwo&math.MaxUint32) // #nosec G115 -- the two words
		return []bpf.Instruction{
			loadHi, bpf.ALUOpConstant{Op: bpf.ALUOpAnd, Val: hi},
			bpf.JumpIf{Cond: bpf.JumpEqual, Val: wantHi, SkipFalse: failSkip},
			loadLo, bpf.ALUOpConstant{Op: bpf.ALUOpAnd, Val: lo},
			bpf.JumpIf{Cond: bpf.JumpEqual, Val: wantLo, SkipFalse: failSkip},
		}
	default: // OpEqualTo; checkArgs refused every other
		return []bpf.Instruction{
			loadHi, bpf.JumpIf{Cond: bpf.JumpEqual, Val: hi, SkipFalse: failSkip},
			loadLo, bpf.JumpIf{Cond: bpf.JumpEqual, Val: lo, SkipFalse: failSkip},
		}
	}
}
