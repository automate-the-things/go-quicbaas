package serviceplane_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane/serviceplanetest"
)

// filed answers the one scheduler job filed on the rig.
func (g *jobRig) filed(t *testing.T) scheduler.Job {
	t.Helper()
	jobs := g.rt.Scheduler.Jobs()
	if len(jobs) != 1 {
		t.Fatalf("%d scheduler jobs are filed, want 1", len(jobs))
	}
	return jobs[0]
}

func TestDeployJob_FilesItsSchedulerJob(t *testing.T) {
	for name, tc := range map[string]struct {
		edit     func(*serviceplane.JobManifest)
		typ      scheduler.JobType
		schedule string
		timeout  time.Duration
	}{
		"no schedule": {typ: scheduler.JobTypeDelayed, timeout: 365 * 24 * time.Hour},
		"schedule": {
			edit: func(j *serviceplane.JobManifest) { j.Schedule = "*/5 * * * *" },
			typ:  scheduler.JobTypeRecurring, schedule: "*/5 * * * *", timeout: 365 * 24 * time.Hour,
		},
		"deadline": {
			edit: func(j *serviceplane.JobManifest) { j.ActiveDeadlineSeconds = ptr(int64(90)) },
			typ:  scheduler.JobTypeDelayed, timeout: 150 * time.Second,
		},
		"deadline past the timer": {
			edit: func(j *serviceplane.JobManifest) { j.ActiveDeadlineSeconds = ptr(int64(1) << 60) },
			typ:  scheduler.JobTypeDelayed, timeout: 365 * 24 * time.Hour,
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newJobRig(t, jobNode)
			job := g.deploy(t, "batch", tc.edit)
			sj := g.filed(t)
			if sj.Type != tc.typ || sj.Schedule != tc.schedule || (sj.Delay > 0) != (tc.schedule == "") {
				t.Fatalf("filed a %s job, schedule %q, delay %s; want %s %q", sj.Type, sj.Schedule, sj.Delay, tc.typ, tc.schedule)
			}
			if sj.Handler != serviceplane.ServiceJobHandler || string(sj.Payload) != `{"job":"batch"}` {
				t.Fatalf("filed handler %q payload %s", sj.Handler, sj.Payload)
			}
			if got := scheduler.JobTenantID(&sj); got != jobTenant {
				t.Fatalf("the scheduler job is tenant %q's, want %q", got, jobTenant)
			}
			if sj.Timeout != tc.timeout || sj.MaxRetries != 1 {
				t.Fatalf("timeout %s max retries %d, want %s and the one attempt", sj.Timeout, sj.MaxRetries, tc.timeout)
			}
			stored, err := g.plane.GetJob(context.Background(), jobTenant, "batch")
			if err != nil {
				t.Fatal(err)
			}
			if job.SchedulerJob != sj.ID || stored.SchedulerJob != sj.ID {
				t.Fatalf("the job names scheduler job %d, its record %d, want %d", job.SchedulerJob, stored.SchedulerJob, sj.ID)
			}
			if n := len(g.rt.Launcher.Launched()); n != 0 {
				t.Fatalf("the deploy launched %d instances", n)
			}
		})
	}
}

func TestDeployJob_UnwindsWhenNotFiled(t *testing.T) {
	g := newJobRig(t, jobNode)
	cause := errors.New("scheduler down")
	g.rt.Scheduler.OnSchedule = func(*scheduler.Job) error { return cause }
	signed := g.rt.SignJob(t, serviceplanetest.JobManifest(jobTenant, "batch"))
	_, err := g.plane.DeployJob(context.Background(), jobTenant, signed)
	if !errors.Is(err, cause) || !errors.Is(err, serviceplane.ErrStore) {
		t.Fatalf("DeployJob = %v, want ErrStore wrapping the scheduler's error", err)
	}
	if _, err := g.plane.GetJob(context.Background(), jobTenant, "batch"); !errors.Is(err, serviceplane.ErrNotFound) {
		t.Fatalf("GetJob = %v, want ErrNotFound: an unscheduled job must not stay deployed", err)
	}
	g.rt.Scheduler.OnSchedule = nil
	if _, err := g.plane.DeployJob(context.Background(), jobTenant, signed); err != nil {
		t.Fatalf("DeployJob again: %v", err)
	}
	g.filed(t)
}

// A scheduler job whose ID the record cannot take is deleted: nothing could
// ever undeploy it.
func TestDeployJob_DeletesSchedulerJobItCannotRecord(t *testing.T) {
	g := newJobRig(t, jobNode)
	g.rt.Scheduler.OnSchedule = func(*scheduler.Job) error {
		g.rt.LoseWritesAfter(0)
		return nil
	}
	signed := g.rt.SignJob(t, serviceplanetest.JobManifest(jobTenant, "batch"))
	if _, err := g.plane.DeployJob(context.Background(), jobTenant, signed); !errors.Is(err, serviceplane.ErrConflict) {
		t.Fatalf("DeployJob = %v, want ErrConflict", err)
	}
	if jobs := g.rt.Scheduler.Jobs(); len(jobs) != 0 {
		t.Fatalf("scheduler jobs %+v outlive the deploy that failed", jobs)
	}
}

// The scheduler may start the run before the deploy recorded the scheduler
// job's ID: the ID lands beside the run the record then counts.
func TestDeployJob_RecordsSchedulerJobBesideARunStarted(t *testing.T) {
	g := newJobRig(t, jobNode)
	ran := make(chan error, 1)
	g.rt.Scheduler.OnSchedule = func(*scheduler.Job) error {
		go func() {
			_, err := g.run(t, "batch")
			ran <- err
		}()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			job, err := g.plane.GetJob(context.Background(), jobTenant, "batch")
			if err != nil {
				return err
			}
			if job.Runs == 1 {
				return nil
			}
			if time.Now().After(deadline) {
				return errors.New("the run never opened")
			}
		}
	}
	job := g.deploy(t, "batch", nil)
	if err := <-ran; err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if job.Runs != 1 || job.SchedulerJob != g.filed(t).ID {
		t.Fatalf("the record counts %d runs and names scheduler job %d", job.Runs, job.SchedulerJob)
	}
}

func TestUndeployJob_DeletesItsSchedulerJob(t *testing.T) {
	g := newJobRig(t, jobNode)
	ctx := context.Background()
	g.deploy(t, "batch", nil)

	g.rt.Scheduler.DeleteErr = errors.New("scheduler down")
	if err := g.plane.UndeployJob(ctx, jobTenant, "batch"); !errors.Is(err, serviceplane.ErrStore) || !errors.Is(err, g.rt.Scheduler.DeleteErr) {
		t.Fatalf("UndeployJob = %v, want ErrStore wrapping the scheduler's error", err)
	}
	job, err := g.plane.GetJob(ctx, jobTenant, "batch")
	if err != nil || len(job.Grants) == 0 || job.SchedulerJob != g.filed(t).ID {
		t.Fatalf("after a refused undeploy the job is %+v, %v; want it as it was", job, err)
	}

	g.rt.Scheduler.DeleteErr = nil
	if err := g.plane.UndeployJob(ctx, jobTenant, "batch"); err != nil {
		t.Fatalf("UndeployJob: %v", err)
	}
	if jobs := g.rt.Scheduler.Jobs(); len(jobs) != 0 {
		t.Fatalf("scheduler jobs %+v outlive the undeploy", jobs)
	}

	// One already deleted, as through the scheduler's own API, is no bar.
	id := g.deploy(t, "batch", nil).SchedulerJob
	if err := g.rt.Scheduler.DeleteJob(ctx, id, jobTenant, true); err != nil {
		t.Fatal(err)
	}
	if err := g.plane.UndeployJob(ctx, jobTenant, "batch"); err != nil {
		t.Fatalf("UndeployJob with its scheduler job gone: %v", err)
	}
}
