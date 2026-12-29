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

package container

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// ErrVolumeClaim is returned when a VolumeClaim is malformed.
var ErrVolumeClaim = errors.New("volume: invalid claim")

// volumeNamePattern bounds a claim's name. The name becomes the volume's name
// in the backend (an LVM logical volume, a DRBD resource) and a directory
// under the staging root, so it is kept to a portable, path-safe set.
var volumeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)

// VolumeClaim is a workload's request for one block volume.
//
// A claim with FSType is mounted on the host and reaches the container as a
// bind mount at Target. A claim without FSType is a raw block device: the
// attacher reports its device path, and a broker-class launch passes it
// through as a device at Target (or at the host's device path).
type VolumeClaim struct {
	// Name identifies the volume. The attacher looks the volume up under this
	// name and provisions it when it does not exist, so a relaunch reattaches
	// the same volume.
	Name string `json:"name"`

	// SizeBytes is the usable capacity. A volume found smaller than this is
	// grown to it; one found larger is left as it is.
	SizeBytes int64 `json:"size_bytes"`

	// FSType is the filesystem the volume is created with ("ext4", "xfs").
	// Empty means a raw block device.
	FSType string `json:"fs_type,omitempty"`

	// Target is the absolute path inside the container: the mount point with
	// FSType (required), the device node's path without it (optional).
	Target string `json:"target,omitempty"`

	// ReadOnly mounts the volume read-only.
	ReadOnly bool `json:"readonly,omitempty"`

	// Replicas is passed to the provider; zero means the provider's natural
	// count.
	Replicas int `json:"replicas,omitempty"`

	// Labels are passed to the provider as the volume's labels.
	Labels map[string]string `json:"labels,omitempty"`
}

// Validate reports whether the claim is well-formed. It checks only what the
// orchestration side owns; the provider validates the rest (the filesystem
// type against its allowlist, the name against its backend's rules).
func (c VolumeClaim) Validate() error {
	if !volumeNamePattern.MatchString(c.Name) {
		return fmt.Errorf("%w: name %q must match %s", ErrVolumeClaim, c.Name, volumeNamePattern)
	}
	if c.SizeBytes <= 0 {
		return fmt.Errorf("%w: volume %q: size_bytes must be positive", ErrVolumeClaim, c.Name)
	}
	if c.Replicas < 0 {
		return fmt.Errorf("%w: volume %q: replicas must not be negative", ErrVolumeClaim, c.Name)
	}
	if c.FSType == "" {
		// A raw volume's target is the device node's path in the container
		// (optional: empty keeps the host's device path). It lands in a
		// colon-separated --device value, so a colon is refused.
		if c.Target != "" && (!path.IsAbs(c.Target) || path.Clean(c.Target) != c.Target || c.Target == "/" || strings.Contains(c.Target, ":")) {
			return fmt.Errorf("%w: volume %q: raw target %q must be a clean absolute device path", ErrVolumeClaim, c.Name, c.Target)
		}
		return nil
	}
	if c.Target == "" || !path.IsAbs(c.Target) || path.Clean(c.Target) != c.Target || c.Target == "/" {
		return fmt.Errorf("%w: volume %q: target %q must be a clean absolute path other than /", ErrVolumeClaim, c.Name, c.Target)
	}
	return nil
}
