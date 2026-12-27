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
	stderrors "errors"
	"sync"
	"testing"
	"time"

	pkgscheduler "github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// dispatchTransport serves a client's requests from in-process backends, as
// the embedded transport does.
type dispatchTransport struct {
	transport.Transport
	backends Backends
}

func (d *dispatchTransport) Request(ctx context.Context, _, method string, req interface{}) (interface{}, error) {
	return Dispatch(ctx, d.backends, method, req)
}

// remoteService is a scheduler whose open remote runs are a fixed list; a
// completion is recorded and closes the run.
type remoteService struct {
	service.SchedulerService

	mu        sync.Mutex
	open      []*pkgscheduler.RemoteRun
	completed []*service.CompleteRemoteRunRequest
	// answers, when set, are the errors the first reports get, in order; a
	// report is recorded whatever its answer.
	answers []error
}

func (s *remoteService) ListRemoteRuns(_ context.Context, req *service.ListRemoteRunsRequest) (*service.ListRemoteRunsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var runs []*pkgscheduler.RemoteRun
	for _, run := range s.open {
		for _, h := range req.Handlers {
			if run.Handler == h {
				runs = append(runs, run)
			}
		}
	}
	return &service.ListRemoteRunsResponse{Runs: runs}, nil
}

func (s *remoteService) CompleteRemoteRun(_ context.Context, req *service.CompleteRemoteRunRequest) (*service.CompleteRemoteRunResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completed = append(s.completed, req)
	if len(s.answers) > 0 {
		err := s.answers[0]
		s.answers = s.answers[1:]
		if err != nil {
			return nil, err
		}
	}
	return &service.CompleteRemoteRunResponse{JobID: req.Run.JobID}, nil
}

func (s *remoteService) results() []*service.CompleteRemoteRunRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*service.CompleteRemoteRunRequest(nil), s.completed...)
}

const renewHandler = RemoteHandlerPrefix + "renew-cert/node-a"

func openRemoteRun(jobID uint64, deadline time.Time) *pkgscheduler.RemoteRun {
	firing := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	return &pkgscheduler.RemoteRun{
		RemoteRunRef: pkgscheduler.RemoteRunRef{JobID: jobID, Firing: firing, StartedAt: firing.Add(time.Second)},
		Name:         "renew-cert",
		Handler:      renewHandler,
		Payload:      []byte(`{"node":"node-a"}`),
		Deadline:     deadline,
	}
}

func remoteWorker(t *testing.T, svc *remoteService, fn RemoteHandlerFunc) *Worker {
	t.Helper()
	client := NewRemoteRunClient(&dispatchTransport{backends: Backends{Jobs: svc}})
	w, err := NewWorker(client, map[string]RemoteHandlerFunc{renewHandler: fn}, time.Millisecond)
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}
	return w
}

// TestWorker_RunsAnOpenRunOnceAndReportsItsResult is go-quicbaas#1955: a
// client runs its job's firings, which it could not before — no handler it
// could register would ever be called.
func TestWorker_RunsAnOpenRunOnceAndReportsItsResult(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	svc := &remoteService{open: []*pkgscheduler.RemoteRun{openRemoteRun(7, deadline)}}
	var (
		calls       int
		gotPayload  string
		gotDeadline time.Time
	)
	w := remoteWorker(t, svc, func(ctx context.Context, run *RemoteRun) (*RemoteResult, error) {
		calls++
		gotPayload = string(run.Payload)
		gotDeadline, _ = ctx.Deadline()
		return &RemoteResult{Message: "renewed", Output: []byte("serial 42")}, nil
	})

	for i := 0; i < 3; i++ { // the run stays listed until the scheduler records it
		if err := w.Poll(context.Background()); err != nil {
			t.Fatalf("Poll: %v", err)
		}
		w.Wait()
	}

	if calls != 1 {
		t.Fatalf("the handler ran %d times for one run, want 1", calls)
	}
	if gotPayload != `{"node":"node-a"}` || !gotDeadline.Equal(deadline) {
		t.Fatalf("the handler got payload %q and deadline %s", gotPayload, gotDeadline)
	}
	results := svc.results()
	if len(results) != 1 {
		t.Fatalf("%d results reported, want 1", len(results))
	}
	want := svc.open[0].RemoteRunRef
	got := results[0]
	if got.Run.JobID != want.JobID || !got.Run.Firing.Equal(want.Firing) || !got.Run.StartedAt.Equal(want.StartedAt) {
		t.Fatalf("reported run %+v, want %+v", got.Run, want)
	}
	if got.Message != "renewed" || string(got.Output) != "serial 42" || got.Error != "" {
		t.Fatalf("reported %+v", got)
	}
}

// TestWorkerRetriesReportAfterTransientFailure: a report the scheduler could
// not take (503) is sent again with the same result, and the handler is not
// run again.
func TestWorkerRetriesReportAfterTransientFailure(t *testing.T) {
	svc := &remoteService{
		open:    []*pkgscheduler.RemoteRun{openRemoteRun(7, time.Now().Add(time.Minute))},
		answers: []error{sdkerrors.NewUnavailable("scheduler.CompleteRemoteRun", "the scheduler is unavailable")},
	}
	calls := 0
	w := remoteWorker(t, svc, func(context.Context, *RemoteRun) (*RemoteResult, error) {
		calls++
		return &RemoteResult{Message: "renewed", Output: []byte("serial 42")}, nil
	})
	w.reportBackoff = time.Millisecond
	var reportErrs []error
	w.OnReportError = func(_ *RemoteRun, err error) { reportErrs = append(reportErrs, err) }

	if err := w.Poll(context.Background()); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	w.Wait()

	if calls != 1 {
		t.Fatalf("the handler ran %d times for one run, want 1", calls)
	}
	results := svc.results()
	if len(results) != 2 {
		t.Fatalf("%d reports sent, want 2 (a failure, then success)", len(results))
	}
	for i, got := range results {
		if got.Run.JobID != 7 || got.Message != "renewed" || string(got.Output) != "serial 42" || got.Error != "" {
			t.Fatalf("report %d: %+v", i, got)
		}
		if got.Run != results[0].Run {
			t.Fatalf("report %d is for run %+v, want %+v", i, got.Run, results[0].Run)
		}
	}
	if len(svc.answers) != 0 {
		t.Fatalf("the run was not concluded: %d answers left", len(svc.answers))
	}
	if len(reportErrs) != 0 {
		t.Fatalf("OnReportError called with %v for a report that was taken", reportErrs)
	}
}

// A rate-limited report (HTTP 429, CodeRateLimited) is a client error that is
// retried: the handler's result is delivered once the scheduler takes it.
func TestWorkerRetriesReportAfterRateLimit(t *testing.T) {
	svc := &remoteService{
		open:    []*pkgscheduler.RemoteRun{openRemoteRun(8, time.Now().Add(time.Minute))},
		answers: []error{sdkerrors.NewRateLimited("scheduler.CompleteRemoteRun", "too many requests")},
	}
	calls := 0
	w := remoteWorker(t, svc, func(context.Context, *RemoteRun) (*RemoteResult, error) {
		calls++
		return &RemoteResult{Message: "priced"}, nil
	})
	w.reportBackoff = time.Millisecond
	var reportErrs []error
	w.OnReportError = func(_ *RemoteRun, err error) { reportErrs = append(reportErrs, err) }

	if err := w.Poll(context.Background()); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	w.Wait()

	if calls != 1 {
		t.Fatalf("the handler ran %d times for one run, want 1", calls)
	}
	results := svc.results()
	if len(results) != 2 {
		t.Fatalf("%d reports sent, want 2 (rate-limited, then taken)", len(results))
	}
	if got := results[1]; got.Run.JobID != 8 || got.Message != "priced" || got.Error != "" {
		t.Fatalf("delivered report: %+v", got)
	}
	if len(svc.answers) != 0 {
		t.Fatalf("the run was not concluded: %d answers left", len(svc.answers))
	}
	if len(reportErrs) != 0 {
		t.Fatalf("OnReportError called with %v for a report that was taken", reportErrs)
	}
}

// TestWorkerStopsReportingOnRefusal: a report the scheduler refuses (the run
// is no longer open) is not sent again, and the refusal reaches OnReportError.
func TestWorkerStopsReportingOnRefusal(t *testing.T) {
	refusal := sdkerrors.NewPreconditionFailed("scheduler.CompleteRemoteRun", "the remote run is not open")
	svc := &remoteService{
		open:    []*pkgscheduler.RemoteRun{openRemoteRun(7, time.Now().Add(time.Minute))},
		answers: []error{refusal, refusal, refusal},
	}
	calls := 0
	w := remoteWorker(t, svc, func(context.Context, *RemoteRun) (*RemoteResult, error) {
		calls++
		return &RemoteResult{Message: "renewed"}, nil
	})
	w.reportBackoff = time.Millisecond
	var reportErrs []error
	w.OnReportError = func(_ *RemoteRun, err error) { reportErrs = append(reportErrs, err) }

	if err := w.Poll(context.Background()); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	w.Wait()

	if calls != 1 {
		t.Fatalf("the handler ran %d times for one run, want 1", calls)
	}
	if results := svc.results(); len(results) != 1 {
		t.Fatalf("%d reports sent after a refusal, want 1", len(results))
	}
	if len(reportErrs) != 1 || !stderrors.Is(reportErrs[0], refusal) {
		t.Fatalf("OnReportError got %v, want the refusal once", reportErrs)
	}
}

// stalledRemoteService is a scheduler whose CompleteRemoteRun records the
// report and then hangs until the caller's context ends.
type stalledRemoteService struct {
	*remoteService
}

func (s stalledRemoteService) CompleteRemoteRun(ctx context.Context, req *service.CompleteRemoteRunRequest) (*service.CompleteRemoteRunResponse, error) {
	s.mu.Lock()
	s.completed = append(s.completed, req)
	s.mu.Unlock()
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestWorkerReportBoundedByRunDeadline: a report to a scheduler that does not
// answer is abandoned at the run's deadline, after which the scheduler no
// longer takes the result, and the failure reaches OnReportError once.
func TestWorkerReportBoundedByRunDeadline(t *testing.T) {
	deadline := time.Now().Add(200 * time.Millisecond)
	svc := &remoteService{open: []*pkgscheduler.RemoteRun{openRemoteRun(7, deadline)}}
	client := NewRemoteRunClient(&dispatchTransport{backends: Backends{Jobs: stalledRemoteService{svc}}})
	w, err := NewWorker(client, map[string]RemoteHandlerFunc{renewHandler: func(context.Context, *RemoteRun) (*RemoteResult, error) {
		return &RemoteResult{Message: "renewed"}, nil
	}}, time.Millisecond)
	if err != nil {
		t.Fatalf("NewWorker: %v", err)
	}
	w.reportBackoff = time.Millisecond
	var reportErrs []error
	w.OnReportError = func(_ *RemoteRun, err error) { reportErrs = append(reportErrs, err) }

	// The worker's own context never ends during the run; it is cancelled
	// only to release a report the deadline failed to bound.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.Poll(ctx); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	waited := make(chan struct{})
	go func() {
		w.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("the report outlived the run's deadline")
	}
	if late := time.Since(deadline); late > 2*time.Second {
		t.Fatalf("Wait returned %s after the run's deadline", late)
	}
	if len(svc.results()) == 0 {
		t.Fatal("no report was sent")
	}
	if len(reportErrs) != 1 {
		t.Fatalf("OnReportError called %d times (%v), want once", len(reportErrs), reportErrs)
	}
}

// A schedule change moves the firing a running job is listed under; the run is
// the same one and is not handed to the handler again.
func TestWorker_ARunListedUnderANewFiringRunsOnce(t *testing.T) {
	svc := &remoteService{open: []*pkgscheduler.RemoteRun{openRemoteRun(7, time.Now().Add(time.Minute))}}
	calls := 0
	w := remoteWorker(t, svc, func(context.Context, *RemoteRun) (*RemoteResult, error) {
		calls++
		return &RemoteResult{Message: "renewed"}, nil
	})

	if err := w.Poll(context.Background()); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	w.Wait()
	svc.mu.Lock()
	svc.open[0].Firing = svc.open[0].Firing.Add(30 * time.Minute)
	svc.mu.Unlock()
	if err := w.Poll(context.Background()); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	w.Wait()

	if calls != 1 {
		t.Fatalf("the handler ran %d times for one run, want 1", calls)
	}
	if results := svc.results(); len(results) != 1 {
		t.Fatalf("%d results reported, want 1", len(results))
	}
}

func TestWorker_AFailedOrPanickingHandlerFailsTheRun(t *testing.T) {
	for name, fn := range map[string]RemoteHandlerFunc{
		"error": func(context.Context, *RemoteRun) (*RemoteResult, error) {
			return nil, stderrors.New("acme order refused")
		},
		"panic": func(context.Context, *RemoteRun) (*RemoteResult, error) { panic("boom") },
	} {
		t.Run(name, func(t *testing.T) {
			svc := &remoteService{open: []*pkgscheduler.RemoteRun{openRemoteRun(7, time.Now().Add(time.Minute))}}
			w := remoteWorker(t, svc, fn)
			if err := w.Poll(context.Background()); err != nil {
				t.Fatalf("Poll: %v", err)
			}
			w.Wait()
			results := svc.results()
			if len(results) != 1 || results[0].Error == "" {
				t.Fatalf("reported %+v, want one failed run", results)
			}
		})
	}
}

func TestWorker_RunReturnsWhenItsContextEnds(t *testing.T) {
	svc := &remoteService{}
	w := remoteWorker(t, svc, func(context.Context, *RemoteRun) (*RemoteResult, error) { return nil, nil })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := w.Run(ctx); !stderrors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run returned %v", err)
	}
}

func TestNewWorker_RefusesALocalHandlerName(t *testing.T) {
	client := NewRemoteRunClient(&dispatchTransport{backends: Backends{Jobs: &remoteService{}}})
	if _, err := NewWorker(client, map[string]RemoteHandlerFunc{"renew-cert": func(context.Context, *RemoteRun) (*RemoteResult, error) {
		return nil, nil
	}}, 0); err == nil {
		t.Fatal("a handler without the remote: prefix was accepted")
	}
}

func TestDispatch_RemoteRunsNeedAServiceThatServesThem(t *testing.T) {
	type jobsOnly struct{ service.SchedulerService }
	_, err := Dispatch(context.Background(), Backends{Jobs: jobsOnly{}}, "ListRemoteRuns",
		&ListRemoteRunsRequest{Handlers: []string{renewHandler}})
	if err == nil {
		t.Fatal("a scheduler without remote runs served ListRemoteRuns")
	}
}
