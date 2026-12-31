package orchestration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// VolumeStateFile is the file in the attacher's staging dir where the
// VolumeRuntime records the volumes it holds. A claim name starts with a
// lower-case letter or digit, so it cannot clash with a volume's mount point.
const VolumeStateFile = ".quicbaas-attachments.json"

// VolumeStateLockFile is the file in the staging dir a VolumeRuntime holds an
// exclusive lock on, so one runtime at a time owns the dir's state file.
const VolumeStateLockFile = ".quicbaas-attachments.lock"

// VolumeRuntime is the node agent's launch path for workloads that declare
// volumes. It wraps the node's ContainerRuntime: Run and RunInteractive
// attach the spec's VolumeClaims (provisioning or growing them first), hand
// the inner runtime a copy of the spec with the volumes resolved into bind
// mounts, and release the volumes again when the start fails. Stop and Remove
// release a container's volumes after the inner runtime has stopped it.
// ReconcileVolumes releases those of a container that is gone without
// either, such as an interactive container that exited and was removed by
// --rm.
//
// A volume has one owner on the node, from the start of its launch until its
// release: a launch claiming a volume another container holds, or one a
// failed release left pending, is refused with ErrVolumeInUse before anything
// is attached. The volumes held are written to VolumeStateFile in the staging
// dir after every change, each one before its Attach and again after it, so a
// node killed part way through a launch, or a restarted one, keeps refusing them and
// releases them through ReleaseRecovered once the startup sweep has removed
// their containers.
//
// With WithVolumeLockDir, that ownership is host-wide and persists in the
// lock dir until release: Close keeps it, since the containers outlive the
// runtime, and a dead daemon's volumes stay refused to other runtimes until
// that daemon restarts and releases them (or an operator removes the marker
// after confirming its containers are gone).
//
// It must be the outermost runtime, so an attesting runtime inside it measures
// the resolved mounts: the launch measurement covers where each volume is
// mounted, not just that one was asked for.
//
// Raw claims (no FSType) are passed through as devices at their Target, which
// only a PrivilegeClassBroker spec may have; any other spec's raw claim is
// refused with ErrDevicePassthroughDenied before anything is provisioned.
//
// Optional capabilities of the wrapped runtime (image listing, the orphan
// sweep, the reaper's listing, trust tiers) are found through RuntimeAs, not
// by type assertion on the wrapper.
type VolumeRuntime struct {
	ContainerRuntime

	attacher  *VolumeAttacher
	statePath string

	mu sync.Mutex
	// lock holds the staging dir's VolumeStateLockFile until Close.
	lock *os.File
	// attached maps a container's ID and its name to its record.
	attached map[string]*volumeRecord
	// pending holds volumes a failed launch's rollback, or a failed release of
	// a gone container, could not release; they are retried before the next
	// volume launch and by RetryPendingReleases.
	pending []AttachedVolume
	// owned maps a claim name to the volume its owner holds; a launch's entry
	// has no VolumeID until the volume is journaled, before its Attach.
	owned map[string]AttachedVolume
	// recovered holds the volumes read from the state file at start, owned by
	// containers of an earlier run of the node.
	recovered []AttachedVolume
	// holders maps an owned volume's claim name to the name of the container
	// that holds it, for launches whose spec has a name. It is written to the
	// state file with the volumes, so a restarted runtime can file recovered
	// volumes under their container again (AdoptRecovered).
	holders map[string]string
	// lockDir is the host-wide directory each owned volume's lock is held
	// under; empty means no cross-process lock.
	lockDir string
	// volLocks holds the per-volume locks under lockDir, by claim name, from
	// a volume's reservation until it is no longer owned.
	volLocks map[string]*os.File
	// owner, when set, is the ContainerOwnerLabel every volume launch must
	// carry.
	owner string
	// reconcileGrace is how old a launch must be before ReconcileVolumes may
	// release it for missing from the owner listing.
	reconcileGrace time.Duration
}

// WithVolumeOwner refuses a volume launch whose ContainerOwnerLabel is not
// owner, so every volume container is one the owner's startup sweep removes
// before ReleaseRecovered releases its volumes. Empty means no check.
func WithVolumeOwner(owner string) VolumeRuntimeOption {
	return func(r *VolumeRuntime) { r.owner = strings.TrimSpace(owner) }
}

// VolumeRuntimeOption configures a VolumeRuntime.
type VolumeRuntimeOption func(*VolumeRuntime)

// WithVolumeLockDir makes each owned volume hold a host-wide lock,
// <dir>/<claim name>.lock, from its reservation until its release, so two
// runtimes over the same backing storage never own one volume at once. dir
// names the storage namespace; empty means no cross-process lock.
//
// Ownership also persists in dir as <claim name>.owner, naming the owning
// runtime's state file, until the volume's release. The flock ends with the
// process, but the marker does not: a dead daemon's volumes, which its
// surviving containers may still use, stay refused to every other runtime
// until that daemon restarts and releases them, or an operator removes the
// marker after confirming its containers are gone.
func WithVolumeLockDir(dir string) VolumeRuntimeOption {
	return func(r *VolumeRuntime) { r.lockDir = dir }
}

// WithVolumeReconcileGrace sets how old a launch must be before
// ReconcileVolumes releases its volumes for missing from the owner listing:
// an interactive container is created asynchronously, after its launch
// returns, so a younger one may not be listed yet. The default is
// DefaultContainerReapGrace; a negative d means 0.
func WithVolumeReconcileGrace(d time.Duration) VolumeRuntimeOption {
	return func(r *VolumeRuntime) { r.reconcileGrace = max(d, 0) }
}

// volumeRecord is one container's held volumes, filed under each of keys. Its
// own mutex serialises concurrent teardowns of that container, so a volume is
// never released twice.
type volumeRecord struct {
	mu   sync.Mutex
	keys []string
	vols []AttachedVolume
	// tracked is when the launch was tracked; set once, before the record is
	// filed.
	tracked time.Time
}

// volumeState is the state file's content.
type volumeState struct {
	Volumes []AttachedVolume `json:"volumes"`
	// Holders maps a volume's claim name to the name of the container that
	// holds it. A state file written before it existed has none.
	Holders map[string]string `json:"holders,omitempty"`
}

var (
	_ RuntimeUnwrapper          = (*VolumeRuntime)(nil)
	_ ContainerVolumeReleaser   = (*VolumeRuntime)(nil)
	_ RecoveredVolumeReleaser   = (*VolumeRuntime)(nil)
	_ PendingVolumeReleaser     = (*VolumeRuntime)(nil)
	_ ContainerVolumeReconciler = (*VolumeRuntime)(nil)
)

// NewVolumeRuntime wraps inner with the attacher's volumes. It reads the
// volumes an earlier run of the node left held from the staging dir's state
// file: they stay owned until ReleaseRecovered releases them. A state file
// that cannot be read is an error, so the node does not start blind.
//
// The runtime holds the staging dir exclusively, through a lock on its
// VolumeStateLockFile, until Close or the process exits: a second runtime on
// the same dir gets ErrVolumeStateLocked.
func NewVolumeRuntime(inner ContainerRuntime, attacher *VolumeAttacher, opts ...VolumeRuntimeOption) (*VolumeRuntime, error) {
	if inner == nil {
		return nil, fmt.Errorf("%w: volume runtime: nil container runtime", ErrVolumeInvalidArgument)
	}
	if attacher == nil {
		return nil, fmt.Errorf("%w: volume runtime: nil attacher", ErrVolumeInvalidArgument)
	}
	if err := os.MkdirAll(attacher.stagingDir, 0o700); err != nil {
		return nil, fmt.Errorf("volume runtime: staging dir: %w", err)
	}
	lockPath := filepath.Join(attacher.stagingDir, VolumeStateLockFile)
	lock, err := lockVolumeState(lockPath)
	if err != nil {
		return nil, fmt.Errorf("volume runtime: %s: %w", lockPath, err)
	}
	r := &VolumeRuntime{
		ContainerRuntime: inner,
		attacher:         attacher,
		statePath:        filepath.Join(attacher.stagingDir, VolumeStateFile),
		lock:             lock,
		attached:         make(map[string]*volumeRecord),
		owned:            make(map[string]AttachedVolume),
		holders:          make(map[string]string),
		volLocks:         make(map[string]*os.File),
		reconcileGrace:   DefaultContainerReapGrace,
	}
	for _, opt := range opts {
		opt(r)
	}
	recovered, holders, err := readVolumeState(r.statePath)
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("volume runtime: read %s: %w", r.statePath, err)
	}
	names := make([]string, 0, len(recovered))
	for _, v := range recovered {
		r.owned[v.Claim.Name] = v
		if h := holders[v.Claim.Name]; h != "" {
			r.holders[v.Claim.Name] = h
		}
		names = append(names, v.Claim.Name)
	}
	r.recovered = recovered
	// A recovered volume another runtime now holds fails the start closed.
	r.mu.Lock()
	err = r.lockVolumesLocked(names)
	r.mu.Unlock()
	if err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("volume runtime: recovered volumes: %w", err)
	}
	journaled := make(map[string]bool, len(names))
	for _, n := range names {
		journaled[n] = true
	}
	r.dropUnjournaledMarkers(journaled)
	return r, nil
}

// lockVolumesLocked takes the host-wide lock of each named volume this
// runtime does not hold yet, or of none: on failure the locks this call took
// are dropped. r.mu must be held.
func (r *VolumeRuntime) lockVolumesLocked(names []string) error {
	if r.lockDir == "" || len(names) == 0 {
		return nil
	}
	if err := os.MkdirAll(r.lockDir, 0o700); err != nil {
		return fmt.Errorf("volume runtime: lock dir: %w", err)
	}
	self, err := r.ownerIdentity()
	if err != nil {
		return err
	}
	var took, marked []string
	rollback := func() {
		for _, n := range marked {
			_ = os.Remove(r.ownerMarkerPath(n))
		}
		for _, n := range took {
			r.unlockVolumeLocked(n)
		}
	}
	for _, name := range names {
		if _, ok := r.volLocks[name]; ok {
			continue
		}
		f, err := lockVolumeState(filepath.Join(r.lockDir, name+".lock"))
		if err != nil {
			rollback()
			if errors.Is(err, ErrVolumeStateLocked) {
				return fmt.Errorf("%w: volume %q: held by another volume runtime on this host", ErrVolumeInUse, name)
			}
			return fmt.Errorf("volume %q: lock: %w", name, err)
		}
		r.volLocks[name] = f
		took = append(took, name)
		owner, found, err := r.readOwnerMarker(name)
		if err != nil {
			rollback()
			return err
		}
		if found && owner != self {
			rollback()
			return fmt.Errorf("%w: volume %q: owned by another volume runtime whose containers may still use it", ErrVolumeInUse, name)
		}
		if !found {
			if err := r.writeOwnerMarker(name, self); err != nil {
				rollback()
				return err
			}
			marked = append(marked, name)
		}
	}
	return nil
}

// ownerIdentity is what this runtime writes in the ownership markers: the
// absolute path of its state file, which names its staging dir across
// restarts.
func (r *VolumeRuntime) ownerIdentity() (string, error) {
	abs, err := filepath.Abs(r.statePath)
	if err != nil {
		return "", fmt.Errorf("volume runtime: owner identity: %w", err)
	}
	return abs, nil
}

// ownerMarkerPath is the file under lockDir recording which runtime owns the
// named volume. Unlike the flock, it outlives the owning process.
func (r *VolumeRuntime) ownerMarkerPath(name string) string {
	return filepath.Join(r.lockDir, name+".owner")
}

// readOwnerMarker returns the identity recorded as the named volume's owner,
// and whether a marker exists.
func (r *VolumeRuntime) readOwnerMarker(name string) (string, bool, error) {
	data, err := os.ReadFile(r.ownerMarkerPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("volume %q: read owner marker: %w", name, err)
	}
	return string(data), true, nil
}

// dropUnjournaledMarkers removes this runtime's owner markers for volumes its
// state file does not name. A marker is written when a launch reserves its
// claims, before any claim is journaled, and a journaled claim is attached
// only after its entry, so a marker of this owner with no entry names a
// volume that was never attached: a crash between the reservation and the
// journal left it. Each marker is removed under its volume's flock, after
// re-reading it, so a marker another runtime holds or has since taken is left
// alone. It is best effort: an error leaves the marker in place.
func (r *VolumeRuntime) dropUnjournaledMarkers(recovered map[string]bool) {
	if r.lockDir == "" {
		return
	}
	self, err := r.ownerIdentity()
	if err != nil {
		return
	}
	entries, err := os.ReadDir(r.lockDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		file := e.Name()
		name, ok := strings.CutSuffix(file, ".owner")
		if !ok || name == "" || strings.Contains(file, ".owner.") || recovered[name] {
			continue
		}
		if owner, found, err := r.readOwnerMarker(name); err != nil || !found || owner != self {
			continue
		}
		f, err := lockVolumeState(filepath.Join(r.lockDir, name+".lock"))
		if err != nil {
			continue // another runtime holds the volume
		}
		if owner, found, err := r.readOwnerMarker(name); err == nil && found && owner == self {
			_ = os.Remove(r.ownerMarkerPath(name))
		}
		_ = f.Close()
	}
}

// writeOwnerMarker durably records identity as the named volume's owner.
func (r *VolumeRuntime) writeOwnerMarker(name, identity string) error {
	path := r.ownerMarkerPath(name)
	f, err := os.CreateTemp(r.lockDir, name+".owner.*.tmp")
	if err != nil {
		return fmt.Errorf("volume %q: write owner marker: %w", name, err)
	}
	tmp := f.Name()
	werr := f.Chmod(0o600)
	if werr == nil {
		_, werr = f.WriteString(identity)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("volume %q: write owner marker %s: %w", name, path, werr)
	}
	return nil
}

// disownVolumeLocked ends this runtime's ownership of the named volume: it
// removes the ownership marker, then drops the flock. A marker that cannot be
// removed keeps the volume refused to other runtimes, which fails closed.
func (r *VolumeRuntime) disownVolumeLocked(name string) {
	if _, ok := r.volLocks[name]; ok {
		_ = os.Remove(r.ownerMarkerPath(name))
	}
	r.unlockVolumeLocked(name)
}

// unlockVolumeLocked drops the named volume's host-wide lock. The lock file
// stays: removing it would race another runtime taking it. r.mu must be held.
func (r *VolumeRuntime) unlockVolumeLocked(name string) {
	if f, ok := r.volLocks[name]; ok {
		_ = f.Close()
		delete(r.volLocks, name)
	}
}

// Close releases the staging dir's lock and every volume's host-wide lock. It
// is idempotent.
func (r *VolumeRuntime) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var errs []error
	for name, f := range r.volLocks {
		if err := f.Close(); err != nil {
			errs = append(errs, fmt.Errorf("volume %q: unlock: %w", name, err))
		}
	}
	r.volLocks = make(map[string]*os.File)
	if r.lock != nil {
		errs = append(errs, r.lock.Close()) // closing the only descriptor drops the flock
		r.lock = nil
	}
	return errors.Join(errs...)
}

// readVolumeState returns the volumes the state file records and the name of
// the container holding each, by claim name.
func readVolumeState(path string) ([]AttachedVolume, map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var st volumeState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, nil, err
	}
	for _, v := range st.Volumes {
		if v.Claim.Name == "" || v.VolumeID == "" {
			return nil, nil, fmt.Errorf("%w: a recorded volume has no claim name or volume id", ErrVolumeInvalidArgument)
		}
	}
	return st.Volumes, st.Holders, nil
}

// Unwrap returns the runtime this one wraps.
func (r *VolumeRuntime) Unwrap() ContainerRuntime { return r.ContainerRuntime }

// Attacher returns the runtime's volume attacher.
func (r *VolumeRuntime) Attacher() *VolumeAttacher { return r.attacher }

// Run attaches the spec's volumes and runs the container with them mounted.
func (r *VolumeRuntime) Run(ctx context.Context, spec *ContainerSpec) (string, error) {
	return r.Launch(ctx, spec, r.ContainerRuntime.Run)
}

// Launch attaches the spec's volumes and calls start with the spec that
// mounts them, for a caller that starts the container itself. start returns
// the container's id, and returns it with its error too when the container
// may still exist: Launch then removes that container before it releases the
// volumes. After a start that succeeds the volumes are held under the
// container's id and the spec's name until ReleaseContainer, Stop or Remove.
// A spec without volumes is passed to start as it is.
func (r *VolumeRuntime) Launch(ctx context.Context, spec *ContainerSpec, start func(ctx context.Context, resolved *ContainerSpec) (id string, err error)) (string, error) {
	if spec == nil || len(spec.Volumes) == 0 {
		return start(ctx, spec)
	}
	resolved, vols, err := r.attach(ctx, spec)
	if err != nil {
		return "", err
	}
	id, err := start(ctx, resolved)
	if err != nil {
		if id == "" {
			id = launchedContainerID(err)
		}
		return "", r.removeAndReleaseAfter(ctx, err, id, spec.Name, vols)
	}
	r.track(vols, id, spec.Name)
	return id, nil
}

// RunInteractive attaches the spec's volumes and starts the container with
// them mounted.
func (r *VolumeRuntime) RunInteractive(ctx context.Context, spec *ContainerSpec) (*InteractiveProcess, error) {
	if spec == nil || len(spec.Volumes) == 0 {
		return r.ContainerRuntime.RunInteractive(ctx, spec)
	}
	resolved, vols, err := r.attach(ctx, spec)
	if err != nil {
		return nil, err
	}
	p, err := r.ContainerRuntime.RunInteractive(ctx, resolved)
	if err != nil {
		// The runtime returns no process when a post-launch check refuses
		// a started container; the error then names the container.
		id := launchedContainerID(err)
		if p != nil && p.ContainerID != "" {
			id = p.ContainerID
		}
		return nil, r.removeAndReleaseAfter(ctx, err, id, spec.Name, vols)
	}
	r.track(vols, p.ContainerID, spec.Name)
	return p, nil
}

// Stop stops the container, then releases its volumes.
func (r *VolumeRuntime) Stop(ctx context.Context, containerID string) error {
	return r.teardown(ctx, containerID, r.ContainerRuntime.Stop(ctx, containerID), false)
}

// Remove removes the container, then releases its volumes if Stop has not.
func (r *VolumeRuntime) Remove(ctx context.Context, containerID string) error {
	return r.teardown(ctx, containerID, r.ContainerRuntime.Remove(ctx, containerID), true)
}

// ReleaseContainer releases the volumes of the container filed under the
// first of keys (its ID or its name) that has a record. A caller that removed
// the container through the inner runtime, or knows it under another key,
// releases its volumes with it.
func (r *VolumeRuntime) ReleaseContainer(ctx context.Context, keys ...string) error {
	r.mu.Lock()
	var key string
	for _, k := range keys {
		if k != "" && r.attached[k] != nil {
			key = k
			break
		}
	}
	r.mu.Unlock()
	if key == "" {
		return nil
	}
	return r.release(ctx, key, true)
}

// ReleaseRecovered releases the volumes an earlier run of the node left held.
// Call it once their containers are gone (after the startup sweep). What
// fails to release stays owned and pending, and is retried before the next
// volume launch.
func (r *VolumeRuntime) ReleaseRecovered(ctx context.Context) error {
	r.mu.Lock()
	vols := r.recovered
	r.recovered = nil
	r.mu.Unlock()
	if len(vols) == 0 {
		return nil
	}
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	held, err := r.attacher.release(cctx, vols)
	werr := r.settle(vols, held, true)
	return errors.Join(err, werr)
}

// AdoptRecovered files each recovered volume whose holder the state file
// names under that container's name again, as if this runtime had launched
// it, so a later Stop, Remove or ReleaseContainer by that name releases it.
// Call it once, after NewVolumeRuntime, when the owner's containers outlive
// the process and are halted by name: their volumes stay attached under them.
// A recovered volume with no recorded holder stays recovered. It calls no
// provider method. A runtime whose owner sweeps its containers at start calls
// ReleaseRecovered instead.
func (r *VolumeRuntime) AdoptRecovered() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	byName := make(map[string]*volumeRecord)
	var order []string
	var left []AttachedVolume
	for _, v := range r.recovered {
		name := r.holders[v.Claim.Name]
		if name == "" {
			left = append(left, v)
			continue
		}
		rec := byName[name]
		if rec == nil {
			rec = &volumeRecord{keys: []string{name}, tracked: now}
			byName[name] = rec
			order = append(order, name)
		}
		rec.vols = append(rec.vols, v)
	}
	r.recovered = left
	for _, name := range order {
		r.attached[name] = byName[name]
	}
}

// teardown releases the container's volumes after the inner Stop or Remove
// returned err. An interactive container runs with --rm, so one that exited by
// itself is already gone and the inner call reports it not found: its volumes
// are still released then. A release failure is returned alone, not joined
// with the not-found error, so a caller that treats not-found as success
// still sees it; when the release succeeds the inner error is returned as is.
// removed says the inner call was Remove: a removed or not-found container is
// gone, so what fails to release moves to pending.
func (r *VolumeRuntime) teardown(ctx context.Context, containerID string, err error, removed bool) error {
	var notFound *ContainerNotFoundError
	if err != nil && !errors.As(err, &notFound) {
		return err
	}
	gone := removed || errors.As(err, &notFound)
	if rerr := r.release(ctx, containerID, gone); rerr != nil {
		return rerr
	}
	return err
}

// Attached returns the volumes held for a running container, by its ID or
// its name.
func (r *VolumeRuntime) Attached(containerID string) []AttachedVolume {
	r.mu.Lock()
	rec := r.attached[containerID]
	r.mu.Unlock()
	if rec == nil {
		return nil
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]AttachedVolume(nil), rec.vols...)
}

func (r *VolumeRuntime) attach(ctx context.Context, spec *ContainerSpec) (*ContainerSpec, []AttachedVolume, error) {
	for _, c := range spec.Volumes {
		if c.FSType == "" && spec.PrivilegeClass != PrivilegeClassBroker {
			return nil, nil, fmt.Errorf("%w: volume %q: a raw volume is passed through as a device, which only the %q class may have",
				ErrDevicePassthroughDenied, c.Name, PrivilegeClassBroker)
		}
	}
	if r.owner != "" && spec.Labels[ContainerOwnerLabel] != r.owner {
		return nil, nil, fmt.Errorf("%w: spec %q has %s=%q, want %q",
			ErrVolumeOwnerLabel, spec.Name, ContainerOwnerLabel, spec.Labels[ContainerOwnerLabel], r.owner)
	}
	r.retryPending(ctx)
	if err := r.reserve(spec.Volumes); err != nil {
		return nil, nil, err
	}
	if spec.Name != "" {
		r.mu.Lock()
		for _, c := range spec.Volumes {
			r.holders[c.Name] = spec.Name
		}
		r.mu.Unlock()
	}
	// Each volume is journaled to the state file before its Attach and again
	// after it, so a node killed part way through the batch recovers what it
	// attached; the failure and success paths below rewrite the entries.
	journal := func(v AttachedVolume) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.owned[v.Claim.Name] = v
		return r.persistLocked()
	}
	vols, held, err := r.attacher.attach(ctx, spec.Volumes, journal)
	if err != nil {
		claims := make([]AttachedVolume, 0, len(spec.Volumes))
		for _, c := range spec.Volumes {
			claims = append(claims, AttachedVolume{Claim: c})
		}
		if werr := r.settle(claims, held, true); werr != nil {
			err = errors.Join(err, werr)
		}
		return nil, nil, err
	}
	r.mu.Lock()
	for _, v := range vols {
		r.owned[v.Claim.Name] = v
	}
	werr := r.persistLocked()
	r.mu.Unlock()
	if werr != nil {
		return nil, nil, r.releaseAfter(ctx, werr, vols)
	}
	resolved := *spec
	resolved.Volumes = nil
	resolved.Mounts = append(append([]ContainerMount(nil), spec.Mounts...), ContainerMounts(vols)...)
	if devs := ContainerDevices(vols); len(devs) > 0 {
		resolved.Devices = append(append([]ContainerDevice(nil), spec.Devices...), devs...)
	}
	return &resolved, vols, nil
}

// reserve makes the launch the owner of every claim, or of none when another
// owner holds one of them.
func (r *VolumeRuntime) reserve(claims []VolumeClaim) error {
	// Validated here, before the attacher does, so a claim name cannot
	// escape the lock dir.
	if err := validateClaims(claims); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, 0, len(claims))
	for _, c := range claims {
		if _, ok := r.owned[c.Name]; ok {
			return fmt.Errorf("%w: volume %q", ErrVolumeInUse, c.Name)
		}
		names = append(names, c.Name)
	}
	if err := r.lockVolumesLocked(names); err != nil {
		return err
	}
	for _, c := range claims {
		r.owned[c.Name] = AttachedVolume{Claim: c}
	}
	return nil
}

// settle records the outcome of releasing vols: what is still held keeps its
// owner (and goes to pending when pend is set), the rest is no longer owned.
// It writes the state file and returns the write's error.
func (r *VolumeRuntime) settle(vols, held []AttachedVolume, pend bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range vols {
		delete(r.owned, v.Claim.Name)
	}
	for _, v := range held {
		r.owned[v.Claim.Name] = v
	}
	for _, v := range vols {
		if _, ok := r.owned[v.Claim.Name]; !ok {
			delete(r.holders, v.Claim.Name)
			r.disownVolumeLocked(v.Claim.Name)
		}
	}
	if pend {
		r.pending = append(r.pending, held...)
	}
	return r.persistLocked()
}

// persistLocked writes the owned volumes that have a VolumeID to the state
// file, through a temporary file renamed over it. r.mu must be held.
func (r *VolumeRuntime) persistLocked() error {
	st := volumeState{Volumes: []AttachedVolume{}}
	for _, v := range r.owned {
		if v.VolumeID != "" {
			st.Volumes = append(st.Volumes, v)
			if h := r.holders[v.Claim.Name]; h != "" {
				if st.Holders == nil {
					st.Holders = make(map[string]string)
				}
				st.Holders[v.Claim.Name] = h
			}
		}
	}
	slices.SortFunc(st.Volumes, func(a, b AttachedVolume) int { return strings.Compare(a.Claim.Name, b.Claim.Name) })
	data, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("volume runtime: encode state: %w", err)
	}
	dir := filepath.Dir(r.statePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("volume runtime: write state: %w", err)
	}
	f, err := os.CreateTemp(dir, VolumeStateFile+".*.tmp")
	if err != nil {
		return fmt.Errorf("volume runtime: write state: %w", err)
	}
	tmp := f.Name()
	werr := f.Chmod(0o600)
	if werr == nil {
		_, werr = f.Write(data)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, r.statePath)
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("volume runtime: write state %s: %w", r.statePath, werr)
	}
	return nil
}

// removeAndReleaseAfter handles a launch the inner runtime failed. A runtime
// can fail after it started the container (a post-launch image check, for
// one) and still return the container's id; that container may yet open its
// volumes, so it is removed on an independent cleanup context before the
// volumes are released. If the removal fails the volumes stay attached and
// tracked under the container's id and name, so a later Remove or
// ReleaseContainer releases them, and the error joins both failures. With no
// id the volumes are released at once.
func (r *VolumeRuntime) removeAndReleaseAfter(ctx context.Context, cause error, id, name string, vols []AttachedVolume) error {
	if id != "" {
		cctx, cancel := cleanupContext(ctx)
		rerr := r.ContainerRuntime.Remove(cctx, id)
		cancel()
		if rerr != nil {
			r.track(vols, id, name)
			return errors.Join(cause, fmt.Errorf("remove partly started container %s: %w", id, rerr))
		}
	}
	return r.releaseAfter(ctx, cause, vols)
}

// releaseAfter rolls a failed start back on a context of its own, since the
// start may have failed because its context was cancelled.
func (r *VolumeRuntime) releaseAfter(ctx context.Context, cause error, vols []AttachedVolume) error {
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	held, err := r.attacher.release(cctx, vols)
	werr := r.settle(vols, held, true)
	if err != nil {
		cause = errors.Join(cause, fmt.Errorf("release volumes after failed start: %w", err))
	}
	if werr != nil {
		cause = errors.Join(cause, werr)
	}
	return cause
}

// retryPending retries the volumes an earlier rollback could not release. Its
// errors are dropped: the launch that left them already returned that error.
func (r *VolumeRuntime) retryPending(ctx context.Context) {
	_ = r.RetryPendingReleases(ctx)
}

// RetryPendingReleases retries the volumes a failed rollback or a failed
// release of a removed container left held, and returns what still fails.
func (r *VolumeRuntime) RetryPendingReleases(ctx context.Context) error {
	r.mu.Lock()
	vols := r.pending
	r.pending = nil
	r.mu.Unlock()
	if len(vols) == 0 {
		return nil
	}
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	held, err := r.attacher.release(cctx, vols)
	werr := r.settle(vols, held, true)
	return errors.Join(err, werr)
}

// ReconcileVolumes lists owner's containers through lister and releases the
// volumes of every launch at least reconcileGrace old whose container the
// listing no longer shows. An interactive container runs with --rm, so one
// that exits between two reaper passes is gone before the reaper lists it
// and nothing else would release its volumes. It reconciles only when the
// runtime checks the owner label and owner is that label, since only then
// does the listing show every container it launched; otherwise it only
// lists. A release that fails moves to pending, for RetryPendingReleases.
// The listing and its error are returned as lister gave them.
func (r *VolumeRuntime) ReconcileVolumes(ctx context.Context, owner string, lister OwnedContainerLister) ([]OwnedContainer, error) {
	if r.owner == "" || strings.TrimSpace(owner) != r.owner {
		return lister.ListOwned(ctx, owner)
	}
	cutoff := time.Now().Add(-r.reconcileGrace)
	var due []*volumeRecord
	r.mu.Lock()
	for _, rec := range r.attached {
		if !rec.tracked.After(cutoff) && !slices.Contains(due, rec) {
			due = append(due, rec)
		}
	}
	r.mu.Unlock()
	cs, err := lister.ListOwned(ctx, owner)
	if err != nil {
		return cs, err
	}
	cctx, cancel := cleanupContext(ctx)
	defer cancel()
	for _, rec := range due {
		if !listsRecord(cs, rec) {
			_ = r.releaseRecord(cctx, rec, true)
		}
	}
	return cs, nil
}

// listsRecord reports whether any listed container is rec's: by full ID,
// by name, or by a short ID (12 or more characters) the full ID starts with.
func listsRecord(cs []OwnedContainer, rec *volumeRecord) bool {
	for _, c := range cs {
		for _, k := range rec.keys {
			if k == c.ID || k == c.Name || (len(k) >= 12 && strings.HasPrefix(c.ID, k)) {
				return true
			}
		}
	}
	return false
}

// track files the container's record under each of its non-empty keys.
func (r *VolumeRuntime) track(vols []AttachedVolume, keys ...string) {
	var uniq []string
	for _, k := range keys {
		if k != "" && !slices.Contains(uniq, k) {
			uniq = append(uniq, k)
		}
	}
	rec := &volumeRecord{keys: uniq, vols: vols, tracked: time.Now()}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range uniq {
		r.attached[k] = rec
	}
}

// release releases what is still held for the container. When the container
// is still there, what fails to release stays on its record for the next Stop
// or Remove. When it is gone (removed, or not found), nothing would ever tear
// it down again, so what fails moves to pending, which each reaper pass and
// each volume launch retry. The record goes once nothing is left on it.
func (r *VolumeRuntime) release(ctx context.Context, id string, gone bool) error {
	r.mu.Lock()
	rec := r.attached[id]
	r.mu.Unlock()
	if rec == nil {
		return nil
	}
	return r.releaseRecord(ctx, rec, gone)
}

// releaseRecord releases what is still held on rec; see release.
func (r *VolumeRuntime) releaseRecord(ctx context.Context, rec *volumeRecord, gone bool) error {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.vols) == 0 {
		return nil // a concurrent teardown finished it
	}
	vols := rec.vols
	remaining, err := r.attacher.release(ctx, vols)
	pend := gone && len(remaining) > 0
	werr := r.settle(vols, remaining, pend)
	rec.vols = remaining
	if pend {
		rec.vols = nil
	}
	if len(rec.vols) == 0 {
		r.mu.Lock()
		for _, k := range rec.keys {
			if r.attached[k] == rec {
				delete(r.attached, k)
			}
		}
		r.mu.Unlock()
	}
	if werr != nil {
		return errors.Join(err, werr)
	}
	return err
}
