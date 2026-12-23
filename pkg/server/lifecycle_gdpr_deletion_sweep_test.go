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

package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// countingDeletionProcessor records each pass; it fails every pass when err
// is set.
type countingDeletionProcessor struct {
	passes chan struct{}
	report iam.ExpiredDeletionReport
	err    error
}

func (p *countingDeletionProcessor) ProcessExpiredDeletions(ctx context.Context, _ time.Time) (iam.ExpiredDeletionReport, error) {
	if _, ok := ctx.Deadline(); !ok {
		panic("a GDPR deletion pass ran without a deadline")
	}
	select {
	case p.passes <- struct{}{}:
	default:
	}
	return p.report, p.err
}

func TestRunGDPRDeletionSweep_ProcessesOnEveryTickUntilCancelled(t *testing.T) {
	t.Parallel()
	srv := &Server{logger: newDrainTestLogger(t)}
	processor := &countingDeletionProcessor{
		passes: make(chan struct{}, 2),
		report: iam.ExpiredDeletionReport{Processed: 1, Failed: 1},
		err:    errors.New("store unreachable"),
	}
	tick := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.runGDPRDeletionSweep(ctx, processor, tick)
	}()

	// A failing pass does not stop the loop: the next tick runs another.
	for range 2 {
		tick <- time.Time{}
		<-processor.passes
	}
	cancel()
	<-done
}

func TestGDPRDeletionSweep_OnlyTheServerBuiltComponentsCarryAManager(t *testing.T) {
	t.Parallel()
	if gdprManagerOf(nil) != nil {
		t.Fatal("no IAM components yielded a GDPR manager")
	}
	// A partial implementation whose GetGDPRManager would panic if called.
	type partialIAMComponents struct{ service.IAMComponents }
	if gdprManagerOf(&partialIAMComponents{}) != nil {
		t.Fatal("a partial IAMComponents yielded a GDPR manager")
	}
	if gdprManagerOf(&iamComponents{}) != nil {
		t.Fatal("components built without GDPR yielded a GDPR manager")
	}
}

func TestStartGDPRDeletionSweep_RestartsAndStopsCleanly(t *testing.T) {
	t.Parallel()
	srv := &Server{logger: newDrainTestLogger(t)}
	processor := &countingDeletionProcessor{passes: make(chan struct{}, 1)}

	srv.startGDPRDeletionSweep(processor)
	first := srv.gdprDeletionSweep
	// The loop runs a pass at start, without waiting for the first tick.
	<-processor.passes
	srv.startGDPRDeletionSweep(processor)
	if first == nil || srv.gdprDeletionSweep == first {
		t.Fatal("a restart did not replace the sweep loop")
	}
	select {
	case <-first.done:
	default:
		t.Fatal("the replaced loop is still running")
	}

	srv.stopGDPRDeletionSweep()
	srv.stopGDPRDeletionSweep()
	if srv.gdprDeletionSweep != nil {
		t.Fatal("a stopped sweep is still recorded")
	}
}
