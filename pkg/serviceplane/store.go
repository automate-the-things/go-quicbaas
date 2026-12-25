package serviceplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	qberrors "github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// State is where a service is in its lifecycle.
type State string

const (
	// StateTransitioning: a verb has claimed the service and is acting on
	// the node; every other verb is refused until it settles.
	StateTransitioning State = "transitioning"
	// StateRunning: launched.
	StateRunning State = "running"
	// StateStopped: stopped by an operator; start launches it again.
	StateStopped State = "stopped"
	// StateHalted: stopped by the platform (a failed launch, a crash, a lost
	// node); resume or restart launches it again.
	StateHalted State = "halted"
)

// GrantKind is one of the five things deploy grants a service.
type GrantKind string

const (
	GrantIdentity    GrantKind = "identity"
	GrantCertificate GrantKind = "certificate"
	GrantName        GrantKind = "name"
	GrantRBAC        GrantKind = "rbac"
	GrantSecrets     GrantKind = "secrets"
)

// GrantKinds is every grant kind, in the order deploy grants them: the
// secrets grant comes first, so the namespace is reserved before any
// credential is written into it; the certificate is bound to the identity,
// so the identity comes before it.
var GrantKinds = []GrantKind{GrantSecrets, GrantIdentity, GrantCertificate, GrantName, GrantRBAC}

// Service is the stored record of a deployed service.
type Service struct {
	Tenant string `json:"tenant"`
	Name   string `json:"name"`
	// Signed is the manifest as signed; Manifest is its decoded payload.
	Signed   SignedManifest `json:"signed"`
	Manifest Manifest       `json:"-"`
	State    State          `json:"state"`
	// Verb is the verb in progress while State is transitioning.
	Verb Verb `json:"verb,omitempty"`
	// Revision counts deploys and redeploys; Restarts counts restarts.
	Revision int64 `json:"revision"`
	Restarts int64 `json:"restarts"`
	// Grants holds, per kind, the reference the grant returned.
	Grants map[GrantKind]string `json:"grants,omitempty"`
	// Cleanup is set while the record's grants may not match its manifest:
	// a verb granted or revoked part way and could not undo it. Grants then
	// lists every reference that may still be in force, for undeploy to
	// revoke, and
	// start, resume and restart refuse the record until a redeploy grants
	// it anew.
	Cleanup bool `json:"cleanup,omitempty"`
	// RenewClaim is set while a recovery tick renews the running service's
	// grants: the renewer claims the record by compare-and-swap before it
	// touches the registry, so a concurrent renewer that loses the claim
	// never registers or revokes a name. A claim older than the plane's
	// stale-claim window is taken over; any verb's claim clears it.
	RenewClaim *time.Time `json:"renew_claim,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
	// Release is the release the service runs once a rollout switched it;
	// its manifest is then the service's Manifest. Nil for a service that
	// runs the manifest it was deployed with.
	Release *Release `json:"release,omitempty"`
	// Node names the node agent that owns the service's container. The
	// launcher records it at the first launch, and every later launch and
	// halt goes to that agent only: a container is never taken for halted
	// because some other host's engine does not know it.
	Node string `json:"node,omitempty"`
	// Slot is the A/B slot the service's running instance occupies; empty
	// for the instance Deploy launched.
	Slot string `json:"slot,omitempty"`
	// Endpoint is the routable host:port the running instance's first
	// port is published at. The launcher picks a host port per instance
	// (never the container port itself, so A/B slots and tenants that
	// expose the same port coexist) and records it at each launch; the
	// name grant registers it only once the instance runs, and for a slot
	// only at the switch.
	Endpoint string `json:"endpoint,omitempty"`
	// Published is the host:port each tcp port of the running instance is
	// reached at, by the port's name. The launcher records it at each
	// launch of an instance with probes, so a node agent that starts again
	// probes the ports the instance was launched with.
	Published map[string]string `json:"published,omitempty"`
	// Unready is why the running instance is not registered under the
	// service's name: a probe has yet to report it ready, or reported that
	// it is not. Empty for an instance that is served. Renewal leaves the
	// name of an unready instance alone.
	Unready string `json:"unready,omitempty"`
	// Config lists, for each configuration reference the launcher resolved
	// at the running instance's launch, its kind, path and the version it
	// read: never the value.
	Config []ConfigResolution `json:"config,omitempty"`
	// SlotEndpoints is the endpoint each filled slot's instance is
	// published at, until a switch makes it the Endpoint.
	SlotEndpoints map[string]string `json:"slot_endpoints,omitempty"`
	// SlotPublished is the Published of each filled slot's instance, until
	// a switch makes it the service's.
	SlotPublished map[string]map[string]string `json:"slot_published,omitempty"`
	// SlotConfig is what each filled slot's instance resolved at its
	// launch, until a switch makes it the Config.
	SlotConfig map[string][]ConfigResolution `json:"slot_config,omitempty"`
	// SlotUnready is why each filled slot's instance is not ready, until a
	// switch makes it the Unready; a ready slot has no entry.
	SlotUnready map[string]string `json:"slot_unready,omitempty"`
	// Slots is the release each filled slot runs, the active one included.
	Slots map[string]Release `json:"slots,omitempty"`
	// Epoch is the newest rollout claim a slot change was made under; a
	// slot change under an older one is refused (ErrFenced).
	Epoch uint64 `json:"epoch,omitempty"`
	// Generation names the deployment: Deploy draws a fresh one for each
	// record it creates and every later verb keeps it. A rollout is bound
	// to the generation it began under, so one left unfinished by an
	// undeploy is retired rather than resumed against a service deployed
	// again under the same name.
	Generation string `json:"generation,omitempty"`
	// Writer is the service's manager: the writer-class record of the code
	// path that deployed it (class api for the services verbs). Every later
	// verb must come from the same writer, and a status write the platform
	// makes keeps it; a record with none is refused every class write.
	Writer writerclass.Record `json:"writer"`
}

// ConfigResolution records one configuration reference resolved at a
// launch: the kind (parameter or secret), the path and the version read.
// It never carries the value.
type ConfigResolution struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Version string `json:"version"`
}

// Guard arbitrates writes: Create writes only an absent key, Swap replaces
// only the value held. go-qrdb's cas.Writer is the server's Guard; each call
// is one Raft proposal, so racing nodes get one winner.
type Guard interface {
	Create(ctx context.Context, key string, value []byte) (bool, error)
	Swap(ctx context.Context, key string, held, next []byte) (bool, error)
	// Delete removes key only while it still holds held; false means
	// another writer replaced or removed it first.
	Delete(ctx context.Context, key string, held []byte) (bool, error)
}

// Reader reads and removes records; interfaces.KVStore satisfies it.
type Reader interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Scan(ctx context.Context, prefix string, fn func(key string, value []byte) error) error
	Delete(ctx context.Context, key string) error
}

// Store keeps service records in go-qrdb under __sys:serviceplane/services/.
type Store struct {
	guard Guard
	kv    Reader
}

// NewStore returns a store over guard and kv.
func NewStore(guard Guard, kv Reader) (*Store, error) {
	if guard == nil || kv == nil {
		return nil, fmt.Errorf("%w: a store needs a guard and a reader", ErrConfig)
	}
	return &Store{guard: guard, kv: kv}, nil
}

// keyPrefix puts service records in go-qrdb's reserved "__sys:" namespace,
// as the placement store does: the namespace is excluded from user-facing
// scans and from MVCC restore, so a tenant's key listing never shows a
// service record and a restore of user data never rewrites one.
const keyPrefix = "__sys:serviceplane/services/"

func serviceKey(tenant, name string) string { return keyPrefix + tenant + "/" + name }

// stored is a record and the exact bytes it was read as, which a Swap holds.
type stored struct {
	svc *Service
	raw []byte
}

// writerKind is the kind a refused write to a service record names.
const writerKind = "service"

// platformKey marks a context whose service writes are status the platform
// sets (recovery, a halt, a renewal, a rollout's slot change), not class
// writes.
type platformKey struct{}

// asPlatform returns ctx marking its service writes as platform status
// writes: swap then runs no writer-class check and keeps the record's
// writer. Only the plane's status paths set it; it is never read from a
// request.
func asPlatform(ctx context.Context) context.Context {
	return context.WithValue(ctx, platformKey{}, true)
}

// platformWrite reports whether asPlatform marked ctx.
func platformWrite(ctx context.Context) bool {
	v, _ := ctx.Value(platformKey{}).(bool)
	return v
}

// checkWriter runs the one-manager check of the class write wop on the
// service tenant/name, whose stored record holds held (zero for a create),
// against the writer ctx carries (writerclass.WithWriter). A refusal, a
// writer with no class included, is ErrConflict wrapping the
// *writerclass.RefusedError that names the service and both records.
func (s *Store) checkWriter(ctx context.Context, op string, wop writerclass.Op, tenant, name string, held writerclass.Record) error {
	writer, _ := writerclass.WriterFrom(ctx)
	err := writerclass.Check(held, writer, wop)
	if err == nil {
		return nil
	}
	var refused *writerclass.RefusedError
	if errors.As(err, &refused) {
		refused.Kind, refused.Name = writerKind, name
	}
	return s.fail(op, tenant, name, ErrConflict, err)
}

// create stores svc, which must be absent, as a class create: the writer
// ctx carries becomes the record's manager.
func (s *Store) create(ctx context.Context, svc *Service) (*stored, error) {
	if err := s.checkWriter(ctx, "deploy", writerclass.OpCreate, svc.Tenant, svc.Name, writerclass.Record{}); err != nil {
		return nil, err
	}
	svc.Writer, _ = writerclass.WriterFrom(ctx)
	raw, err := json.Marshal(svc)
	if err != nil {
		return nil, s.fail("deploy", svc.Tenant, svc.Name, ErrStore, err)
	}
	ok, err := s.guard.Create(ctx, serviceKey(svc.Tenant, svc.Name), raw)
	if err != nil {
		return nil, s.fail("deploy", svc.Tenant, svc.Name, ErrStore, err)
	}
	if !ok {
		return nil, s.fail("deploy", svc.Tenant, svc.Name, ErrExists, nil)
	}
	return &stored{svc: svc, raw: raw}, nil
}

func (s *Store) load(ctx context.Context, op, tenant, name string) (*stored, error) {
	if tenant == "" || name == "" {
		return nil, s.fail(op, tenant, name, ErrNotFound, nil)
	}
	raw, err := s.kv.Get(ctx, serviceKey(tenant, name))
	if err != nil {
		if qberrors.IsNotFound(err) {
			return nil, s.fail(op, tenant, name, ErrNotFound, nil)
		}
		return nil, s.fail(op, tenant, name, ErrStore, err)
	}
	if raw == nil {
		return nil, s.fail(op, tenant, name, ErrNotFound, nil)
	}
	svc, err := decodeService(raw)
	if err != nil {
		return nil, s.fail(op, tenant, name, ErrStore, err)
	}
	return &stored{svc: svc, raw: raw}, nil
}

// swap replaces cur with next; losing the arbitration is ErrConflict. It
// is a class write, refused unless the writer ctx carries manages cur,
// except on a ctx asPlatform marked. Either way next keeps cur's writer:
// no write changes a service's manager.
func (s *Store) swap(ctx context.Context, op string, cur *stored, next *Service) (*stored, error) {
	if !platformWrite(ctx) {
		if err := s.checkWriter(ctx, op, writerclass.OpUpdate, cur.svc.Tenant, cur.svc.Name, cur.svc.Writer); err != nil {
			return nil, err
		}
	}
	next.Writer = cur.svc.Writer
	raw, err := json.Marshal(next)
	if err != nil {
		return nil, s.fail(op, next.Tenant, next.Name, ErrStore, err)
	}
	ok, err := s.guard.Swap(ctx, serviceKey(next.Tenant, next.Name), cur.raw, raw)
	if err != nil {
		return nil, s.fail(op, next.Tenant, next.Name, ErrStore, err)
	}
	if !ok {
		return nil, s.fail(op, next.Tenant, next.Name, ErrConflict, nil)
	}
	return &stored{svc: next, raw: raw}, nil
}

// remove deletes cur, a class delete refused unless the writer ctx carries
// manages it.
func (s *Store) remove(ctx context.Context, op string, cur *stored) error {
	svc := cur.svc
	if err := s.checkWriter(ctx, op, writerclass.OpDelete, svc.Tenant, svc.Name, svc.Writer); err != nil {
		return err
	}
	ok, err := s.guard.Delete(ctx, serviceKey(svc.Tenant, svc.Name), cur.raw)
	if err != nil {
		return s.fail(op, svc.Tenant, svc.Name, ErrStore, err)
	}
	if ok {
		return nil
	}
	// The record no longer holds what this holder read: removed already is
	// success, any other record is a newer holder's and is left alone.
	if _, err := s.load(ctx, op, svc.Tenant, svc.Name); errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	return s.fail(op, svc.Tenant, svc.Name, ErrConflict, nil)
}

// Get returns the tenant's service name.
func (s *Store) Get(ctx context.Context, tenant, name string) (*Service, error) {
	st, err := s.load(ctx, "get", tenant, name)
	if err != nil {
		return nil, err
	}
	return st.svc, nil
}

// List returns the tenant's services in name order.
func (s *Store) List(ctx context.Context, tenant string) ([]*Service, error) {
	if strings.TrimSpace(tenant) == "" || strings.Contains(tenant, "/") {
		return nil, s.fail("list", tenant, "", ErrNotFound, nil)
	}
	var out []*Service
	err := s.kv.Scan(ctx, keyPrefix+tenant+"/", func(_ string, value []byte) error {
		svc, err := decodeService(value)
		if err != nil {
			return err
		}
		out = append(out, svc)
		return nil
	})
	if err != nil {
		return nil, s.fail("list", tenant, "", ErrStore, err)
	}
	return out, nil
}

// listAll returns every tenant's services, for recovery of abandoned claims.
func (s *Store) listAll(ctx context.Context) ([]*Service, error) {
	var out []*Service
	err := s.kv.Scan(ctx, keyPrefix, func(_ string, value []byte) error {
		svc, err := decodeService(value)
		if err != nil {
			return err
		}
		out = append(out, svc)
		return nil
	})
	if err != nil {
		return nil, s.fail("recover", "", "", ErrStore, err)
	}
	return out, nil
}

func (s *Store) fail(op, tenant, name string, sentinel, cause error) error {
	return &ServiceError{Op: op, Tenant: tenant, Name: name, Sentinel: sentinel, Cause: cause}
}

func decodeService(raw []byte) (*Service, error) {
	var svc Service
	if err := json.Unmarshal(raw, &svc); err != nil {
		return nil, err
	}
	if svc.Release != nil {
		if sr := svc.Release.Signed; sr != nil {
			// The active manifest is the signed release's, not a copy
			// stored beside it.
			var signed Release
			if err := json.Unmarshal(sr.Payload, &signed); err != nil {
				return nil, err
			}
			svc.Release.Manifest = signed.Manifest
		}
		svc.Manifest = svc.Release.Manifest
		return &svc, nil
	}
	if err := json.Unmarshal(svc.Signed.Payload, &svc.Manifest); err != nil {
		return nil, err
	}
	return &svc, nil
}

// KeyID is the key that signed what the service runs: the release a
// rollout switched it to, or else the manifest it was deployed with.
func (s *Service) KeyID() string {
	if s.Release != nil && s.Release.Signed != nil {
		return s.Release.Signed.KeyID
	}
	return s.Signed.KeyID
}

// Job records sit beside the service records in the "__sys:" namespace, a
// job's runs under a prefix of their own, so a scan of a tenant's jobs
// never reads a run and a scan of a job's runs never reads another job's.
const (
	jobKeyPrefix    = "__sys:serviceplane/jobs/"
	jobRunKeyPrefix = "__sys:serviceplane/jobruns/"
)

func jobKey(tenant, name string) string { return jobKeyPrefix + tenant + "/" + name }

func jobRunsPrefix(tenant, name string) string { return jobRunKeyPrefix + tenant + "/" + name + "/" }

func jobRunKey(tenant, name, id string) string { return jobRunsPrefix(tenant, name) + id }

// keyPart reports whether v may name one segment of a record key.
func keyPart(v string) bool {
	return strings.TrimSpace(v) != "" && !strings.ContainsAny(v, "/ \t\n")
}

// storedJob is a job record and the exact bytes it was read as.
type storedJob struct {
	job *Job
	raw []byte
}

// storedRun is a run record and the exact bytes it was read as.
type storedRun struct {
	run *JobRun
	raw []byte
}

func (s *Store) failJob(op, tenant, name, run string, sentinel, cause error) error {
	return &jobError{Op: op, Tenant: tenant, Name: name, Run: run, Sentinel: sentinel, Cause: cause}
}

// readKey reads key; absent is (nil, nil).
func (s *Store) readKey(ctx context.Context, key string) ([]byte, error) {
	raw, err := s.kv.Get(ctx, key)
	if err != nil {
		if qberrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return raw, nil
}

func (s *Store) createJob(ctx context.Context, job *Job) (*storedJob, error) {
	if !keyPart(job.Tenant) || !keyPart(job.Name) {
		return nil, s.failJob("deploy", job.Tenant, job.Name, "", errJobNotFound, nil)
	}
	raw, err := json.Marshal(job)
	if err != nil {
		return nil, s.failJob("deploy", job.Tenant, job.Name, "", ErrStore, err)
	}
	ok, err := s.guard.Create(ctx, jobKey(job.Tenant, job.Name), raw)
	if err != nil {
		return nil, s.failJob("deploy", job.Tenant, job.Name, "", ErrStore, err)
	}
	if !ok {
		return nil, s.failJob("deploy", job.Tenant, job.Name, "", errJobExists, nil)
	}
	return &storedJob{job: job, raw: raw}, nil
}

func (s *Store) loadJob(ctx context.Context, op, tenant, name string) (*storedJob, error) {
	if !keyPart(tenant) || !keyPart(name) {
		return nil, s.failJob(op, tenant, name, "", errJobNotFound, nil)
	}
	raw, err := s.readKey(ctx, jobKey(tenant, name))
	if err != nil {
		return nil, s.failJob(op, tenant, name, "", ErrStore, err)
	}
	if raw == nil {
		return nil, s.failJob(op, tenant, name, "", errJobNotFound, nil)
	}
	job, err := decodeJob(raw)
	if err != nil {
		return nil, s.failJob(op, tenant, name, "", ErrStore, err)
	}
	return &storedJob{job: job, raw: raw}, nil
}

// swapJob replaces cur with next; losing the arbitration is ErrConflict.
func (s *Store) swapJob(ctx context.Context, op string, cur *storedJob, next *Job) (*storedJob, error) {
	raw, err := json.Marshal(next)
	if err != nil {
		return nil, s.failJob(op, next.Tenant, next.Name, "", ErrStore, err)
	}
	ok, err := s.guard.Swap(ctx, jobKey(next.Tenant, next.Name), cur.raw, raw)
	if err != nil {
		return nil, s.failJob(op, next.Tenant, next.Name, "", ErrStore, err)
	}
	if !ok {
		return nil, s.failJob(op, next.Tenant, next.Name, "", ErrConflict, nil)
	}
	return &storedJob{job: next, raw: raw}, nil
}

// removeJob deletes cur while it still holds what was read; a record
// already gone is success, a newer one is ErrConflict and is left alone.
func (s *Store) removeJob(ctx context.Context, op string, cur *storedJob) error {
	job := cur.job
	ok, err := s.guard.Delete(ctx, jobKey(job.Tenant, job.Name), cur.raw)
	if err != nil {
		return s.failJob(op, job.Tenant, job.Name, "", ErrStore, err)
	}
	if ok {
		return nil
	}
	if _, err := s.loadJob(ctx, op, job.Tenant, job.Name); errors.Is(err, errJobNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	return s.failJob(op, job.Tenant, job.Name, "", ErrConflict, nil)
}

// job returns the tenant's job name.
func (s *Store) job(ctx context.Context, tenant, name string) (*Job, error) {
	st, err := s.loadJob(ctx, "get", tenant, name)
	if err != nil {
		return nil, err
	}
	return st.job, nil
}

// jobs returns the tenant's jobs in name order.
func (s *Store) jobs(ctx context.Context, tenant string) ([]*Job, error) {
	if !keyPart(tenant) {
		return nil, s.failJob("list", tenant, "", "", errJobNotFound, nil)
	}
	var out []*Job
	err := s.kv.Scan(ctx, jobKeyPrefix+tenant+"/", func(_ string, value []byte) error {
		job, err := decodeJob(value)
		if err != nil {
			return err
		}
		out = append(out, job)
		return nil
	})
	if err != nil {
		return nil, s.failJob("list", tenant, "", "", ErrStore, err)
	}
	return out, nil
}

func (s *Store) createRun(ctx context.Context, run *JobRun) (*storedRun, error) {
	if !keyPart(run.Tenant) || !keyPart(run.Name) || !keyPart(run.ID) {
		return nil, s.failJob("run", run.Tenant, run.Name, run.ID, errRunNotFound, nil)
	}
	if !keyPart(run.Generation) || !runIDOf(run.ID, run.Generation) {
		return nil, s.failJob("run", run.Tenant, run.Name, run.ID, errRunNotFound,
			fmt.Errorf("run id %q is not of generation %q", run.ID, run.Generation))
	}
	raw, err := json.Marshal(run)
	if err != nil {
		return nil, s.failJob("run", run.Tenant, run.Name, run.ID, ErrStore, err)
	}
	ok, err := s.guard.Create(ctx, jobRunKey(run.Tenant, run.Name, run.ID), raw)
	if err != nil {
		return nil, s.failJob("run", run.Tenant, run.Name, run.ID, ErrStore, err)
	}
	if !ok {
		return nil, s.failJob("run", run.Tenant, run.Name, run.ID, errRunExists, nil)
	}
	return &storedRun{run: run, raw: raw}, nil
}

func (s *Store) loadRun(ctx context.Context, op, tenant, name, id string) (*storedRun, error) {
	if !keyPart(tenant) || !keyPart(name) || !keyPart(id) {
		return nil, s.failJob(op, tenant, name, id, errRunNotFound, nil)
	}
	raw, err := s.readKey(ctx, jobRunKey(tenant, name, id))
	if err != nil {
		return nil, s.failJob(op, tenant, name, id, ErrStore, err)
	}
	if raw == nil {
		return nil, s.failJob(op, tenant, name, id, errRunNotFound, nil)
	}
	var run JobRun
	if err := json.Unmarshal(raw, &run); err != nil {
		return nil, s.failJob(op, tenant, name, id, ErrStore, err)
	}
	return &storedRun{run: &run, raw: raw}, nil
}

// swapRun replaces cur with next; losing the arbitration is ErrConflict.
//
// A run's identity is immutable: next must keep cur's tenant, job name, ID
// and generation, so a stored run is never attributed to another deployment.
func (s *Store) swapRun(ctx context.Context, op string, cur *storedRun, next *JobRun) (*storedRun, error) {
	if c := cur.run; next.Tenant != c.Tenant || next.Name != c.Name || next.ID != c.ID || next.Generation != c.Generation {
		return nil, s.failJob(op, c.Tenant, c.Name, c.ID, ErrStore,
			fmt.Errorf("run identity is immutable: %s/%s/%s of generation %q cannot become %s/%s/%s of generation %q",
				c.Tenant, c.Name, c.ID, c.Generation, next.Tenant, next.Name, next.ID, next.Generation))
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return nil, s.failJob(op, next.Tenant, next.Name, next.ID, ErrStore, err)
	}
	ok, err := s.guard.Swap(ctx, jobRunKey(next.Tenant, next.Name, next.ID), cur.raw, raw)
	if err != nil {
		return nil, s.failJob(op, next.Tenant, next.Name, next.ID, ErrStore, err)
	}
	if !ok {
		return nil, s.failJob(op, next.Tenant, next.Name, next.ID, ErrConflict, nil)
	}
	return &storedRun{run: next, raw: raw}, nil
}

// jobRun returns run id of the tenant's job name.
func (s *Store) jobRun(ctx context.Context, tenant, name, id string) (*JobRun, error) {
	st, err := s.loadRun(ctx, "get", tenant, name, id)
	if err != nil {
		return nil, err
	}
	return st.run, nil
}

// jobRuns returns the runs of the tenant's job name in id order.
func (s *Store) jobRuns(ctx context.Context, tenant, name string) ([]*JobRun, error) {
	if !keyPart(tenant) || !keyPart(name) {
		return nil, s.failJob("list", tenant, name, "", errJobNotFound, nil)
	}
	out, err := s.scanRuns(ctx, jobRunsPrefix(tenant, name))
	if err != nil {
		return nil, s.failJob("list", tenant, name, "", ErrStore, err)
	}
	return out, nil
}

// listAllRuns returns every tenant's runs, for a node's reconcile tick.
func (s *Store) listAllRuns(ctx context.Context) ([]*JobRun, error) {
	out, err := s.scanRuns(ctx, jobRunKeyPrefix)
	if err != nil {
		return nil, s.failJob("reconcile", "", "", "", ErrStore, err)
	}
	return out, nil
}

func (s *Store) scanRuns(ctx context.Context, prefix string) ([]*JobRun, error) {
	var out []*JobRun
	err := s.kv.Scan(ctx, prefix, func(_ string, value []byte) error {
		var run JobRun
		if err := json.Unmarshal(value, &run); err != nil {
			return err
		}
		out = append(out, &run)
		return nil
	})
	return out, err
}

// decodeJob decodes a job record and the manifest its signed payload
// carries: the manifest is never a copy stored beside the signature.
func decodeJob(raw []byte) (*Job, error) {
	var job Job
	if err := json.Unmarshal(raw, &job); err != nil {
		return nil, err
	}
	m, err := decodeJobManifest(job.Signed.Payload)
	if err != nil {
		return nil, err
	}
	job.Manifest = *m
	return &job, nil
}
