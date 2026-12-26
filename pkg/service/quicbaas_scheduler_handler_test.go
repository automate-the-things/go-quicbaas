package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler"
	schedulerstorage "github.com/jeremyhahn/go-quicbaas/pkg/scheduler/storage/quicbaas"
)

func schedulerHandlerBuilder(t *testing.T, kv *kvstore.Store) *serviceBuilder {
	t.Helper()
	return &serviceBuilder{
		config: &ServiceConfig{
			NodeID: 1, Version: "1.0.0", RequestTimeout: 5 * time.Second, MaxConcurrentRequests: 100,
			EnableScheduler: true, SchedulerTickInterval: 10 * time.Millisecond,
		},
		raftNode:        &mockRaftNode{},
		logger:          createTestLogger(t),
		qrdbClient:      newSvcBoostMockQRDBProvider(nil, nil),
		kvStoreProvider: func(uint64) interface{} { return kv },
	}
}

// A job that came due while the node was down runs on the handler the node
// gives the builder, once the node is back.
func TestBuild_SchedulerHandlerRunsAJobDueAtBoot(t *testing.T) {
	ctx := context.Background()
	kv := kvstore.NewMemory()
	idle := scheduler.DefaultConfig()
	idle.TickInterval = time.Hour
	before := scheduler.New(idle, schedulerstorage.NewStorage(kv))
	require.NoError(t, before.Start(ctx))
	job := &scheduler.Job{
		Name: "due", OwnerType: scheduler.OwnerTypeTenant, OwnerID: "acme", TargetTenantID: "acme",
		Type: scheduler.JobTypeDelayed, Delay: time.Millisecond, Handler: "node.handler", MaxRetries: 1,
	}
	require.NoError(t, before.ScheduleJob(ctx, job))
	require.NoError(t, before.Stop(ctx))
	time.Sleep(5 * time.Millisecond)

	ran := make(chan uint64, 1)
	b := schedulerHandlerBuilder(t, kv)
	b.WithSchedulerHandler("node.handler", func(_ context.Context, j *scheduler.Job) (*scheduler.JobResult, error) {
		ran <- j.ID
		return &scheduler.JobResult{Success: true}, nil
	})
	svc, err := newQuicBaaS(b)
	require.NoError(t, err)
	defer svc.Close()

	select {
	case id := <-ran:
		require.Equal(t, job.ID, id)
	case <-time.After(10 * time.Second):
		got, err := svc.SchedulerEngine().GetJobWithTenant(ctx, job.ID, "acme")
		t.Fatalf("the due job never ran: %+v, %v", got, err)
	}
}

func TestBuild_SchedulerHandlerNameTakenFailsTheBuild(t *testing.T) {
	noop := func(context.Context, *scheduler.Job) (*scheduler.JobResult, error) { return nil, nil }
	b := schedulerHandlerBuilder(t, kvstore.NewMemory())
	b.WithSchedulerHandler("node.handler", noop).WithSchedulerHandler("node.handler", noop)
	_, err := newQuicBaaS(b)
	require.ErrorContains(t, err, `register scheduler handler "node.handler"`)
}
