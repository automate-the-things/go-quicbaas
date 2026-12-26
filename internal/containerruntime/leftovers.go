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

package containerruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// containerRecordFile names the record each container's bundle keeps of the
// container. The Runtime tracks containers in memory; the record is how a
// later process of the runtime finds what an earlier one left behind.
const containerRecordFile = "container.json"

// LeftoverContainer is a container an earlier process of this runtime created
// under the same root and never removed: the agent crashed or was killed
// while a job ran. Its init may still be running.
type LeftoverContainer struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Image     string            `json:"image"`
	CreatedAt time.Time         `json:"created_at"`
	Labels    map[string]string `json:"labels,omitempty"`

	// Unit is the container's unit state file: the init it started, nil
	// for a container never started or whose start recorded none. It is
	// a file of its own beside the record, not part of the record.
	Unit *unitState `json:"-"`

	// unitErr is why the container's unit state file was refused: it is
	// corrupt, foreign or unreadable. Unit is nil then, so the container
	// is never adopted, but it is still listed for its clean-up.
	unitErr error
}

// bundlesDir is the directory holding one bundle per container.
func (r *Runtime) bundlesDir() string {
	return filepath.Join(r.config.RunRoot, "bundles")
}

// writeContainerRecord records a container in its bundle, atomically and
// durably: ListLeftovers fails for every container when one record does not
// parse, so a crash during the write must leave no record or a whole one. A
// record whose directory sync fails is removed, since its create fails.
func writeContainerRecord(bundleDir string, record LeftoverContainer) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := replaceBundleFile(bundleDir, containerRecordFile, data); err != nil {
		return err
	}
	if err := syncUnitStateDir(bundleDir); err != nil {
		return errors.Join(err, os.Remove(filepath.Join(bundleDir, containerRecordFile)))
	}
	return nil
}

// ListLeftovers enumerates the containers an earlier process of this runtime
// left under its root, oldest first, each with its unit state file when its
// start wrote one. A unit state file that is corrupt, foreign or unreadable
// leaves its container listed without one. A bundle without a record is one whose
// create never finished; nothing of it runs and nothing can claim it, so it
// is skipped. A bundle directory or record that cannot be read is an error:
// a sweep that skipped it would report itself exact when it is not.
func (r *Runtime) ListLeftovers() ([]LeftoverContainer, error) {
	entries, err := os.ReadDir(r.bundlesDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, &RuntimeError{Operation: "list leftover containers", Err: err}
	}

	var leftovers []LeftoverContainer
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if _, ok := r.containers.Load(id); ok {
			continue
		}
		record, err := readContainerRecord(filepath.Join(r.bundlesDir(), id), id)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, &RuntimeError{Operation: "list leftover containers", Err: err}
		}
		// A unit state file that cannot be used costs the container its
		// adoption, not its clean-up: it stays listed, with the error.
		unit, err := readUnitState(filepath.Join(r.bundlesDir(), id), id)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			record.unitErr = err
		default:
			record.Unit = unit
		}
		leftovers = append(leftovers, record)
	}
	slices.SortFunc(leftovers, func(a, b LeftoverContainer) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return leftovers, nil
}

// ReclaimLeftover kills and removes a container an earlier process left:
// its engine state, its root filesystem and its bundle. Each step finds
// nothing left when an earlier reclaim already did it, so a reclaim that
// failed part way can be retried.
func (r *Runtime) ReclaimLeftover(id string) error {
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id {
		return NewContainerError(id, "reclaim", ErrContainerNotFound)
	}
	r.leftoverMu.Lock()
	defer r.leftoverMu.Unlock()
	if _, ok := r.containers.Load(id); ok {
		return NewContainerError(id, "reclaim", errors.New("the container belongs to this process"))
	}

	r.logger.Info("reclaiming a container left by an earlier process", "id", id)
	if err := r.backends.engine.Reclaim(id); err != nil {
		return NewContainerError(id, "reclaim", err)
	}
	if err := r.backends.rootfs.Remove(id); err != nil {
		return NewContainerError(id, "reclaim", err)
	}
	if err := os.RemoveAll(filepath.Join(r.bundlesDir(), id)); err != nil {
		return NewContainerError(id, "reclaim", err)
	}
	return nil
}

// maxBundleConfigSize bounds the bundle's config.json that AdoptLeftover
// reads.
const maxBundleConfigSize = 4 << 20

// AdoptLeftover takes back a running container an earlier process of the
// runtime left: its init, named by the bundle's unit state file, still runs
// and is held by pidfd. The container is registered in this process as
// running, as if this process had started it, and is inspected, stopped,
// waited on and removed as one; its output still goes to the bundle's logs.
// Its init is not this process's child, so its exit code is not known: it
// exits with code -1. What this process does not know of it is left unset:
// its start time, and any setting of its configuration beyond its name,
// image and labels (an auto-remove container is not removed on exit).
//
// A container whose init is gone, whose pid now names another process, or
// whose unit state, record, configuration or engine state is missing or
// unusable is refused with a *UnitAdoptError (ErrUnitGone,
// ErrUnitPidReused, ErrUnitStateUnreadable) and is left as it was, for
// ReclaimLeftover. A container this process already has is refused too.
func (r *Runtime) AdoptLeftover(id string) error {
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id {
		return NewContainerError(id, "adopt", ErrContainerNotFound)
	}
	r.leftoverMu.Lock()
	defer r.leftoverMu.Unlock()
	if _, ok := r.containers.Load(id); ok {
		return NewContainerError(id, "adopt", errors.New("the container belongs to this process"))
	}

	bundleDir := filepath.Join(r.bundlesDir(), id)
	record, err := readContainerRecord(bundleDir, id)
	if err != nil {
		return newUnitAdoptError(id, ErrUnitStateUnreadable, err)
	}
	if _, ok := r.containers.Load(record.Name); ok {
		return NewContainerError(id, "adopt", fmt.Errorf("name %q: %w", record.Name, ErrContainerAlreadyExists))
	}
	unit, err := readUnitState(bundleDir, id)
	if err != nil {
		return newUnitAdoptError(id, ErrUnitStateUnreadable, err)
	}
	oci, err := readBundleConfig(bundleDir)
	if err != nil {
		return newUnitAdoptError(id, ErrUnitStateUnreadable, err)
	}

	process, err := r.backends.engine.Adopt(id, unit.InitPID, unit.InitStartTime)
	if err != nil {
		r.logger.Warn("not adopting a container left by an earlier process", "id", id, "error", err)
		return newUnitAdoptError(id, ErrUnitStateUnreadable, err)
	}

	state := &containerState{
		ID:        id,
		Name:      record.Name,
		Image:     record.Image,
		BundleDir: bundleDir,
		PID:       unit.InitPID,
		State:     ContainerStateRunning,
		CreatedAt: record.CreatedAt,
		Config:    &ContainerConfig{Name: record.Name, Image: record.Image, Labels: record.Labels},
		init: processSpec{
			Args: oci.Process.Args,
			Env:  oci.Process.Env,
			Cwd:  oci.Process.Cwd,
			User: oci.Process.User,
		},
		process: process,
		exited:  make(chan struct{}),
	}
	r.containers.Store(id, state)
	r.containers.Store(record.Name, state)
	go r.awaitExit(state, process, nil)

	r.logger.Info("adopted a container left by an earlier process", "id", id, "name", record.Name, "pid", unit.InitPID)
	return nil
}

// readContainerRecord reads the container record in a bundle, which must
// name the bundle's container. Like the unit state file it is read only as a
// regular file in the bundle: a FIFO never blocks the sweep, and a symbolic
// link is not followed. A missing record is fs.ErrNotExist, and anything but
// a regular file errNotRegularFile.
func readContainerRecord(bundleDir, id string) (LeftoverContainer, error) {
	var record LeftoverContainer
	file, err := openBundleFileForRead(filepath.Join(bundleDir, containerRecordFile))
	if err != nil {
		return record, err
	}
	data, err := io.ReadAll(file)
	if err = errors.Join(err, file.Close()); err != nil {
		return record, fmt.Errorf("bundle %s: read %s: %w", id, containerRecordFile, err)
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return record, fmt.Errorf("bundle %s: %w", id, err)
	}
	if record.ID != id {
		return record, fmt.Errorf("bundle %s records container %q", id, record.ID)
	}
	return record, nil
}

// readBundleConfig reads the OCI configuration in a bundle, which must have
// a process. Like the unit state file it is read only as a regular file in
// the bundle, never through a symbolic link.
func readBundleConfig(bundleDir string) (*ociConfig, error) {
	path := filepath.Join(bundleDir, "config.json")
	file, err := openBundleFileForRead(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBundleConfigSize+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) > maxBundleConfigSize {
		return nil, fmt.Errorf("read %s: larger than %d bytes", path, maxBundleConfigSize)
	}
	var oci ociConfig
	if err := json.Unmarshal(data, &oci); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if oci.Process == nil {
		return nil, fmt.Errorf("parse %s: no process", path)
	}
	return &oci, nil
}
