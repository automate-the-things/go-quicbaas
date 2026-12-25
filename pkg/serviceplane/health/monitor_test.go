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

package health

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// script is what a scripted command does on its nth run, counted from 0.
type script func(ctx context.Context, n int) (int, error)

// exits exits with each code in turn, then with the last one for ever.
func exits(codes ...int) script {
	return func(_ context.Context, n int) (int, error) { return codes[min(n, len(codes)-1)], nil }
}

// blocks answers only when its context ends.
func blocks(ctx context.Context, _ int) (int, error) {
	<-ctx.Done()
	return 0, ctx.Err()
}

// node is the Execer and the Sink of a monitor under test. A command's first
// element is the key of its script. Times are counted from the node's making.
type node struct {
	t       *testing.T
	began   time.Time
	scripts map[string]script
	// onReport, when set, runs inside each call of the sink.
	onReport func(container string)

	mu        sync.Mutex
	runs      map[string][]time.Duration
	running   map[string]bool
	ended     []error
	reports   map[string][]string
	reporting map[string]bool
}

func newNode(t *testing.T, scripts map[string]script) *node {
	return &node{
		t: t, began: time.Now(), scripts: scripts,
		runs: map[string][]time.Duration{}, running: map[string]bool{},
		reports: map[string][]string{}, reporting: map[string]bool{},
	}
}

func (n *node) Exec(ctx context.Context, container string, command []string) (int, error) {
	key := command[0]
	n.mu.Lock()
	count := len(n.runs[key])
	n.runs[key] = append(n.runs[key], time.Since(n.began))
	assert.False(n.t, n.running[key], "two runs of %s overlap", key)
	n.running[key] = true
	n.mu.Unlock()

	code, err := n.scripts[key](ctx, count)

	n.mu.Lock()
	defer n.mu.Unlock()
	n.running[key] = false
	n.ended = append(n.ended, ctx.Err())
	return code, err
}

func (n *node) Ready(container string, ready bool, reason string) {
	if ready {
		n.report(container, "ready"+reason)
		return
	}
	n.report(container, "unready: "+reason)
}

func (n *node) Failed(container, reason string) { n.report(container, "failed: "+reason) }

func (n *node) report(container, what string) {
	n.mu.Lock()
	n.reports[container] = append(n.reports[container], fmt.Sprintf("%s %s", time.Since(n.began), what))
	assert.False(n.t, n.reporting[container], "two reports of %s overlap", container)
	n.reporting[container] = true
	n.mu.Unlock()
	if n.onReport != nil {
		n.onReport(container)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.reporting[container] = false
}

// until sleeps until d after the node's making, and until every loop waits.
func (n *node) until(d time.Duration) {
	time.Sleep(time.Until(n.began.Add(d)))
	synctest.Wait()
}

func (n *node) runsOf(key string) []time.Duration {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]time.Duration(nil), n.runs[key]...)
}

func (n *node) reportsOf(container string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.reports[container]...)
}

// start starts a monitor over the node, which ends with the test.
func (n *node) start(containers ...serviceplane.Container) *Monitor {
	n.t.Helper()
	m, err := NewMonitor(Config{Containers: containers, Execer: n, Sink: n})
	require.NoError(n.t, err)
	require.NoError(n.t, m.Start(context.Background()))
	n.t.Cleanup(m.Stop)
	return m
}

// execProbe runs the script key every period seconds, with the thresholds.
func execProbe(key string, period, failures, successes int) *serviceplane.Probe {
	return &serviceplane.Probe{
		Exec:             &serviceplane.ExecProbe{Command: []string{key}},
		PeriodSeconds:    new(period),
		FailureThreshold: new(failures),
		SuccessThreshold: new(successes),
	}
}

func delayed(p *serviceplane.Probe, delay int) *serviceplane.Probe {
	p.InitialDelaySeconds = new(delay)
	return p
}

func timed(p *serviceplane.Probe, timeout int) *serviceplane.Probe {
	p.TimeoutSeconds = new(timeout)
	return p
}

// secs is each n in seconds.
func secs(ns ...int) []time.Duration {
	ds := make([]time.Duration, len(ns))
	for i, n := range ns {
		ds[i] = time.Duration(n) * time.Second
	}
	return ds
}

// between is a moment after the tick at n seconds and before the next.
func between(n int) time.Duration { return time.Duration(n)*time.Second + time.Second/2 }

func TestMonitor_StartupGatesLivenessAndReadiness(t *testing.T) {
	t.Run("neither runs until startup succeeds, then both do", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"startup": exits(1, 1, 0), "live": exits(0), "ready": exits(0)})
			n.start(serviceplane.Container{
				Name:           "main",
				StartupProbe:   execProbe("startup", 2, 3, 1),
				LivenessProbe:  delayed(execProbe("live", 3, 1, 1), 1),
				ReadinessProbe: execProbe("ready", 4, 1, 1),
			})
			n.until(between(3))
			assert.Equal(t, secs(0, 2), n.runsOf("startup"))
			assert.Empty(t, n.runsOf("live"))
			assert.Empty(t, n.runsOf("ready"))
			assert.Empty(t, n.reportsOf("main"))

			n.until(between(12))
			assert.Equal(t, secs(0, 2, 4), n.runsOf("startup"), "startup runs no more after it succeeded")
			assert.Equal(t, secs(4, 7, 10), n.runsOf("live"))
			assert.Equal(t, secs(4, 8, 12), n.runsOf("ready"))
			assert.Equal(t, []string{"4s ready"}, n.reportsOf("main"))
		})
	})

	t.Run("a failed startup ends the container's probes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"startup": exits(1, 7), "live": exits(0), "ready": exits(0)})
			n.start(serviceplane.Container{
				Name:           "main",
				StartupProbe:   execProbe("startup", 2, 2, 1),
				LivenessProbe:  execProbe("live", 1, 1, 1),
				ReadinessProbe: execProbe("ready", 1, 1, 1),
			})
			n.until(between(60))
			assert.Equal(t, secs(0, 2), n.runsOf("startup"))
			assert.Empty(t, n.runsOf("live"))
			assert.Empty(t, n.runsOf("ready"))
			assert.Equal(t, []string{"2s failed: startup probe: command exited with code 7"}, n.reportsOf("main"))
		})
	})

	t.Run("startup counts results in a row", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"startup": exits(1, 0, 1, 0, 0)})
			n.start(serviceplane.Container{Name: "main", StartupProbe: execProbe("startup", 1, 2, 2)})
			n.until(between(3))
			assert.Empty(t, n.reportsOf("main"))
			n.until(between(20))
			assert.Equal(t, secs(0, 1, 2, 3, 4), n.runsOf("startup"))
			assert.Equal(t, []string{"4s ready"}, n.reportsOf("main"))
		})
	})

	t.Run("startup without readiness reports ready", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"startup": exits(1, 0), "live": exits(1)})
			n.start(serviceplane.Container{
				Name:          "main",
				StartupProbe:  execProbe("startup", 1, 3, 1),
				LivenessProbe: execProbe("live", 1, 1, 1),
			})
			n.until(between(10))
			assert.Equal(t, []string{
				"1s ready",
				"1s failed: liveness probe: command exited with code 1",
			}, n.reportsOf("main"))
		})
	})

	t.Run("an initial delay longer than startup is honoured", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"startup": exits(0), "live": exits(0), "ready": exits(0)})
			n.start(serviceplane.Container{
				Name:           "main",
				StartupProbe:   delayed(execProbe("startup", 1, 1, 1), 2),
				LivenessProbe:  delayed(execProbe("live", 3, 1, 1), 5),
				ReadinessProbe: execProbe("ready", 4, 1, 1),
			})
			n.until(between(9))
			assert.Equal(t, secs(2), n.runsOf("startup"))
			assert.Equal(t, secs(5, 8), n.runsOf("live"))
			assert.Equal(t, secs(2, 6), n.runsOf("ready"))
		})
	})
}

func TestMonitor_Thresholds(t *testing.T) {
	t.Run("readiness", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"ready": exits(
				0, 1, 0, 0, // one success is not enough; ready at 3
				1, 1, 0, // two failures and a success: nothing
				4, 5, 6, 7, 8, 9, // unready at 9, once
				0, 1, // one success is not enough
				0, 0, 0, // ready at 16, once
			)})
			n.start(serviceplane.Container{Name: "main", ReadinessProbe: execProbe("ready", 1, 3, 2)})
			ready := "3s ready"
			unready := "9s unready: readiness probe: command exited with code 6"

			n.until(between(2))
			assert.Empty(t, n.reportsOf("main"))
			n.until(between(8))
			assert.Equal(t, []string{ready}, n.reportsOf("main"))
			n.until(between(15))
			assert.Equal(t, []string{ready, unready}, n.reportsOf("main"))
			n.until(between(30))
			assert.Equal(t, []string{ready, unready, "16s ready"}, n.reportsOf("main"))
		})
	})

	t.Run("readiness of a container that is never ready", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"ready": exits(
				1, 1, // not enough failures
				0, 1, 1, 5, // not ready at 5, once
				6, 6, 6, 6,
				0, 0, // ready at 11
			)})
			n.start(serviceplane.Container{Name: "main", ReadinessProbe: execProbe("ready", 1, 3, 2)})
			unready := "5s unready: readiness probe: command exited with code 5"

			n.until(between(4))
			assert.Empty(t, n.reportsOf("main"))
			n.until(between(10))
			assert.Equal(t, []string{unready}, n.reportsOf("main"))
			n.until(between(30))
			assert.Equal(t, []string{unready, "11s ready"}, n.reportsOf("main"))
		})
	})

	t.Run("liveness", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"live": exits(
				0, 1, 0, // one failure is not enough
				1, 2, 3, 3, // failed at 4, once
				0, 1, 1, 1, // one success is no recovery
				0, 0, // recovered at 12
				1, 4, 4, // failed again at 14
			)})
			n.start(serviceplane.Container{Name: "main", LivenessProbe: execProbe("live", 1, 2, 2)})
			first := "4s failed: liveness probe: command exited with code 2"

			n.until(between(3))
			assert.Empty(t, n.reportsOf("main"))
			n.until(between(13))
			assert.Equal(t, []string{first}, n.reportsOf("main"))
			n.until(between(30))
			assert.Equal(t, []string{first, "14s failed: liveness probe: command exited with code 4"}, n.reportsOf("main"))
			assert.Len(t, n.runsOf("live"), 31, "the loop goes on after a failure")
		})
	})

	t.Run("defaults", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"live": exits(1), "ready": blocks})
			n.start(serviceplane.Container{
				Name:           "main",
				LivenessProbe:  &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: []string{"live"}}},
				ReadinessProbe: &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: []string{"ready"}}},
			})
			n.until(time.Second / 2)
			assert.Equal(t, secs(0), n.runsOf("live"), "the first run waits for nothing")
			assert.True(t, n.isRunning("ready"))
			n.until(between(1))
			assert.False(t, n.isRunning("ready"), "a run is bounded by 1 second")
			n.until(between(19))
			assert.Equal(t, secs(0, 10), n.runsOf("live"))
			assert.Empty(t, n.reportsOf("main"))
			n.until(between(20))
			assert.Equal(t, secs(0, 10, 20), n.runsOf("live"))
			assert.Equal(t, []string{"20s failed: liveness probe: command exited with code 1"}, n.reportsOf("main"))
		})
	})

	t.Run("a run that reaches its timeout has failed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"live": blocks})
			n.start(serviceplane.Container{Name: "main", LivenessProbe: timed(execProbe("live", 5, 2, 1), 2)})
			n.until(between(6))
			assert.Empty(t, n.reportsOf("main"))
			n.until(between(7))
			assert.Equal(t, []string{"7s failed: liveness probe: exec: context deadline exceeded"}, n.reportsOf("main"))
		})
	})

	t.Run("a run longer than the period delays the next and overlaps none", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"live": blocks})
			n.start(serviceplane.Container{Name: "main", LivenessProbe: timed(execProbe("live", 5, 9, 1), 7)})
			n.until(between(20))
			assert.Equal(t, secs(0, 7, 14), n.runsOf("live"))
		})
	})

	t.Run("the longest timings a manifest can hold", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"live": exits(1), "ready": exits(0)})
			n.start(serviceplane.Container{
				Name:           "main",
				LivenessProbe:  timed(execProbe("live", math.MaxInt, 1, 1), math.MaxInt),
				ReadinessProbe: delayed(execProbe("ready", 1, 1, 1), math.MaxInt),
			})
			n.until(24 * time.Hour)
			assert.Equal(t, secs(0), n.runsOf("live"))
			assert.Empty(t, n.runsOf("ready"))
			assert.Equal(t, []string{"0s failed: liveness probe: command exited with code 1"}, n.reportsOf("main"))
		})
	})
}

func (n *node) isRunning(key string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.running[key]
}

func TestMonitor_ContainersAreIndependent(t *testing.T) {
	main := serviceplane.Container{
		Name:           "main",
		LivenessProbe:  execProbe("main-live", 2, 2, 1),
		ReadinessProbe: execProbe("main-ready", 1, 2, 1),
	}
	sidecar := serviceplane.Container{
		Name:           "sidecar",
		StartupProbe:   execProbe("side-startup", 1, 2, 1),
		ReadinessProbe: timed(execProbe("side-ready", 1, 1, 1), 3),
	}
	scripts := map[string]script{
		"main-live":    exits(0, 0, 0, 1, 1, 0),
		"main-ready":   exits(1, 0, 0, 0, 1, 1, 0),
		"side-startup": exits(1, 0),
		"side-ready": func(ctx context.Context, n int) (int, error) {
			if n == 0 {
				return 0, nil
			}
			return blocks(ctx, n)
		},
	}
	// observe runs the containers for 20 seconds; the sink holds each report
	// of the sidecar for a minute when slow is set.
	observe := func(t *testing.T, slow bool, containers ...serviceplane.Container) (n *node) {
		synctest.Test(t, func(t *testing.T) {
			n = newNode(t, scripts)
			if slow {
				n.onReport = func(container string) {
					if container == "sidecar" {
						time.Sleep(time.Minute)
					}
				}
			}
			n.start(containers...)
			n.until(between(20))
		})
		return n
	}

	alone := observe(t, false, main)
	require.Equal(t, []string{
		"1s ready",
		"5s unready: readiness probe: command exited with code 1",
		"6s ready",
		"8s failed: liveness probe: command exited with code 1",
	}, alone.reportsOf("main"))

	for _, slow := range []bool{false, true} {
		t.Run(fmt.Sprintf("slow sink %t", slow), func(t *testing.T) {
			both := observe(t, slow, main, sidecar)
			for _, key := range []string{"main-live", "main-ready"} {
				assert.Equal(t, alone.runsOf(key), both.runsOf(key), key)
			}
			assert.Equal(t, alone.reportsOf("main"), both.reportsOf("main"))
			want := []string{"1s ready"}
			if !slow {
				want = append(want, "5s unready: readiness probe: exec: context deadline exceeded")
			}
			assert.Equal(t, want, both.reportsOf("sidecar"))
		})
	}
}

// TestMonitor_ReportsOfAContainerNeverOverlap has the liveness and the
// readiness probe of one container report at the same tick to a slow sink; the
// node refuses two reports of one container at once.
func TestMonitor_ReportsOfAContainerNeverOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newNode(t, map[string]script{"live": exits(1), "ready": exits(0)})
		n.onReport = func(string) { time.Sleep(5 * time.Second) }
		n.start(serviceplane.Container{
			Name:           "main",
			LivenessProbe:  execProbe("live", 1, 1, 1),
			ReadinessProbe: execProbe("ready", 1, 1, 1),
		})
		n.until(between(3))
		assert.Len(t, n.reportsOf("main"), 1)
		n.until(between(20))
		assert.Len(t, n.reportsOf("main"), 2)
	})
}

func TestMonitor_StopEndsEveryLoop(t *testing.T) {
	// Every failure of these would be reported, but for the readiness probe,
	// which ends one failure short of its threshold.
	probed := func() []serviceplane.Container {
		return []serviceplane.Container{
			{Name: "main", LivenessProbe: timed(execProbe("blocked", 1, 1, 1), 30), ReadinessProbe: execProbe("ready", 1, 4, 1)},
			{Name: "sidecar", StartupProbe: timed(execProbe("startup", 1, 1, 1), 30), LivenessProbe: execProbe("never", 1, 1, 1)},
			{Name: "late", LivenessProbe: delayed(execProbe("never", 1, 1, 1), 40)},
		}
	}
	scripts := map[string]script{"blocked": blocks, "startup": blocks, "ready": exits(1), "never": exits(1)}
	quiet := func(t *testing.T, n *node) {
		t.Helper()
		n.until(between(120))
		assert.Equal(t, secs(0), n.runsOf("blocked"))
		assert.Equal(t, secs(0), n.runsOf("startup"))
		assert.Equal(t, secs(0, 1, 2), n.runsOf("ready"))
		assert.Empty(t, n.runsOf("never"))
		assert.Empty(t, n.reports)
		canceled := 0
		for _, err := range n.ended {
			if errors.Is(err, context.Canceled) {
				canceled++
			}
		}
		assert.Equal(t, 2, canceled, "the blocked runs are cancelled")
	}

	t.Run("Stop during a blocked run", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, scripts)
			m := n.start(probed()...)
			n.until(between(2))
			m.Stop()
			assert.Equal(t, between(2), time.Since(n.began), "Stop waits for no timeout")
			assert.False(t, n.isRunning("blocked"))
			assert.False(t, n.isRunning("startup"))
			m.Stop()
			quiet(t, n)
		})
	})

	t.Run("the end of Start's context", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, scripts)
			m, err := NewMonitor(Config{Containers: probed(), Execer: n, Sink: n})
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			require.NoError(t, m.Start(ctx))
			n.until(between(2))
			cancel()
			// No Stop: synctest fails the test if a loop is left.
			quiet(t, n)
		})
	})

	t.Run("a context that ended before Start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, scripts)
			m, err := NewMonitor(Config{Containers: probed(), Execer: n, Sink: n})
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			require.NoError(t, m.Start(ctx))
			n.until(between(120))
			assert.Empty(t, n.runs)
			assert.Empty(t, n.reports)
		})
	})

	t.Run("Stop waits for a report and drops the one behind it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"live": exits(1), "ready": exits(0)})
			n.onReport = func(string) { time.Sleep(10 * time.Second) }
			m := n.start(serviceplane.Container{
				Name:           "main",
				LivenessProbe:  execProbe("live", 1, 1, 1),
				ReadinessProbe: execProbe("ready", 1, 1, 1),
			})
			n.until(between(2))
			m.Stop()
			assert.Equal(t, 10*time.Second, time.Since(n.began))
			n.until(between(60))
			assert.Len(t, n.reportsOf("main"), 1)
		})
	})

	t.Run("Stop before Start", func(t *testing.T) {
		m, err := NewMonitor(Config{Sink: newNode(t, nil)})
		require.NoError(t, err)
		m.Stop()
		m.Stop()
		assert.ErrorIs(t, m.Start(t.Context()), ErrConfig)
	})
}

func TestNewMonitor_RefusesWhatItCannotRun(t *testing.T) {
	n := newNode(t, nil)
	noRoute := errors.New("no route")
	address := func(string) (string, error) { return "127.0.0.1:80", nil }
	exec := &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: []string{"check"}}}
	get := &serviceplane.Probe{HTTPGet: &serviceplane.HTTPGetProbe{Path: "/", Port: "web"}}
	dial := &serviceplane.Probe{TCPSocket: &serviceplane.TCPSocketProbe{Port: "web"}}
	outOfRange := func(set func(p *serviceplane.Probe)) *serviceplane.Probe {
		p := *exec
		set(&p)
		return &p
	}

	for _, tc := range []struct {
		name  string
		cfg   Config
		probe *serviceplane.Probe
		wraps error
	}{
		{name: "exec without an Execer", cfg: Config{Sink: n, Address: address}, probe: exec},
		{name: "httpGet without an Address", cfg: Config{Sink: n, Execer: n}, probe: get},
		{name: "tcpSocket without an Address", cfg: Config{Sink: n, Execer: n}, probe: dial},
		{
			name: "httpGet whose port has no address", probe: get, wraps: noRoute,
			cfg: Config{Sink: n, Address: func(string) (string, error) { return "", noRoute }},
		},
		{
			name: "tcpSocket whose port has no address", probe: dial, wraps: noRoute,
			cfg: Config{Sink: n, Address: func(string) (string, error) { return "", noRoute }},
		},
		{
			name: "an empty address", probe: dial,
			cfg: Config{Sink: n, Address: func(string) (string, error) { return "", nil }},
		},
		{name: "no handler", cfg: Config{Sink: n, Execer: n, Address: address}, probe: &serviceplane.Probe{}},
		{
			name: "a period of 0", cfg: Config{Sink: n, Execer: n},
			probe: outOfRange(func(p *serviceplane.Probe) { p.PeriodSeconds = new(0) }),
		},
		{
			name: "a failure threshold of 0", cfg: Config{Sink: n, Execer: n},
			probe: outOfRange(func(p *serviceplane.Probe) { p.FailureThreshold = new(0) }),
		},
	} {
		for kind, set := range map[string]func(c *serviceplane.Container){
			"startup probe":   func(c *serviceplane.Container) { c.StartupProbe = tc.probe },
			"liveness probe":  func(c *serviceplane.Container) { c.LivenessProbe = tc.probe },
			"readiness probe": func(c *serviceplane.Container) { c.ReadinessProbe = tc.probe },
		} {
			t.Run(tc.name+", "+kind, func(t *testing.T) {
				bad := serviceplane.Container{Name: "sidecar"}
				set(&bad)
				cfg := tc.cfg
				cfg.Containers = []serviceplane.Container{{Name: "main"}, bad}
				m, err := NewMonitor(cfg)
				require.ErrorIs(t, err, ErrConfig)
				assert.Nil(t, m)
				assert.Contains(t, err.Error(), `"sidecar"`)
				assert.Contains(t, err.Error(), kind)
				if tc.wraps != nil {
					assert.ErrorIs(t, err, tc.wraps)
				}
			})
		}
	}

	t.Run("no Sink", func(t *testing.T) {
		_, err := NewMonitor(Config{Execer: n, Address: address})
		assert.ErrorIs(t, err, ErrConfig)
	})

	t.Run("a second Start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			n := newNode(t, map[string]script{"live": exits(0)})
			m := n.start(serviceplane.Container{Name: "main", LivenessProbe: execProbe("live", 1, 1, 1)})
			require.ErrorIs(t, m.Start(t.Context()), ErrConfig)
			n.until(between(2))
			assert.Equal(t, secs(0, 1, 2), n.runsOf("live"), "the refused Start started nothing")
			m.Stop()
			assert.ErrorIs(t, m.Start(t.Context()), ErrConfig, "a Start after Stop")
		})
	})
}

// TestNewMonitor_BuildsTheHandlers checks that each probe gets the handler it
// sets, a port its address, and a container without a probe no loop.
func TestNewMonitor_BuildsTheHandlers(t *testing.T) {
	n := newNode(t, nil)
	m, err := NewMonitor(Config{
		Containers: []serviceplane.Container{{Name: "plain"}, {
			Name:           "main",
			StartupProbe:   &serviceplane.Probe{Exec: &serviceplane.ExecProbe{Command: []string{"check", "-v"}}},
			LivenessProbe:  &serviceplane.Probe{TCPSocket: &serviceplane.TCPSocketProbe{Port: "db"}},
			ReadinessProbe: &serviceplane.Probe{HTTPGet: &serviceplane.HTTPGetProbe{Path: "/ready", Port: "web"}},
		}},
		Execer:  n,
		Address: func(port string) (string, error) { return port + ".test:1", nil },
		Sink:    n,
	})
	require.NoError(t, err)
	require.Len(t, m.containers, 1)
	c := m.containers[0]
	assert.Equal(t, &ExecHandler{Execer: n, Container: "main", Command: []string{"check", "-v"}}, c.startup.handler)
	assert.Equal(t, &TCPSocketHandler{Address: "db.test:1"}, c.liveness.handler)
	assert.Equal(t, &HTTPGetHandler{Address: "web.test:1", Path: "/ready"}, c.readiness.handler)
}
