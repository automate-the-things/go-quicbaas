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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// unitStateFile names the file each running container's bundle keeps of its
// init process, beside the container record. A later process of the agent
// reads it to tell the container's init from a process that reused its pid.
const unitStateFile = "unit.json"

// unitStateKind and unitStateVersion mark a unit state file as one this
// runtime wrote, in the format it reads.
const (
	unitStateKind    = "quicbaas-unit-state"
	unitStateVersion = 1
)

// errUnitStateInvalid is returned for a unit state file that is not one this
// runtime wrote for the container whose bundle holds it.
var errUnitStateInvalid = errors.New("invalid unit state")

// errNotRegularFile is returned for a file in a bundle that is a symbolic
// link, a FIFO, a device or a directory: the runtime only ever writes
// regular files there, and following or opening anything else could read
// outside the bundle or block.
var errNotRegularFile = errors.New("not a regular file")

// maxUnitStateSize bounds a unit state file read: the runtime writes a few
// hundred bytes.
const maxUnitStateSize = 64 << 10

// openBundleFile opens path, a file in a bundle, with flag. It never follows
// a symbolic link, never blocks on a FIFO or device and keeps only a regular
// file: anything else is refused with errNotRegularFile.
func openBundleFile(path string, flag int, perm fs.FileMode) (*os.File, error) {
	file, err := openNoFollow(path, flag, perm)
	if err != nil {
		return nil, err
	}
	return keepRegularFile(path, file)
}

// openBundleFileForRead opens path, a file in a bundle, for reading. Unlike
// openBundleFile it inspects the entry before it opens it, through
// openRegularNoFollow, so a device node's driver is never asked to open it;
// the open file is then checked again as openBundleFile checks it.
func openBundleFileForRead(path string) (*os.File, error) {
	file, err := openRegularNoFollow(path)
	if err != nil {
		return nil, err
	}
	return keepRegularFile(path, file)
}

// keepRegularFile returns file, opened from path, when it is a regular file,
// and otherwise closes it and refuses it with errNotRegularFile.
func keepRegularFile(path string, file *os.File) (*os.File, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Join(fmt.Errorf("%s: %w: mode %s", path, errNotRegularFile, info.Mode().Type()), file.Close())
	}
	return file, nil
}

// readUnitStateFile reads the unit state file at path through
// openBundleFileForRead, refusing one larger than maxUnitStateSize.
func readUnitStateFile(path string) ([]byte, error) {
	file, err := openBundleFileForRead(path)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxUnitStateSize+1))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if len(data) > maxUnitStateSize {
		return nil, fmt.Errorf("%w: %s: larger than %d bytes", errUnitStateInvalid, path, maxUnitStateSize)
	}
	return data, nil
}

// unitState is what a later process of the agent needs to take a running
// container back under supervision: which process is its init, the cgroup
// holding its workload and the files its output goes to.
type unitState struct {
	Kind    string `json:"kind"`
	Version int    `json:"version"`

	// ContainerID is the container the bundle holding the file belongs to.
	ContainerID string `json:"container_id"`

	// InitPID is the init process's pid in the host PID namespace.
	InitPID int `json:"init_pid"`

	// InitStartTime is the init process's start time, in clock ticks since
	// boot (field 22 of /proc/<pid>/stat). A process that reused the pid
	// has another.
	InitStartTime uint64 `json:"init_start_time"`

	// CgroupPath is the init process's cgroup v2 directory.
	CgroupPath string `json:"cgroup_path"`

	// StdoutLog and StderrLog are the files in the bundle the init's
	// output is appended to. Each is recorded on its own: it is empty when
	// that stream goes elsewhere, as an attached start's stdout goes to
	// the caller while its stderr stays on the bundle's log.
	StdoutLog string `json:"stdout_log"`
	StderrLog string `json:"stderr_log"`
}

// newUnitState records the running init process pid of container id, whose
// bundle is bundleDir. It reads the process's start time and cgroup from
// the proc filesystem. It records the path of each of the bundle's logs
// that the init's stream still writes to: stdoutToLog and stderrToLog.
func newUnitState(id, bundleDir string, pid int, stdoutToLog, stderrToLog bool) (*unitState, error) {
	startTime, err := procStartTime(pid)
	if err != nil {
		return nil, err
	}
	cgroup, err := cgroupDirForPID(pid)
	if err != nil {
		return nil, err
	}
	if !cgroupInHierarchy(cgroup) {
		return nil, fmt.Errorf("init %d: cgroup %q is not below %s", pid, cgroup, cgroupRoot)
	}
	state := &unitState{
		Kind:          unitStateKind,
		Version:       unitStateVersion,
		ContainerID:   id,
		InitPID:       pid,
		InitStartTime: startTime,
		CgroupPath:    cgroup,
	}
	if stdoutToLog {
		state.StdoutLog = filepath.Join(bundleDir, stdoutLogName)
	}
	if stderrToLog {
		state.StderrLog = filepath.Join(bundleDir, stderrLogName)
	}
	return state, nil
}

// procStartTime returns a process's start time in clock ticks since boot.
func procStartTime(pid int) (uint64, error) {
	path := filepath.Join(procRoot, strconv.Itoa(pid), "stat")
	data, err := os.ReadFile(path) // #nosec G304 -- path is under the proc filesystem.
	if err != nil {
		return 0, &WrappedError{Msg: "read " + path, Err: err}
	}
	// The command name, field 2, is in parentheses and may hold spaces and
	// parentheses itself: the fields after it start after the last ')'.
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return 0, fmt.Errorf("parse %s: no command name", path)
	}
	// Fields after the name start at field 3 (state); start time is 22.
	fields := strings.Fields(string(data[end+1:]))
	const startTimeIndex = 22 - 3
	if len(fields) <= startTimeIndex {
		return 0, fmt.Errorf("parse %s: %d fields after the command name", path, len(fields))
	}
	startTime, err := strconv.ParseUint(fields[startTimeIndex], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: start time: %w", path, err)
	}
	return startTime, nil
}

// writeUnitState writes state into bundleDir atomically: a reader finds the
// previous file or the whole new one, never a part.
func writeUnitState(bundleDir string, state *unitState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := replaceBundleFile(bundleDir, unitStateFile, data); err != nil {
		return err
	}
	if err := syncUnitStateDir(bundleDir); err != nil {
		return errors.Join(err, withdrawUnitState(filepath.Join(bundleDir, unitStateFile)))
	}
	return nil
}

// replaceBundleFile writes data to the file name in bundleDir atomically: a
// reader finds the previous file or the whole new one, never a part. The
// caller syncs the directory, which makes the replacement durable.
func replaceBundleFile(bundleDir, name string, data []byte) error {
	tmp, err := os.CreateTemp(bundleDir, "."+name+".*")
	if err != nil {
		return err
	}
	discard := func(cause error) error {
		return errors.Join(cause, tmp.Close(), os.Remove(tmp.Name()))
	}
	if _, err := tmp.Write(data); err != nil {
		return discard(err)
	}
	if err := tmp.Sync(); err != nil {
		return discard(err)
	}
	if err := tmp.Close(); err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	if err := os.Rename(tmp.Name(), filepath.Join(bundleDir, name)); err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
}

// withdrawUnitState takes back a unit state file whose write failed after
// it was published, so no later process adopts by it. When it cannot be
// removed it is emptied, which readUnitState refuses.
func withdrawUnitState(path string) error {
	err := os.Remove(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if truncErr := os.Truncate(path, 0); truncErr != nil {
		return fmt.Errorf("unit state %s left in place: remove: %w; empty: %w", path, err, truncErr)
	}
	return fmt.Errorf("unit state %s emptied, not removed: %w", path, err)
}

// syncUnitStateDir makes a rename in the bundle directory durable, that of
// the unit state file and that of the container record. Tests replace it to
// fail the step after the rename.
var syncUnitStateDir = func(bundleDir string) error {
	dir, err := os.Open(bundleDir) // #nosec G304 -- the runtime's own bundle directory.
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// readUnitState reads the unit state file of container id from bundleDir.
// A missing file is returned as is (fs.ErrNotExist). A file that does not
// parse, or that is not one this runtime wrote for this container in this
// bundle, is refused with errUnitStateInvalid: adopting by it could
// supervise a foreign process. So is a unit state that is not a regular
// file: it is opened without following a symbolic link or blocking on a
// FIFO, so a planted one never holds up the sweep that lists leftovers.
func readUnitState(bundleDir, id string) (*unitState, error) {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: bundle %s: %s", errUnitStateInvalid, filepath.Base(bundleDir), fmt.Sprintf(format, args...))
	}
	data, err := readUnitStateFile(filepath.Join(bundleDir, unitStateFile))
	if errors.Is(err, errNotRegularFile) {
		return nil, fmt.Errorf("%w: bundle %s: %w", errUnitStateInvalid, filepath.Base(bundleDir), err)
	}
	if err != nil {
		return nil, err
	}

	var state unitState
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return nil, invalid("%v", err)
	}
	// Only the end of the file may follow the state: More would also
	// accept a stray closing brace or bracket.
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, invalid("data after the state")
	}
	switch {
	case state.Kind != unitStateKind:
		return nil, invalid("kind %q", state.Kind)
	case state.Version != unitStateVersion:
		return nil, invalid("version %d", state.Version)
	case state.ContainerID != id:
		return nil, invalid("records container %q", state.ContainerID)
	case state.InitPID <= 0:
		return nil, invalid("init pid %d", state.InitPID)
	case state.InitStartTime == 0:
		return nil, invalid("no init start time")
	case !cgroupInHierarchy(state.CgroupPath):
		return nil, invalid("cgroup path %q outside %s", state.CgroupPath, cgroupRoot)
	// Each stream's log is validated on its own: empty when the stream
	// goes elsewhere, else the bundle's log for it.
	case state.StdoutLog != "" && state.StdoutLog != filepath.Join(bundleDir, stdoutLogName):
		return nil, invalid("stdout log %q", state.StdoutLog)
	case state.StderrLog != "" && state.StderrLog != filepath.Join(bundleDir, stderrLogName):
		return nil, invalid("stderr log %q", state.StderrLog)
	}
	for _, log := range []string{state.StdoutLog, state.StderrLog} {
		if log == "" {
			continue
		}
		if err := checkBundleLog(log); err != nil {
			return nil, fmt.Errorf("%w: bundle %s: %w", errUnitStateInvalid, filepath.Base(bundleDir), err)
		}
	}
	return &state, nil
}

// cgroupInHierarchy reports whether path is a cgroup directory inside the
// runtime's cgroup v2 hierarchy, below its root: a clean absolute path that
// does not leave cgroupRoot. The root itself holds every process on the
// host, so no container's init is supervised by it.
func cgroupInHierarchy(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	rel, err := filepath.Rel(cgroupRoot, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// checkBundleLog refuses a log path in a bundle that is not a regular file
// there: a symbolic link would take the log outside the bundle. A log that
// is missing confines nothing away and is accepted; openContainerLog
// creates it again, without following a link.
func checkBundleLog(path string) error {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s: %w: mode %s", path, errNotRegularFile, info.Mode().Type())
	}
	return nil
}
