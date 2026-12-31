// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

//go:build integration && linux && cgo

// Package unit_test runs the unit supervisor on a real cgroup v2 tree, with
// real processes that answer requests. It needs root and a writable cgroup
// tree, so it runs in the privileged container that
// `make integration-test-unit` starts.
package unit_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/unit"
	sdkunit "github.com/jeremyhahn/go-quicbaas/sdk/go/unit"
)

const (
	// unitSocketEnv makes this binary run as a unit that answers requests on
	// the Unix socket it names.
	unitSocketEnv = "UNIT_IT_SOCKET"
	// unitParent holds the leaves of the units under test.
	unitParent = "unit-it"
	// memoryLimit is the limit of the unit that is driven over it. It leaves
	// room for a race-enabled Go process at rest.
	memoryLimit = 256 << 20
	testTimeout = 2 * time.Minute
)

// TestMain runs the launcher's child step or a unit when this binary was
// executed as one, and the tests otherwise.
func TestMain(m *testing.M) {
	unit.RunChild()
	if socket := os.Getenv(unitSocketEnv); socket != "" {
		if err := serveUnit(socket); err != nil {
			fmt.Fprintln(os.Stderr, "unit:", err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

// serveUnit answers /pid with this process's id until SIGTERM. A request for
// /fill takes memory until the kernel ends the process.
func serveUnit(socket string) error {
	// A killed predecessor leaves its socket behind.
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/pid", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strconv.Itoa(os.Getpid()))
	})
	mux.HandleFunc("/fill", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, fillMemory().Error(), http.StatusInternalServerError)
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	terminated := make(chan os.Signal, 1)
	signal.Notify(terminated, syscall.SIGTERM)
	go func() {
		<-terminated
		_ = server.Close()
	}()
	if err := sdkunit.Notify("READY=1"); err != nil {
		return err
	}
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// fillMemory locks memory in RAM, so none of it goes to swap, up to four
// times memoryLimit. It returns only when the limit did not hold or a lock
// was refused.
func fillMemory() error {
	const chunk = 8 << 20
	for taken := 0; taken < 4*memoryLimit; taken += chunk {
		block, err := syscall.Mmap(-1, 0, chunk, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
		if err != nil {
			return fmt.Errorf("map: %w", err)
		}
		if err := syscall.Mlock(block); err != nil {
			return fmt.Errorf("lock: %w", err)
		}
	}
	return errors.New("the memory limit did not hold")
}

// node is a supervisor with its units' sockets.
type node struct {
	*unit.Supervisor
	cgroups *unit.CgroupManager
	sockets map[string]string
}

// newNode starts defs, each as a serving unit in its own leaf, and stops them
// when the test ends. Every leaf is gone after that, or the test fails.
func newNode(t *testing.T, defs ...unit.Definition) *node {
	t.Helper()
	require.FileExists(t, filepath.Join(unit.DefaultCgroupRoot, "cgroup.controllers"), "the suite needs cgroup v2")
	self, err := os.Executable()
	require.NoError(t, err)
	dir, err := os.MkdirTemp("", "unit-it")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(dir)) })

	n := &node{cgroups: &unit.CgroupManager{Parent: unitParent}, sockets: map[string]string{}}
	for i := range defs {
		name := defs[i].Name
		n.sockets[name] = filepath.Join(dir, name+".sock")
		defs[i].Command = self
		defs[i].Env = []string{unitSocketEnv + "=" + n.sockets[name]}
	}
	n.Supervisor = unit.New(unit.Config{Units: defs, Cgroups: n.cgroups, RestartBackoff: 10 * time.Millisecond})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		assert.NoError(t, n.Shutdown(ctx))
		for name := range n.sockets {
			assert.NoDirExists(t, leaf(name), "the leaf of %s outlived its unit", name)
		}
		if err := os.Remove(filepath.Join(unit.DefaultCgroupRoot, unitParent)); !errors.Is(err, os.ErrNotExist) {
			assert.NoError(t, err)
		}
	})
	require.NoError(t, n.StartAll(testContext(t)))
	return n
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	t.Cleanup(cancel)
	return ctx
}

// leaf is the cgroup directory of a unit.
func leaf(name string) string {
	return filepath.Join(unit.DefaultCgroupRoot, unitParent, name)
}

// readAttribute reads one interface file of a unit's leaf.
func readAttribute(t *testing.T, name, attribute string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(leaf(name), attribute))
	require.NoError(t, err)
	return strings.TrimSpace(string(content))
}

// get sends one request to a unit on a connection of its own.
func (n *node) get(ctx context.Context, name, path string) (string, error) {
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", n.sockets[name])
		},
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unit"+path, nil)
	if err != nil {
		return "", err
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return "", err
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	return string(body), nil
}

// pid returns the process id that a unit answers with, which must be the one
// the supervisor has.
func (n *node) pid(t *testing.T, name string) string {
	t.Helper()
	answered, err := n.get(testContext(t), name, "/pid")
	require.NoError(t, err, name)
	known, err := n.PID(name)
	require.NoError(t, err, name)
	require.Equal(t, strconv.Itoa(known), answered, "%s answered from a process the supervisor does not know", name)
	return answered
}

// load sends requests to a unit without a pause until halt is called. halt
// waits for at least more answers after it was called, and returns the first
// request that failed or was answered by a process other than want.
func (n *node) load(t *testing.T, name, want string) (halt func(more int) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(testContext(t))
	answers := make(chan struct{})
	failed := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			got, err := n.get(ctx, name, "/pid")
			if ctx.Err() != nil {
				return
			}
			if err == nil && got != want {
				err = fmt.Errorf("answered by process %s, want %s", got, want)
			}
			if err != nil {
				failed <- fmt.Errorf("%s: %w", name, err)
				return
			}
			select {
			case answers <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(cancel)
	return func(more int) error {
		defer cancel()
		for range more {
			select {
			case <-answers:
			case err := <-failed:
				return err
			case <-ctx.Done():
				return fmt.Errorf("%s stopped answering: %w", name, ctx.Err())
			}
		}
		return nil
	}
}
