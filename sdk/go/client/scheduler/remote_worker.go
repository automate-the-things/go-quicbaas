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

package scheduler

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// RemoteResult is a remote handler's successful result.
type RemoteResult struct {
	Message string
	Output  []byte
}

// RemoteHandlerFunc runs one remote run. Its context ends at the run's
// deadline. A non-nil error fails the run.
type RemoteHandlerFunc func(ctx context.Context, run *RemoteRun) (*RemoteResult, error)

// DefaultRemotePollInterval is how often a Worker lists its open runs.
const DefaultRemotePollInterval = 5 * time.Second

// The wait before a failed report is sent again starts at
// defaultReportBackoff and doubles up to maxReportBackoff.
const (
	defaultReportBackoff = 250 * time.Millisecond
	maxReportBackoff     = 5 * time.Second
)

// Worker runs the firings of a client's remote handlers: each poll lists the
// handlers' open runs, runs every run it has not started, and reports each
// result. A report the scheduler could not take is kept and sent again, with
// backoff, until the run's deadline; the handler is never run again for it. Give each worker its own handler names (one per node, say): two
// workers polling one name may both run a firing, and only one result counts.
type Worker struct {
	client   RemoteRunClient
	handlers map[string]RemoteHandlerFunc
	names    []string
	interval time.Duration

	// OnReportError, when set, is told of a result the scheduler refused or
	// could not be reached for: it is called once per run, with the last
	// error, after the worker has stopped retrying the report.
	OnReportError func(run *RemoteRun, err error)

	// reportBackoff is the first wait before a failed report is sent again;
	// zero means defaultReportBackoff.
	reportBackoff time.Duration

	mu      sync.Mutex
	started map[string]struct{}
	wg      sync.WaitGroup
}

// NewWorker returns a worker for the named remote handlers. Every name must
// carry RemoteHandlerPrefix. A zero interval is DefaultRemotePollInterval.
func NewWorker(c RemoteRunClient, handlers map[string]RemoteHandlerFunc, interval time.Duration) (*Worker, error) {
	if c == nil || len(handlers) == 0 {
		return nil, errors.NewInvalidInput("scheduler.NewWorker", "a client and at least one handler are required")
	}
	w := &Worker{client: c, handlers: handlers, interval: interval, started: map[string]struct{}{}}
	for name, fn := range handlers {
		if !strings.HasPrefix(name, RemoteHandlerPrefix) || len(name) == len(RemoteHandlerPrefix) || fn == nil {
			return nil, errors.NewInvalidInput("scheduler.NewWorker",
				fmt.Sprintf("handler %q needs the %s prefix and a function", name, RemoteHandlerPrefix))
		}
		w.names = append(w.names, name)
	}
	if w.interval <= 0 {
		w.interval = DefaultRemotePollInterval
	}
	return w, nil
}

func runKey(r RemoteRunRef) string {
	// Firing is left out: a schedule update moves it while the run still runs.
	return strconv.FormatUint(r.JobID, 10) + "/" + strconv.FormatInt(r.StartedAt.UnixNano(), 10)
}

// Poll lists the open runs once and starts each run not yet started. It does
// not wait for them; Wait does.
func (w *Worker) Poll(ctx context.Context) error {
	runs, err := w.client.ListRemoteRuns(ctx, w.names)
	if err != nil {
		return err
	}
	listed := make(map[string]struct{}, len(runs))
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, run := range runs {
		key := runKey(run.RemoteRunRef)
		listed[key] = struct{}{}
		if _, ok := w.started[key]; ok {
			continue
		}
		fn, ok := w.handlers[run.Handler]
		if !ok {
			continue
		}
		w.started[key] = struct{}{}
		w.wg.Add(1)
		go w.execute(ctx, fn, run)
	}
	// A run no longer listed is concluded; forget it. One still listed after
	// its result stays started, so it is never run twice.
	for key := range w.started {
		if _, ok := listed[key]; !ok {
			delete(w.started, key)
		}
	}
	return nil
}

func (w *Worker) execute(ctx context.Context, fn RemoteHandlerFunc, run *RemoteRun) {
	defer w.wg.Done()
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if !run.Deadline.IsZero() {
		runCtx, cancel = context.WithDeadline(ctx, run.Deadline)
	}
	result, err := callRemoteHandler(runCtx, fn, run)
	cancel()

	report := &CompleteRemoteRunRequest{Run: run.RemoteRunRef}
	switch {
	case err != nil:
		report.Error = err.Error()
	case result != nil:
		report.Message, report.Output = result.Message, result.Output
	}
	// The report is bounded by the run's deadline too: past it the scheduler
	// no longer accepts the result, so neither a CompleteRemoteRun call nor
	// the wait between retries outlives it.
	reportCtx, cancelReport := ctx, context.CancelFunc(func() {})
	if !run.Deadline.IsZero() {
		reportCtx, cancelReport = context.WithDeadline(ctx, run.Deadline)
	}
	defer cancelReport()
	w.report(reportCtx, run, report)
}

// report sends a run's result. While the scheduler cannot take it (any
// failure but a client-class refusal, such as the run no longer being open),
// it waits and sends the same report again, never running the handler again.
// It gives up when ctx ends or when the next attempt would start after the
// run's deadline, and then tells OnReportError, once, of the last error.
func (w *Worker) report(ctx context.Context, run *RemoteRun, report *CompleteRemoteRunRequest) {
	backoff := w.reportBackoff
	if backoff <= 0 {
		backoff = defaultReportBackoff
	}
	for {
		err := w.client.CompleteRemoteRun(ctx, report)
		if err == nil {
			return
		}
		// A rate-limited report (HTTP 429) is a client error the scheduler
		// asks us to retry: only a client error that is not retryable ends it.
		if (errors.IsClientError(err) && !errors.IsRetryable(err)) || ctx.Err() != nil ||
			(!run.Deadline.IsZero() && time.Now().Add(backoff).After(run.Deadline)) {
			if w.OnReportError != nil {
				w.OnReportError(run, err)
			}
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			if w.OnReportError != nil {
				w.OnReportError(run, err)
			}
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, maxReportBackoff)
	}
}

func callRemoteHandler(ctx context.Context, fn RemoteHandlerFunc, run *RemoteRun) (result *RemoteResult, err error) {
	defer func() {
		if p := recover(); p != nil {
			result, err = nil, fmt.Errorf("remote handler %s panicked: %v", run.Handler, p)
		}
	}()
	return fn(ctx, run)
}

// Run polls every interval until ctx ends, then waits for the runs it
// started and returns ctx's error. A failed poll is retried on the next tick.
func (w *Worker) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		_ = w.Poll(ctx)
		select {
		case <-ctx.Done():
			w.Wait()
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Wait blocks until every run the worker started has reported.
func (w *Worker) Wait() { w.wg.Wait() }
