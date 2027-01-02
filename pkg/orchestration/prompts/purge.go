package prompts

import (
	"context"
	"errors"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
)

// tenantPurgeWorkers bounds the deletes a tenant purge has in flight. Each
// delete is a replicated write, so a tenant's prompt set must not cost one
// commit round per prompt.
const tenantPurgeWorkers = 8

// PurgeTenant deletes the tenant-wide record of every registered prompt for
// tenantID, at most tenantPurgeWorkers at a time. Tenant deletion calls it
// before the tenant's store is torn down. Project-scoped records and any
// other tenant keys are left to the engine's keyspace reclaim.
//
// An absent record is already deleted, so a repeated purge succeeds. The
// purge fails closed: after the first failure no further delete is started,
// the deletes in flight are waited for, and every failure is returned
// joined. The system tenant and a blank id are refused; the system set is
// never touched.
func (s *Seeder) PurgeTenant(ctx context.Context, tenantID string) error {
	if tenantID == "" {
		return &InvalidInputError{Field: "tenant_id", Message: "a tenant purge names the tenant"}
	}
	if tenantID == qrdbsdk.SystemTenantID {
		return &InvalidInputError{Field: "tenant_id", Message: "the system prompt set is never purged"}
	}

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		errs   []error
		failed bool
	)
	slots := make(chan struct{}, tenantPurgeWorkers)
	for _, ref := range s.refs(tenantID) {
		slots <- struct{}{}
		mu.Lock()
		stop := failed
		mu.Unlock()
		if stop {
			<-slots
			break
		}
		wg.Add(1)
		go func(ref Ref) {
			defer wg.Done()
			defer func() { <-slots }()
			if err := s.store.Delete(ctx, ref); err != nil {
				mu.Lock()
				failed = true
				errs = append(errs, err)
				mu.Unlock()
			}
		}(ref)
	}
	wg.Wait()
	return errors.Join(errs...)
}
