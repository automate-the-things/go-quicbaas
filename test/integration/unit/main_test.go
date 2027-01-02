//go:build integration && linux

// Package unit_test runs units of class process with real rights: it needs
// root and its own mounts, so it runs in the privileged container that
// `make integration-test-unit` starts, and fails elsewhere.
package unit_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
)

const (
	// privilegedEnv is set where the suite has the rights it needs; a test
	// that then lacks one fails.
	privilegedEnv = "UNIT_SUITE_PRIVILEGED"
	// probeEnv makes this binary the program of a unit: "report" writes what
	// it finds to probeOutEnv, "euid" prints its effective user.
	probeEnv    = "UNIT_PROBE"
	probeOutEnv = "UNIT_PROBE_OUT"
	// probeWriteEnv lists directories the probe tries to write in, and
	// probeExecEnv is a program it tries to run.
	probeWriteEnv = "UNIT_PROBE_WRITE"
	probeExecEnv  = "UNIT_PROBE_EXEC"
)

// TestMain is the child step of the units the tests launch and, where a unit
// runs this binary as its program, that program.
func TestMain(m *testing.M) {
	unit.RunChild()
	switch os.Getenv(probeEnv) {
	case "report":
		if err := probe(); err != nil {
			fmt.Fprintln(os.Stderr, "probe:", err)
			os.Exit(1)
		}
		os.Exit(0)
	case "euid":
		fmt.Print(os.Geteuid())
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// probeReport is what a unit finds about itself.
type probeReport struct {
	Args       []string
	Env        []string
	Files      []string
	Interfaces []string
	// Loopback is the outcome of a connection to itself.
	Loopback string
	// Mkdir and SetUID are the outcomes of calls the suite's profile does
	// not list.
	Mkdir, SetUID string
	// Writes are the outcomes by directory.
	Writes map[string]string
	// Exec is the output, or the error, of the program it tried to run.
	Exec string
}

func outcome(err error) string {
	var errno syscall.Errno
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &errno):
		return errno.Error()
	}
	return err.Error()
}

func probe() error {
	terms := make(chan os.Signal, 1)
	signal.Notify(terms, syscall.SIGTERM)
	out := os.Getenv(probeOutEnv)
	report := probeReport{Args: os.Args, Env: os.Environ(), Writes: map[string]string{}}
	report.Mkdir = outcome(os.Mkdir(filepath.Join(filepath.Dir(out), "made"), 0o700))
	_, _, errno := syscall.RawSyscall(syscall.SYS_SETUID, 0, 0, 0)
	report.SetUID = "ok"
	if errno != 0 {
		report.SetUID = errno.Error()
	}
	err := filepath.WalkDir("/", func(path string, _ fs.DirEntry, _ error) error {
		report.Files = append(report.Files, path)
		return nil
	})
	if err != nil {
		return err
	}
	report.Loopback = outcome(callItself())
	for _, dir := range strings.Fields(os.Getenv(probeWriteEnv)) {
		report.Writes[dir] = outcome(os.WriteFile(filepath.Join(dir, "written"), []byte("unit"), 0o600))
	}
	if program := os.Getenv(probeExecEnv); program != "" {
		cmd := exec.Command(program)
		cmd.Env = []string{probeEnv + "=euid"}
		cmd.Stdin = os.Stdin // else os/exec opens /dev/null, which is not in the view
		output, err := cmd.Output()
		report.Exec = string(output)
		if err != nil {
			report.Exec = outcome(err)
		}
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	// The name appears only once the report is whole.
	if err := os.WriteFile(out+".part", data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(out+".part", out); err != nil {
		return err
	}
	if os.Getenv(unit.NotifySocketEnv) != "" {
		if err := unit.Notify("READY=1"); err != nil {
			return err
		}
	}
	<-terms
	return nil
}

func callItself() error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	conn, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		return err
	}
	return conn.Close()
}
