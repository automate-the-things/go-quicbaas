package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
)

// bindAfterCheckReader runs a hook the instant DeleteProject's binding check
// has answered "not bound": the interleaving of go-quicbaas#1303, driven, not
// raced. The embedded store keeps every other method, the fence included.
type bindAfterCheckReader struct {
	*sdlc.Store
	afterCheck func()
}

func (r *bindAfterCheckReader) ProjectInUse(ctx context.Context, tenantID, projectID string) (bool, error) {
	inUse, err := r.Store.ProjectInUse(ctx, tenantID, projectID)
	if err == nil && !inUse && r.afterCheck != nil {
		hook := r.afterCheck
		r.afterCheck = nil
		hook()
	}
	return inUse, err
}

// bindDeleteRig wires a project service and an SDLC service over ONE binding
// store, so a delete and a bind meet on the same fence, as on a node.
type bindDeleteRig struct {
	sdlc      *sdlcServiceRig
	projects  ProjectService
	projectID string
}

func newBindDeleteRig(t *testing.T) *bindDeleteRig {
	t.Helper()
	srig := newSDLCServiceRig(t)
	projects, _, _ := newManagedProjectService(t)
	projects.(*projectServiceImpl).SetInUseChecker(srig.store)
	resp, err := projects.CreateProject(context.Background(), &CreateProjectRequest{
		TenantID: sdlcTestTenant,
		Name:     "bind-delete",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	// The SDLC service reads projects through its own fake; it holds the
	// same project, so the bind's project read happened before any delete.
	record := sdlcTestProjectRecord()
	record.ID = resp.Project.ID
	srig.projects.projects[record.ID] = record
	return &bindDeleteRig{sdlc: srig, projects: projects, projectID: resp.Project.ID}
}

func (r *bindDeleteRig) binding() *sdlc.ProjectBinding {
	binding := r.sdlc.binding()
	binding.ProjectID = r.projectID
	return binding
}

func (r *bindDeleteRig) bind(ctx context.Context) error {
	_, err := r.sdlc.svc.Bind(ctx, sdlcTestTenant, r.binding(), BindOptions{})
	return err
}

func (r *bindDeleteRig) delete() error {
	_, err := r.projects.DeleteProject(context.Background(), &DeleteProjectRequest{
		TenantID:  sdlcTestTenant,
		ProjectID: r.projectID,
	})
	return err
}

// hookCheck runs hook once the delete's binding check answered "not bound".
func (r *bindDeleteRig) hookCheck(hook func()) {
	r.projects.(*projectServiceImpl).SetInUseChecker(&bindAfterCheckReader{Store: r.sdlc.store, afterCheck: hook})
}

// assertUnbound fails unless neither the binding nor its route remains.
func (r *bindDeleteRig) assertUnbound(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if _, err := r.sdlc.store.GetBinding(ctx, sdlcTestTenant, r.projectID); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("binding after the withdrawn bind: %v, want not found", err)
	}
	if _, err := r.sdlc.svc.Routes().Tenant(ctx, r.projectID); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("route after the withdrawn bind: %v, want not found", err)
	}
}

func assertProjectDeleting(t *testing.T, err error) {
	t.Helper()
	var deleting *sdlc.ProjectDeletingError
	if !errors.As(err, &deleting) || !errors.Is(err, sdlc.ErrVersionConflict) {
		t.Fatalf("Bind = %v, want *sdlc.ProjectDeletingError (a version conflict)", err)
	}
}

// TestDeleteProject_BindAfterTheCheckIsWithdrawn is #1303 driven through
// SDLCService.Bind: a bind that commits between the delete's binding check
// and the delete reads the fence after its write, withdraws, and is refused;
// the delete goes through and neither the binding nor the route remains.
func TestDeleteProject_BindAfterTheCheckIsWithdrawn(t *testing.T) {
	rig := newBindDeleteRig(t)
	var bindErr error
	ran := false
	rig.hookCheck(func() {
		ran = true
		bindErr = rig.bind(context.Background())
	})

	if err := rig.delete(); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if !ran {
		t.Fatal("the hooked bind never ran")
	}
	assertProjectDeleting(t, bindErr)
	rig.assertUnbound(t)
	// The completed delete leaves a tombstone, not a cleared fence.
	if fenced, err := rig.sdlc.store.ProjectDeleteFenced(context.Background(), sdlcTestTenant, rig.projectID); err != nil || !fenced {
		t.Fatalf("after the delete: fenced=%v err=%v, want the tombstone", fenced, err)
	}
}

// sendTick hands one renewal tick to a heartbeat. The heartbeat starts a
// renewal on it, so a returned send does not prove any renewal finished; use
// renewOnce to wait for one.
func sendTick(t *testing.T, ticks chan time.Time) {
	t.Helper()
	select {
	case ticks <- time.Now():
	case <-time.After(5 * time.Second):
		t.Fatalf("no heartbeat took the renewal tick")
	}
}

// renewOnce hands one tick to a heartbeat and waits until the renewal it
// started has finished, so no renewal is running when it returns.
func renewOnce(t *testing.T, ticks chan time.Time, renewed <-chan error) {
	t.Helper()
	sendTick(t, ticks)
	select {
	case err := <-renewed:
		if err != nil {
			t.Fatalf("renewal: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the heartbeat never finished its renewal")
	}
}

// TestDeleteProject_RenewedFenceRefusesABindAcrossALongTeardown: the hook
// stands in for a teardown that outlasts DeleteFenceTTL. The delete renews
// its fence while it works, so a bind past the original TTL still sees it,
// withdraws and is refused, and the delete completes.
func TestDeleteProject_RenewedFenceRefusesABindAcrossALongTeardown(t *testing.T) {
	rig := newBindDeleteRig(t)
	ticks := make(chan time.Time)
	rig.projects.(*projectServiceImpl).fenceRenewTicks = ticks
	renewed := make(chan error)
	rig.projects.(*projectServiceImpl).fenceRenewed = renewed
	var bindErr error
	rig.hookCheck(func() {
		ageSDLCRecord(t, rig.sdlc, "sdlc_delete_fence", rig.projectID, sdlc.DeleteFenceTTL-10*time.Second)
		renewOnce(t, ticks, renewed)
		// Without the renewal the fence would now be DeleteFenceTTL+1m old.
		ageSDLCRecord(t, rig.sdlc, "sdlc_delete_fence", rig.projectID, 70*time.Second)
		bindErr = rig.bind(context.Background())
	})

	if err := rig.delete(); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	assertProjectDeleting(t, bindErr)
	rig.assertUnbound(t)
	if fenced, err := rig.sdlc.store.ProjectDeleteFenced(context.Background(), sdlcTestTenant, rig.projectID); err != nil || !fenced {
		t.Fatalf("after the delete: fenced=%v err=%v, want the tombstone", fenced, err)
	}
}

// TestDeleteProject_ExpiredFenceStopsTheDeleteBeforeTeardown: the holder
// stalled past DeleteFenceTTL without renewing, so a bind got through. The
// delete finds its fence lost and stops before it destroys anything.
func TestDeleteProject_ExpiredFenceStopsTheDeleteBeforeTeardown(t *testing.T) {
	rig := newBindDeleteRig(t)
	rig.projects.(*projectServiceImpl).fenceRenewTicks = make(chan time.Time)
	var bindErr error
	rig.hookCheck(func() {
		ageSDLCRecord(t, rig.sdlc, "sdlc_delete_fence", rig.projectID, sdlc.DeleteFenceTTL+time.Second)
		bindErr = rig.bind(context.Background())
	})

	err := rig.delete()
	if bindErr != nil {
		t.Fatalf("bind past the stale fence: %v, want nil", bindErr)
	}
	var checkErr *ProjectBindingCheckError
	if !errors.Is(err, sdlc.ErrVersionConflict) || !errors.As(err, &checkErr) {
		t.Fatalf("DeleteProject after losing its fence = %v, want *ProjectBindingCheckError (a version conflict)", err)
	}
	ctx := context.Background()
	if _, err := rig.projects.GetProject(ctx, &GetProjectRequest{TenantID: sdlcTestTenant, ProjectID: rig.projectID}); err != nil {
		t.Fatalf("GetProject after the stopped delete: %v", err)
	}
	if _, err := rig.sdlc.store.GetBinding(ctx, sdlcTestTenant, rig.projectID); err != nil {
		t.Fatalf("binding after the stopped delete: %v", err)
	}
}

// TestBind_AfterACompletedDeleteSeesTheTombstone: the bind read the project
// before the delete, and its fence read lands after the delete finished. The
// tombstone refuses it, where a cleared fence would have let it stand.
func TestBind_AfterACompletedDeleteSeesTheTombstone(t *testing.T) {
	rig := newBindDeleteRig(t)
	if err := rig.delete(); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	assertProjectDeleting(t, rig.bind(context.Background()))
	rig.assertUnbound(t)
}

// failingTombstoneFence is the SDLC store with a tombstone write that always
// fails. Every other method is the store's own, so it is still a
// ProjectInUseChecker and a ProjectDeleteFence.
type failingTombstoneFence struct{ *sdlc.Store }

func (failingTombstoneFence) MarkProjectDeleted(context.Context, string, string, string) error {
	return errors.New("tombstone write lost")
}

// TestDeleteProject_UnsettledTombstoneIsReportedAndALateBindWithdraws: a
// delete that removed the project but could not write its tombstone reports
// it, its fence stays held past the TTL (it was marked unsettled before the
// record delete), and a late bind is refused.
func TestDeleteProject_UnsettledTombstoneIsReportedAndALateBindWithdraws(t *testing.T) {
	rig := newBindDeleteRig(t)
	rig.projects.(*projectServiceImpl).SetInUseChecker(&failingTombstoneFence{Store: rig.sdlc.store})
	ctx := context.Background()

	err := rig.delete()
	var unsettled *ProjectDeleteUnsettledError
	if !errors.As(err, &unsettled) {
		t.Fatalf("DeleteProject with a lost tombstone = %v, want *ProjectDeleteUnsettledError", err)
	}
	var notFound *ProjectNotFoundError
	if _, err := rig.projects.GetProject(ctx, &GetProjectRequest{TenantID: sdlcTestTenant, ProjectID: rig.projectID}); !errors.As(err, &notFound) {
		t.Fatalf("GetProject after the unsettled delete = %v, want *ProjectNotFoundError", err)
	}

	ageSDLCRecord(t, rig.sdlc, "sdlc_delete_fence", rig.projectID, sdlc.DeleteFenceTTL+time.Second)
	if fenced, err := rig.sdlc.store.ProjectDeleteFenced(ctx, sdlcTestTenant, rig.projectID); err != nil || !fenced {
		t.Fatalf("after the TTL: fenced=%v err=%v, want the unsettled fence held", fenced, err)
	}

	// The bind read the project before the delete (the SDLC fake still holds
	// it); it is gone by the bind's re-read after its write.
	hookAfterBindWrite(t, rig.sdlc, func() { delete(rig.sdlc.projects.projects, rig.projectID) })
	assertProjectDeleting(t, rig.bind(ctx))
	rig.assertUnbound(t)
}

// failBindingKV fails every read and guarded write of a binding slot while
// fail is set.
type failBindingKV struct {
	qrdbsdk.AtomicKVStore
	fail atomic.Bool
}

func (k *failBindingKV) failing(key string) bool {
	return k.fail.Load() && strings.HasPrefix(key, "sdlc_binding/")
}

func (k *failBindingKV) Get(ctx context.Context, key string) ([]byte, error) {
	if k.failing(key) {
		return nil, errors.New("binding store unavailable")
	}
	return k.AtomicKVStore.Get(ctx, key)
}

func (k *failBindingKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	if k.failing(key) {
		return false, errors.New("binding store unavailable")
	}
	return k.AtomicKVStore.PutIfAbsent(ctx, key, value)
}

func (k *failBindingKV) CompareAndSwap(ctx context.Context, key string, old, value []byte) (bool, error) {
	if k.failing(key) {
		return false, errors.New("binding store unavailable")
	}
	return k.AtomicKVStore.CompareAndSwap(ctx, key, old, value)
}

// TestDeleteProject_UnsettledBindWriteCannotLandAfterTheDelete: a bind whose
// write has an unknown outcome and whose settlement fails abandons the write;
// a delete once the store recovers seals the slot, so the held write can no
// longer land on the deleted project (go-quicbaas#1303).
func TestDeleteProject_UnsettledBindWriteCannotLandAfterTheDelete(t *testing.T) {
	rig := newBindDeleteRig(t)
	ctx := context.Background()
	failing := &failBindingKV{}
	delayed := installDelayedBindWrite(t, rig.sdlc, func() { failing.fail.Store(true) })
	rig.sdlc.resolver.mu.Lock()
	inner, ok := rig.sdlc.resolver.stores[sdlcTestTenant].(qrdbsdk.AtomicKVStore)
	if !ok {
		rig.sdlc.resolver.mu.Unlock()
		t.Fatal("the rig's tenant store takes no guarded writes")
	}
	failing.AtomicKVStore = inner
	rig.sdlc.resolver.stores[sdlcTestTenant] = failing
	rig.sdlc.resolver.mu.Unlock()

	var withdraw *sdlc.BindWithdrawError
	if err := rig.bind(ctx); !errors.As(err, &withdraw) {
		t.Fatalf("Bind with an unsettleable write = %v, want *sdlc.BindWithdrawError", err)
	}
	failing.fail.Store(false)
	if err := rig.delete(); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	if delayed.commit(t) {
		t.Fatal("the abandoned binding write applied after the delete")
	}
	if _, err := rig.sdlc.store.GetBinding(ctx, sdlcTestTenant, rig.projectID); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("binding after the delete = %v, want sdlc.ErrNotFound", err)
	}
}

// fenceReadHookKV runs hook once, after the first read of a delete fence.
type fenceReadHookKV struct {
	qrdbsdk.AtomicKVStore
	ran  atomic.Bool
	hook func()
}

func (k *fenceReadHookKV) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := k.AtomicKVStore.Get(ctx, key)
	if strings.HasPrefix(key, "sdlc_delete_fence/") && k.ran.CompareAndSwap(false, true) {
		k.hook()
	}
	return val, err
}

func hookAfterFenceRead(t *testing.T, rig *sdlcServiceRig, hook func()) {
	t.Helper()
	// Resolve once so the tenant store exists to be wrapped.
	if _, err := rig.store.ProjectDeleteFenced(context.Background(), sdlcTestTenant, sdlcTestProject); err != nil {
		t.Fatal(err)
	}
	rig.resolver.mu.Lock()
	defer rig.resolver.mu.Unlock()
	inner, ok := rig.resolver.stores[sdlcTestTenant].(qrdbsdk.AtomicKVStore)
	if !ok {
		t.Fatal("the rig's tenant store takes no guarded writes")
	}
	rig.resolver.stores[sdlcTestTenant] = &fenceReadHookKV{AtomicKVStore: inner, hook: hook}
}

// TestSDLCService_BindFencedBeforeItsWriteIsRefusedUnwritten: a delete that
// fences after the bind's pre-check but before its write refuses the write
// itself; a rebind keeps the prior binding and its route.
func TestSDLCService_BindFencedBeforeItsWriteIsRefusedUnwritten(t *testing.T) {
	t.Run("bind", func(t *testing.T) {
		rig := newSDLCServiceRig(t)
		hookAfterFenceRead(t, rig, fenceRigProject(t, rig))
		_, err := rig.svc.Bind(context.Background(), sdlcTestTenant, rig.binding(), BindOptions{})
		assertProjectDeleting(t, err)
		assertNoBindingOrRoute(t, rig, sdlcTestProject)
	})
	t.Run("rebind", func(t *testing.T) {
		rig := newSDLCServiceRig(t)
		ctx := context.Background()
		if _, err := rig.svc.Bind(ctx, sdlcTestTenant, rig.binding(), BindOptions{}); err != nil {
			t.Fatalf("Bind: %v", err)
		}
		// The route index lives in the package's shared node: the route
		// of the binding this test leaves standing is removed after it.
		t.Cleanup(func() { _ = rig.svc.Routes().Forget(context.Background(), sdlcTestProject, sdlcTestTenant) })
		original, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
		if err != nil {
			t.Fatal(err)
		}
		hookAfterFenceRead(t, rig, fenceRigProject(t, rig))
		rebind := rig.binding()
		rebind.MaxReviewRounds = original.MaxReviewRounds + 2
		_, err = rig.svc.Bind(ctx, sdlcTestTenant, rebind, BindOptions{})
		assertProjectDeleting(t, err)

		got, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
		if err != nil {
			t.Fatalf("binding after the refused rebind: %v", err)
		}
		if got.WriteToken != original.WriteToken || got.MaxReviewRounds != original.MaxReviewRounds {
			t.Fatalf("binding after the refused rebind = %+v, want the prior record", got)
		}
		if _, err := rig.svc.Routes().Tenant(ctx, sdlcTestProject); err != nil {
			t.Fatalf("the refused rebind dropped the prior binding's route: %v", err)
		}
	})
}

// TestDeleteProject_SecondDeleteRefusedWhileFirstInFlight: a second delete
// is refused with *ProjectDeleteInProgressError while the first's fence is
// live, and the first completes.
func TestDeleteProject_SecondDeleteRefusedWhileFirstInFlight(t *testing.T) {
	rig := newBindDeleteRig(t)
	var secondErr error
	rig.hookCheck(func() { secondErr = rig.delete() })

	if err := rig.delete(); err != nil {
		t.Fatalf("first DeleteProject: %v", err)
	}
	var inProgress *ProjectDeleteInProgressError
	if !errors.As(secondErr, &inProgress) || !errors.Is(secondErr, orchestration.ErrProjectDeleteInProgress) {
		t.Fatalf("second DeleteProject = %v, want *ProjectDeleteInProgressError", secondErr)
	}
}

// A refused delete lifts its fence, or the project could not be bound for
// DeleteFenceTTL.
func TestDeleteProject_RefusedDeleteClearsItsFence(t *testing.T) {
	rig := newBoundDeleteRig(t)
	rig.bind(t)

	var bound *ProjectBoundError
	if err := rig.delete(); !errors.As(err, &bound) {
		t.Fatalf("DeleteProject = %v, want *ProjectBoundError", err)
	}
	fenced, err := rig.bindings.ProjectDeleteFenced(context.Background(), sdlcTestTenant, rig.projectID)
	if err != nil || fenced {
		t.Fatalf("after the refusal: fenced=%v err=%v, want the fence cleared", fenced, err)
	}
	rig.assertIntact(t)
}

// TestSDLCService_BindBehindADeleteIsWithdrawn: a fresh bind that finds a
// delete's fence after writing withdraws the binding and the route.
func TestSDLCService_BindBehindADeleteIsWithdrawn(t *testing.T) {
	rig := newSDLCServiceRig(t)
	ctx := context.Background()
	if _, err := rig.store.FenceProjectDelete(ctx, sdlcTestTenant, sdlcTestProject); err != nil {
		t.Fatal(err)
	}

	_, err := rig.svc.Bind(ctx, sdlcTestTenant, rig.binding(), BindOptions{})
	assertProjectDeleting(t, err)
	if _, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("binding after the withdrawn bind: %v, want not found", err)
	}
	if _, err := rig.svc.Routes().Tenant(ctx, sdlcTestProject); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("route after the withdrawn bind: %v, want not found", err)
	}
}

// TestSDLCService_RebindUnderAFenceRestoresThePrior: a rebind is fenced too.
// It withdraws by restoring the record it replaced, and keeps the route the
// prior binding uses.
func TestSDLCService_RebindUnderAFenceRestoresThePrior(t *testing.T) {
	rig := newSDLCServiceRig(t)
	ctx := context.Background()
	if _, err := rig.svc.Bind(ctx, sdlcTestTenant, rig.binding(), BindOptions{}); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	original, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.store.FenceProjectDelete(ctx, sdlcTestTenant, sdlcTestProject); err != nil {
		t.Fatal(err)
	}
	rebind := rig.binding()
	rebind.MaxReviewRounds = original.MaxReviewRounds + 2
	_, err = rig.svc.Bind(ctx, sdlcTestTenant, rebind, BindOptions{})
	assertProjectDeleting(t, err)

	got, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
	if err != nil {
		t.Fatalf("binding after the withdrawn rebind: %v", err)
	}
	if got.WriteToken != original.WriteToken || got.MaxReviewRounds != original.MaxReviewRounds {
		t.Fatalf("binding after the withdrawn rebind = %+v, want the prior record back", got)
	}
	if _, err := rig.svc.Routes().Tenant(ctx, sdlcTestProject); err != nil {
		t.Fatalf("the withdrawn rebind dropped the prior binding's route: %v", err)
	}
}

// cancelAfterBindWriteKV cancels the request the moment a binding write
// lands, and then answers reads under a canceled context with its error, as
// a real backend does.
type cancelAfterBindWriteKV struct {
	qrdbsdk.AtomicKVStore
	cancel context.CancelFunc
}

func (k *cancelAfterBindWriteKV) wrote(key string, applied bool) {
	if applied && strings.HasPrefix(key, "sdlc_binding/") && k.cancel != nil {
		k.cancel()
		k.cancel = nil
	}
}

func (k *cancelAfterBindWriteKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	applied, err := k.AtomicKVStore.PutIfAbsent(ctx, key, value)
	k.wrote(key, applied)
	return applied, err
}

func (k *cancelAfterBindWriteKV) CompareAndSwap(ctx context.Context, key string, old, value []byte) (bool, error) {
	applied, err := k.AtomicKVStore.CompareAndSwap(ctx, key, old, value)
	k.wrote(key, applied)
	return applied, err
}

func (k *cancelAfterBindWriteKV) Get(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return k.AtomicKVStore.Get(ctx, key)
}

// TestSDLCService_WithdrawalSurvivesACanceledRequest: the request is
// canceled right after PutBinding, so the fence read fails. The bind cannot
// rule out a delete and withdraws, on a context detached from the canceled
// request, so neither the binding nor the route is left behind.
func TestSDLCService_WithdrawalSurvivesACanceledRequest(t *testing.T) {
	rig := newSDLCServiceRig(t)
	// Resolve once so the tenant store exists to be wrapped.
	if _, err := rig.store.ProjectDeleteFenced(context.Background(), sdlcTestTenant, sdlcTestProject); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rig.resolver.mu.Lock()
	held, ok := rig.resolver.stores[sdlcTestTenant].(qrdbsdk.AtomicKVStore)
	if !ok {
		rig.resolver.mu.Unlock()
		t.Fatal("the rig's tenant store takes no guarded writes")
	}
	rig.resolver.stores[sdlcTestTenant] = &cancelAfterBindWriteKV{AtomicKVStore: held, cancel: cancel}
	rig.resolver.mu.Unlock()

	_, err := rig.svc.Bind(ctx, sdlcTestTenant, rig.binding(), BindOptions{})
	if err == nil {
		t.Fatal("Bind succeeded with an unreadable fence")
	}
	var withdrawErr *sdlc.BindWithdrawError
	if errors.As(err, &withdrawErr) {
		t.Fatalf("Bind = %v: the withdrawal ran on the canceled request", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Bind = %v, want the fence read's cancellation", err)
	}
	bg := context.Background()
	if _, err := rig.store.GetBinding(bg, sdlcTestTenant, sdlcTestProject); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("binding after the canceled bind: %v, want not found", err)
	}
	if _, err := rig.svc.Routes().Tenant(bg, sdlcTestProject); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("route after the canceled bind: %v, want not found", err)
	}
}

// lostAckBindWriteKV applies the first binding write and then reports it
// failed, as a backend does when the response of a committed write is lost.
// The fence hook runs between the write and the error, so a delete can fence
// after the bind's pre-check and before its fence read. Other keys and later
// calls pass through.
type lostAckBindWriteKV struct {
	qrdbsdk.AtomicKVStore
	fence func()
	lost  bool
}

func (k *lostAckBindWriteKV) loseAck(key string, applied bool, err error) (bool, error) {
	if err != nil || !applied || k.lost || !strings.HasPrefix(key, "sdlc_binding/") {
		return applied, err
	}
	k.lost = true
	if k.fence != nil {
		k.fence()
	}
	return false, errors.New("proposal outcome unknown")
}

func (k *lostAckBindWriteKV) PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error) {
	applied, err := k.AtomicKVStore.PutIfAbsent(ctx, key, value)
	return k.loseAck(key, applied, err)
}

func (k *lostAckBindWriteKV) CompareAndSwap(ctx context.Context, key string, old, value []byte) (bool, error) {
	applied, err := k.AtomicKVStore.CompareAndSwap(ctx, key, old, value)
	return k.loseAck(key, applied, err)
}

// installLostAckBindWrite wraps the rig's tenant store so its next binding
// write lands and reports an error, running fence in between.
func installLostAckBindWrite(t *testing.T, rig *sdlcServiceRig, fence func()) {
	t.Helper()
	// Resolve once so the tenant store exists to be wrapped.
	if _, err := rig.store.ProjectDeleteFenced(context.Background(), sdlcTestTenant, sdlcTestProject); err != nil {
		t.Fatal(err)
	}
	rig.resolver.mu.Lock()
	defer rig.resolver.mu.Unlock()
	held, ok := rig.resolver.stores[sdlcTestTenant].(qrdbsdk.AtomicKVStore)
	if !ok {
		t.Fatal("the rig's tenant store takes no guarded writes")
	}
	rig.resolver.stores[sdlcTestTenant] = &lostAckBindWriteKV{AtomicKVStore: held, fence: fence}
}

func fenceRigProject(t *testing.T, rig *sdlcServiceRig) func() {
	return func() {
		if _, err := rig.store.FenceProjectDelete(context.Background(), sdlcTestTenant, sdlcTestProject); err != nil {
			t.Errorf("FenceProjectDelete: %v", err)
		}
	}
}

// TestSDLCService_BindWithLostWriteAckBehindADeleteIsWithdrawn: the binding
// write lands but reports an error, and a delete fences in between. The bind
// still reads the fence, withdraws its write and forgets its route.
func TestSDLCService_BindWithLostWriteAckBehindADeleteIsWithdrawn(t *testing.T) {
	rig := newSDLCServiceRig(t)
	ctx := context.Background()
	installLostAckBindWrite(t, rig, fenceRigProject(t, rig))

	_, err := rig.svc.Bind(ctx, sdlcTestTenant, rig.binding(), BindOptions{})
	assertProjectDeleting(t, err)
	if _, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("binding after the withdrawn bind: %v, want not found", err)
	}
	if _, err := rig.svc.Routes().Tenant(ctx, sdlcTestProject); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("route after the withdrawn bind: %v, want not found", err)
	}
}

// TestSDLCService_RebindWithLostWriteAckBehindADeleteRestoresThePrior: a
// rebind whose write lands but reports an error behind a delete restores
// the record it replaced, and keeps that record's route.
func TestSDLCService_RebindWithLostWriteAckBehindADeleteRestoresThePrior(t *testing.T) {
	rig := newSDLCServiceRig(t)
	ctx := context.Background()
	if _, err := rig.svc.Bind(ctx, sdlcTestTenant, rig.binding(), BindOptions{}); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	original, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
	if err != nil {
		t.Fatal(err)
	}
	installLostAckBindWrite(t, rig, fenceRigProject(t, rig))

	rebind := rig.binding()
	rebind.MaxReviewRounds = original.MaxReviewRounds + 2
	_, err = rig.svc.Bind(ctx, sdlcTestTenant, rebind, BindOptions{})
	assertProjectDeleting(t, err)

	got, err := rig.store.GetBinding(ctx, sdlcTestTenant, sdlcTestProject)
	if err != nil {
		t.Fatalf("binding after the withdrawn rebind: %v", err)
	}
	if got.WriteToken != original.WriteToken || got.MaxReviewRounds != original.MaxReviewRounds {
		t.Fatalf("binding after the withdrawn rebind = %+v, want the prior record back", got)
	}
	if _, err := rig.svc.Routes().Tenant(ctx, sdlcTestProject); err != nil {
		t.Fatalf("the withdrawn rebind dropped the prior binding's route: %v", err)
	}
}

// TestSDLCService_BindWithLostWriteAckAndNoDeleteReturnsTheWriteError: with
// no delete in flight, the fence read finds nothing to withdraw for and the
// bind reports the write's own error.
func TestSDLCService_BindWithLostWriteAckAndNoDeleteReturnsTheWriteError(t *testing.T) {
	rig := newSDLCServiceRig(t)
	installLostAckBindWrite(t, rig, func() {})

	_, err := rig.svc.Bind(context.Background(), sdlcTestTenant, rig.binding(), BindOptions{})
	if err == nil {
		t.Fatal("Bind succeeded on a write that reported an error")
	}
	var deleting *sdlc.ProjectDeletingError
	var withdrawErr *sdlc.BindWithdrawError
	if errors.As(err, &deleting) || errors.As(err, &withdrawErr) {
		t.Fatalf("Bind = %v, want the write's own error", err)
	}
	if !strings.Contains(err.Error(), "proposal outcome unknown") {
		t.Fatalf("Bind = %v, want the write's own error", err)
	}
}

// failingDeleteStore is a project store whose Delete fails: after removing
// the record (removeFirst, a failed name release) or without touching it.
// With failGet, every Get after the Delete fails too.
type failingDeleteStore struct {
	orchestration.ProjectStore
	removeFirst bool
	failGet     bool
	deleted     atomic.Bool
}

func (s *failingDeleteStore) Delete(ctx context.Context, tenantID, projectID string) error {
	s.deleted.Store(true)
	if s.removeFirst {
		if err := s.ProjectStore.Delete(asAPIWriter(ctx), tenantID, projectID); err != nil {
			return err
		}
	}
	return errors.New("project store: name release failed")
}

func (s *failingDeleteStore) Get(ctx context.Context, tenantID, projectID string) (*orchestration.Project, error) {
	if s.failGet && s.deleted.Load() {
		return nil, errors.New("project store: unavailable")
	}
	return s.ProjectStore.Get(ctx, tenantID, projectID)
}

// SettleDelete fails like Get under failGet, and otherwise settles through
// the wrapped store, which must be able to.
func (s *failingDeleteStore) SettleDelete(ctx context.Context, tenantID, projectID string) (bool, error) {
	if s.failGet && s.deleted.Load() {
		return false, errors.New("project store: unavailable")
	}
	settler, ok := s.ProjectStore.(orchestration.ProjectDeleteSettler)
	if !ok {
		// Fails the setup: every test through this store then sees the
		// fence held where it expects a settled outcome.
		return false, errors.New("test setup: failingDeleteStore wraps a project store that cannot settle a delete")
	}
	return settler.SettleDelete(ctx, tenantID, projectID)
}

// heldDeleteKV holds back the first guarded delete of a project record
// (expected bytes that are a JSON record, not a name reservation's id) and
// fails it as an unknown outcome; commit applies it later.
type heldDeleteKV struct {
	qrdbsdk.AtomicKVStore

	mu       sync.Mutex
	held     bool
	key      string
	expected []byte
}

func (k *heldDeleteKV) CompareAndDelete(ctx context.Context, key string, expected []byte) (bool, error) {
	k.mu.Lock()
	hold := !k.held && strings.HasPrefix(string(expected), "{")
	if hold {
		k.held, k.key, k.expected = true, key, append([]byte(nil), expected...)
	}
	k.mu.Unlock()
	if hold {
		return false, errors.New("proposal outcome unknown")
	}
	return k.AtomicKVStore.CompareAndDelete(ctx, key, expected)
}

func (k *heldDeleteKV) commit(t *testing.T) bool {
	t.Helper()
	k.mu.Lock()
	key, expected := k.key, k.expected
	k.mu.Unlock()
	if key == "" {
		t.Fatal("no project delete was held")
	}
	applied, err := k.AtomicKVStore.CompareAndDelete(context.Background(), key, expected)
	if err != nil {
		t.Fatal(err)
	}
	return applied
}

// TestDeleteProject_PendingDeleteCannotLandAfterTheFenceClears: a record
// delete with an unknown outcome is settled before the fence clears, so the
// held delete can no longer apply and a later bind stands.
func TestDeleteProject_PendingDeleteCannotLandAfterTheFenceClears(t *testing.T) {
	ctx := context.Background()
	inner, ok := orchestration.NewMemoryTaskKV().(qrdbsdk.AtomicKVStore)
	if !ok {
		t.Fatal("the memory KV takes no guarded writes")
	}
	kv := &heldDeleteKV{AtomicKVStore: inner}
	projects := orchestration.NewProjectStore(kv)
	rig := newSDLCServiceRig(t)
	svc := NewProjectService(projects)
	svc.(*projectServiceImpl).SetInUseChecker(rig.store)
	resp, err := svc.CreateProject(ctx, &CreateProjectRequest{TenantID: sdlcTestTenant, Name: "held-delete"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	projectID := resp.Project.ID
	if _, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); err == nil {
		t.Fatal("DeleteProject succeeded with its record delete held back")
	}
	if fenced, err := rig.store.ProjectDeleteFenced(ctx, sdlcTestTenant, projectID); err != nil || fenced {
		t.Fatalf("after the settled delete: fenced=%v err=%v, want the fence cleared", fenced, err)
	}
	if kv.commit(t) {
		t.Fatal("the held project delete applied after it was settled")
	}
	if _, err := projects.Get(ctx, sdlcTestTenant, projectID); err != nil {
		t.Fatalf("project after the held delete: %v", err)
	}

	record := sdlcTestProjectRecord()
	record.ID = projectID
	rig.projects.projects[projectID] = record
	binding := rig.binding()
	binding.ProjectID = projectID
	if _, err := rig.svc.Bind(ctx, sdlcTestTenant, binding, BindOptions{}); err != nil {
		t.Fatalf("Bind after the settled delete: %v", err)
	}
	if _, err := rig.store.GetBinding(ctx, sdlcTestTenant, projectID); err != nil {
		t.Fatalf("binding after the settled delete: %v", err)
	}
}

// deleteThroughFailingStore creates a project on store, deletes it through a
// project service fenced by an SDLC store, and returns that SDLC store and
// the project id. The delete must fail.
func deleteThroughFailingStore(t *testing.T, store *failingDeleteStore) (*sdlc.Store, string) {
	t.Helper()
	ctx := context.Background()
	bindings := newSDLCServiceRig(t).store
	svc := NewProjectService(store)
	svc.(*projectServiceImpl).SetInUseChecker(bindings)
	resp, err := svc.CreateProject(ctx, &CreateProjectRequest{TenantID: sdlcTestTenant, Name: "failing-delete"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	projectID := resp.Project.ID
	if _, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); err == nil {
		t.Fatal("DeleteProject succeeded through a failing store")
	}
	return bindings, projectID
}

// TestDeleteProject_DeleteThatRemovedThenFailedLeavesATombstone: the store
// removed the record and then failed. The project is gone, so the fence
// becomes its tombstone, not cleared for a late bind to land on.
func TestDeleteProject_DeleteThatRemovedThenFailedLeavesATombstone(t *testing.T) {
	bindings, projectID := deleteThroughFailingStore(t, &failingDeleteStore{
		ProjectStore: orchestration.NewInMemoryProjectStore(), removeFirst: true,
	})
	ctx := context.Background()
	if fenced, err := bindings.ProjectDeleteFenced(ctx, sdlcTestTenant, projectID); err != nil || !fenced {
		t.Fatalf("after the failed delete: fenced=%v err=%v, want a tombstone", fenced, err)
	}
	if _, err := bindings.FenceProjectDelete(ctx, sdlcTestTenant, projectID); !errors.Is(err, orchestration.ErrProjectNotFound) {
		t.Fatalf("FenceProjectDelete after the failed delete = %v, want the tombstone's not found", err)
	}
}

// TestDeleteProject_FailedDeleteWithTheProjectInPlaceClearsTheFence: the
// delete failed and the project is still there, so the fence is cleared.
func TestDeleteProject_FailedDeleteWithTheProjectInPlaceClearsTheFence(t *testing.T) {
	bindings, projectID := deleteThroughFailingStore(t, &failingDeleteStore{
		ProjectStore: orchestration.NewInMemoryProjectStore(),
	})
	if fenced, err := bindings.ProjectDeleteFenced(context.Background(), sdlcTestTenant, projectID); err != nil || fenced {
		t.Fatalf("after the failed delete: fenced=%v err=%v, want the fence cleared", fenced, err)
	}
}

// TestDeleteProject_FailedDeleteAndFailedReReadLeaveTheFenceHeld: neither
// the delete nor the re-read tells whether the project is gone, so the fence
// is left held: neither cleared nor a tombstone.
func TestDeleteProject_FailedDeleteAndFailedReReadLeaveTheFenceHeld(t *testing.T) {
	bindings, projectID := deleteThroughFailingStore(t, &failingDeleteStore{
		ProjectStore: orchestration.NewInMemoryProjectStore(), failGet: true,
	})
	ctx := context.Background()
	if fenced, err := bindings.ProjectDeleteFenced(ctx, sdlcTestTenant, projectID); err != nil || !fenced {
		t.Fatalf("after the failed delete: fenced=%v err=%v, want the fence held", fenced, err)
	}
	var inProgress *ProjectDeleteInProgressError
	if _, err := bindings.FenceProjectDelete(ctx, sdlcTestTenant, projectID); !errors.As(err, &inProgress) {
		t.Fatalf("FenceProjectDelete after the failed delete = %v, want the live fence, not a tombstone", err)
	}
}

// unsettleableStore is a project store whose SettleDelete always fails.
type unsettleableStore struct {
	orchestration.ProjectStore
}

func (*unsettleableStore) SettleDelete(context.Context, string, string) (bool, error) {
	return false, errors.New("project store: unavailable")
}

// heldDeleteRig creates a project in a store whose record delete is held back
// (it can be applied later with kv.commit) and fails one DeleteProject on it.
func heldDeleteRig(t *testing.T, wrap func(orchestration.ProjectStore) orchestration.ProjectStore) (*heldDeleteKV, orchestration.ProjectStore, *sdlcServiceRig, string) {
	t.Helper()
	ctx := context.Background()
	inner, ok := orchestration.NewMemoryTaskKV().(qrdbsdk.AtomicKVStore)
	if !ok {
		t.Fatal("the memory KV takes no guarded writes")
	}
	kv := &heldDeleteKV{AtomicKVStore: inner}
	projects := orchestration.NewProjectStore(kv)
	rig := newSDLCServiceRig(t)
	svc := NewProjectService(wrap(projects))
	svc.(*projectServiceImpl).SetInUseChecker(rig.store)
	resp, err := svc.CreateProject(ctx, &CreateProjectRequest{TenantID: sdlcTestTenant, Name: "held-delete"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	projectID := resp.Project.ID
	if _, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); err == nil {
		t.Fatal("DeleteProject succeeded with its record delete held back")
	}
	return kv, projects, rig, projectID
}

// TestDeleteProject_UnsettledDeleteStaysFencedPastTheTTL: a delete whose
// outcome is unknown and whose settlement fails keeps its fence past the TTL,
// so a bind is refused and the late delete cannot remove a bound project.
func TestDeleteProject_UnsettledDeleteStaysFencedPastTheTTL(t *testing.T) {
	ctx := context.Background()
	kv, _, rig, projectID := heldDeleteRig(t, func(p orchestration.ProjectStore) orchestration.ProjectStore {
		return &unsettleableStore{ProjectStore: p}
	})

	ageSDLCRecord(t, rig, "sdlc_delete_fence", projectID, sdlc.DeleteFenceTTL+time.Second)
	if fenced, err := rig.store.ProjectDeleteFenced(ctx, sdlcTestTenant, projectID); err != nil || !fenced {
		t.Errorf("an unsettled delete's fence went stale: fenced=%v err=%v", fenced, err)
	}

	record := sdlcTestProjectRecord()
	record.ID = projectID
	rig.projects.projects[projectID] = record
	binding := rig.binding()
	binding.ProjectID = projectID
	_, err := rig.svc.Bind(ctx, sdlcTestTenant, binding, BindOptions{LeavePaused: true})
	assertProjectDeleting(t, err)

	if !kv.commit(t) {
		t.Fatal("the held project delete did not apply late")
	}
	if _, err := rig.store.GetBinding(ctx, sdlcTestTenant, projectID); !errors.Is(err, sdlc.ErrNotFound) {
		t.Fatalf("a binding stands on the project the late delete removed: %v", err)
	}
}

// TestDeleteProject_RetriedDeleteSettlesAnUnsettledDelete: once the unsettled
// fence's holder stopped renewing, a retried delete takes it over, deletes the
// project and leaves a tombstone; the held delete then cannot apply.
func TestDeleteProject_RetriedDeleteSettlesAnUnsettledDelete(t *testing.T) {
	ctx := context.Background()
	kv, projects, rig, projectID := heldDeleteRig(t, func(p orchestration.ProjectStore) orchestration.ProjectStore {
		return &unsettleableStore{ProjectStore: p}
	})

	ageSDLCRecord(t, rig, "sdlc_delete_fence", projectID, sdlc.DeleteFenceTTL+time.Second)
	svc2 := NewProjectService(projects)
	svc2.(*projectServiceImpl).SetInUseChecker(rig.store)
	if _, err := svc2.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); err != nil {
		t.Fatalf("retried DeleteProject: %v", err)
	}
	if _, err := rig.store.FenceProjectDelete(ctx, sdlcTestTenant, projectID); !errors.Is(err, orchestration.ErrProjectNotFound) {
		t.Fatalf("FenceProjectDelete after the retried delete = %v, want a tombstone", err)
	}
	if kv.commit(t) {
		t.Fatal("the held project delete applied after the retried delete")
	}
}

// pausedDeleteStore blocks its first record delete before the store reads the
// record, so a delete can be held between its pend and its record read.
type pausedDeleteStore struct {
	orchestration.ProjectStore
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func (s *pausedDeleteStore) pause() {
	s.once.Do(func() {
		close(s.entered)
		<-s.release
	})
}

func (s *pausedDeleteStore) Delete(ctx context.Context, tenantID, projectID string) error {
	s.pause()
	return s.ProjectStore.Delete(asAPIWriter(ctx), tenantID, projectID)
}

func (s *pausedDeleteStore) DeleteIfUnchanged(ctx context.Context, tenantID, projectID string, readAt time.Time) error {
	s.pause()
	deleter, ok := s.ProjectStore.(orchestration.ProjectVersionedDeleter)
	if !ok {
		return errors.New("test setup: pausedDeleteStore wraps a store without a versioned delete")
	}
	return deleter.DeleteIfUnchanged(asAPIWriter(ctx), tenantID, projectID, readAt)
}

func (s *pausedDeleteStore) SettleDelete(ctx context.Context, tenantID, projectID string) (bool, error) {
	settler, ok := s.ProjectStore.(orchestration.ProjectDeleteSettler)
	if !ok {
		return false, errors.New("test setup: pausedDeleteStore wraps a project store that cannot settle a delete")
	}
	return settler.SettleDelete(ctx, tenantID, projectID)
}

// TestDeleteProject_StaleDeleteCannotRemoveAProjectBoundAfterItsFenceWasTakenOver:
// delete A stalls past its pend, its fence ages out, delete B takes the fence
// over, fails, settles the record in place and releases the fence, and a bind
// lands. A then resumes: its delete is refused and the bound project stands.
func TestDeleteProject_StaleDeleteCannotRemoveAProjectBoundAfterItsFenceWasTakenOver(t *testing.T) {
	ctx := context.Background()
	inner, ok := orchestration.NewMemoryTaskKV().(qrdbsdk.AtomicKVStore)
	if !ok {
		t.Fatal("the memory KV takes no guarded writes")
	}
	projects := orchestration.NewProjectStore(inner)
	rig := newSDLCServiceRig(t)

	paused := &pausedDeleteStore{ProjectStore: projects, entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	releaseA := func() { releaseOnce.Do(func() { close(paused.release) }) }
	t.Cleanup(releaseA)
	svcA := NewProjectService(paused)
	svcA.(*projectServiceImpl).SetInUseChecker(rig.store)
	svcA.(*projectServiceImpl).fenceRenewTicks = make(chan time.Time)
	resp, err := svcA.CreateProject(ctx, &CreateProjectRequest{TenantID: sdlcTestTenant, Name: "stale-delete"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	projectID := resp.Project.ID

	errA := make(chan error, 1)
	go func() {
		_, err := svcA.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID})
		errA <- err
	}()
	<-paused.entered

	ageSDLCRecord(t, rig, "sdlc_delete_fence", projectID, sdlc.DeleteFenceTTL+time.Second)
	svcB := NewProjectService(&failingDeleteStore{ProjectStore: projects})
	svcB.(*projectServiceImpl).SetInUseChecker(rig.store)
	if _, err := svcB.DeleteProject(ctx, &DeleteProjectRequest{TenantID: sdlcTestTenant, ProjectID: projectID}); err == nil {
		t.Fatal("delete B succeeded with its record delete failing")
	}
	if fenced, err := rig.store.ProjectDeleteFenced(ctx, sdlcTestTenant, projectID); err != nil || fenced {
		t.Fatalf("after delete B: fenced=%v err=%v, want B released the fence after settling", fenced, err)
	}

	record := sdlcTestProjectRecord()
	record.ID = projectID
	rig.projects.projects[projectID] = record
	binding := rig.binding()
	binding.ProjectID = projectID
	if _, err := rig.svc.Bind(ctx, sdlcTestTenant, binding, BindOptions{}); err != nil {
		t.Fatalf("Bind after delete B: %v", err)
	}

	releaseA()
	if err := <-errA; err == nil {
		t.Fatal("the stale delete was not refused")
	}
	if _, err := projects.Get(ctx, sdlcTestTenant, projectID); err != nil {
		t.Fatalf("the bound project did not survive the stale delete: %v", err)
	}
	if _, err := rig.store.GetBinding(ctx, sdlcTestTenant, projectID); err != nil {
		t.Fatalf("binding after the stale delete: %v", err)
	}
}

// markHookStore runs before ahead of the deleting mark and after once it
// has landed, so a test can place a change on either side of it. It
// forwards the guarded record writes the delete path type-asserts for.
type markHookStore struct {
	orchestration.ProjectStore
	before func()
	after  func()
}

func (m *markHookStore) MarkDeleting(ctx context.Context, tenantID, projectID string, readAt time.Time) (time.Time, error) {
	if m.before != nil {
		m.before()
	}
	marked, err := m.ProjectStore.(orchestration.ProjectDeletingMarker).MarkDeleting(asAPIWriter(ctx), tenantID, projectID, readAt)
	if err == nil && m.after != nil {
		m.after()
	}
	return marked, err
}

func (m *markHookStore) DeleteIfUnchanged(ctx context.Context, tenantID, projectID string, readAt time.Time) error {
	return m.ProjectStore.(orchestration.ProjectVersionedDeleter).DeleteIfUnchanged(asAPIWriter(ctx), tenantID, projectID, readAt)
}

func (m *markHookStore) SettleDelete(ctx context.Context, tenantID, projectID string) (bool, error) {
	return m.ProjectStore.(orchestration.ProjectDeleteSettler).SettleDelete(ctx, tenantID, projectID)
}

// newMarkHookService wires a project service with a managed workspace over a
// markHookStore, and creates one managed project in it.
func newMarkHookService(t *testing.T) (ProjectService, *markHookStore, string, string) {
	t.Helper()
	inner := orchestration.NewInMemoryProjectStore()
	hooked := &markHookStore{ProjectStore: inner}
	svc := NewProjectService(hooked)
	root := t.TempDir()
	workspaces, err := orchestration.NewWorkspaceManager(root)
	if err != nil {
		t.Fatalf("NewWorkspaceManager: %v", err)
	}
	provisioner, err := NewProjectWorkspaceProvisioner(ProjectWorkspaceProvisionerConfig{
		Workspaces: workspaces,
		Git:        &GitProvisioner{},
		Store:      inner,
	})
	if err != nil {
		t.Fatalf("NewProjectWorkspaceProvisioner: %v", err)
	}
	svc.(*projectServiceImpl).SetWorkspaceProvisioner(provisioner)
	resp, err := svc.CreateProject(context.Background(), &CreateProjectRequest{
		TenantID:         "tenant-a",
		Name:             "mark-deleting",
		WorkspaceManaged: true,
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	projectDir := filepath.Join(root, "tenant-a", resp.Project.ID)
	if _, err := os.Stat(projectDir); err != nil {
		t.Fatalf("workspace missing before the delete: %v", err)
	}
	return svc, hooked, resp.Project.ID, projectDir
}

// A managed project updated after DeleteProject read it is refused at the
// deleting mark, before the teardown: the workspace and the update both
// survive (go-quicbaas#1679).
func TestDeleteProject_UpdateBetweenReadAndDeleteKeepsTheWorkspace(t *testing.T) {
	ctx := context.Background()
	svc, hooked, projectID, projectDir := newMarkHookService(t)
	hooked.before = func() {
		if _, err := svc.UpdateProject(ctx, &UpdateProjectRequest{
			TenantID: "tenant-a", ProjectID: projectID, Description: "changed after the delete read it",
		}); err != nil {
			t.Errorf("UpdateProject before the mark: %v", err)
		}
	}

	if _, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: "tenant-a", ProjectID: projectID}); err == nil {
		t.Fatal("the delete of a project changed after its read was not refused")
	}
	if _, err := os.Stat(projectDir); err != nil {
		t.Fatalf("the workspace was torn down by a refused delete: %v", err)
	}
	got, err := svc.GetProject(ctx, &GetProjectRequest{TenantID: "tenant-a", ProjectID: projectID})
	if err != nil {
		t.Fatalf("GetProject after the refused delete: %v", err)
	}
	if got.Project.Description != "changed after the delete read it" {
		t.Fatalf("description = %q, want the update kept", got.Project.Description)
	}
	if got.Project.Provisioning.State == orchestration.ProvisioningStateDeleting {
		t.Fatal("a refused delete left the project marked deleting")
	}
}

// Once the delete has marked the project deleting, an update is refused as
// a delete in progress, and the delete then removes the project and its
// workspace (go-quicbaas#1679).
func TestDeleteProject_UpdateAfterMarkDeletingIsRefused(t *testing.T) {
	ctx := context.Background()
	svc, hooked, projectID, projectDir := newMarkHookService(t)
	var updateErr error
	hooked.after = func() {
		_, updateErr = svc.UpdateProject(ctx, &UpdateProjectRequest{
			TenantID: "tenant-a", ProjectID: projectID, Description: "changed during the teardown",
		})
	}

	if _, err := svc.DeleteProject(ctx, &DeleteProjectRequest{TenantID: "tenant-a", ProjectID: projectID}); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	var inProgress *ProjectDeleteInProgressError
	if !errors.As(updateErr, &inProgress) {
		t.Fatalf("UpdateProject of a deleting project = %v, want a ProjectDeleteInProgressError", updateErr)
	}
	if _, err := os.Stat(projectDir); !os.IsNotExist(err) {
		t.Fatalf("workspace after the delete: stat err %v, want it removed", err)
	}
	_, err := svc.GetProject(ctx, &GetProjectRequest{TenantID: "tenant-a", ProjectID: projectID})
	var notFound *ProjectNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("GetProject after the delete = %v, want a ProjectNotFoundError", err)
	}
}
