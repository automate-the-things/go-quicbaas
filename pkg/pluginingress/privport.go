package pluginingress

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// capNetBindService is the Linux capability that lets a process bind a port
// below the unprivileged start (CAP_NET_BIND_SERVICE, capability 10).
const capNetBindService = 10

// The files the start-up check reads. Variables so a test can point them at
// fixtures.
var (
	procSelfStatus          = "/proc/self/status"
	procUnprivilegedPortMin = "/proc/sys/net/ipv4/ip_unprivileged_port_start"
)

// checkPrivilegedPort refuses, before any socket is opened, a port the process
// may not bind: one below the kernel's unprivileged start when the process
// lacks CAP_NET_BIND_SERVICE. When the kernel's state cannot be read (a system
// with no /proc), it returns nil and the bind itself decides: the kernel
// refuses it, and openListener reports that refusal as ErrPrivilegedPort.
func checkPrivilegedPort(port uint16) error {
	if raw, err := os.ReadFile(procUnprivilegedPortMin); err == nil {
		start, perr := parsePortStart(string(raw))
		if perr == nil && int(port) >= start {
			return nil
		}
	}
	raw, err := os.ReadFile(procSelfStatus)
	if err != nil {
		return nil
	}
	capEff, err := parseCapEff(string(raw))
	if err != nil {
		return nil
	}
	if capEff&(1<<capNetBindService) != 0 {
		return nil
	}
	return fmt.Errorf("%w: port %d: the process holds no CAP_NET_BIND_SERVICE", ErrPrivilegedPort, port)
}

// parsePortStart reads net.ipv4.ip_unprivileged_port_start.
func parsePortStart(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("pluginingress: read ip_unprivileged_port_start %q: %w", strings.TrimSpace(s), err)
	}
	return n, nil
}

// parseCapEff reads the effective capability set from /proc/self/status.
func parseCapEff(status string) (uint64, error) {
	for line := range strings.Lines(status) {
		rest, ok := strings.CutPrefix(line, "CapEff:")
		if !ok {
			continue
		}
		v, err := strconv.ParseUint(strings.TrimSpace(rest), 16, 64)
		if err != nil {
			return 0, fmt.Errorf("pluginingress: read CapEff %q: %w", strings.TrimSpace(rest), err)
		}
		return v, nil
	}
	return 0, errors.New("pluginingress: read CapEff: no CapEff line in the process status")
}
