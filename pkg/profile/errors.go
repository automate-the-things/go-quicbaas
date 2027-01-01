// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package profile

import (
	"fmt"
	"strings"
)

// ProfileNotComposedError refuses the start of a node that finds the records
// of engine profiles it was not composed with. Serving without them would
// treat a project such a profile uses as free.
type ProfileNotComposedError struct {
	Profiles []string
}

func (e *ProfileNotComposedError) Error() string {
	return fmt.Sprintf("engine profile: this store records %s, which this server was not composed with", strings.Join(e.Profiles, ", "))
}

// NameRequiredError refuses an engine profile with no name.
type NameRequiredError struct{}

func (e *NameRequiredError) Error() string { return "engine profile: a name is required" }

// RegistrationError reports which of a profile's registrations an engine
// registry refused.
type RegistrationError struct {
	Profile   string
	Component string
	Cause     error
}

func (e *RegistrationError) Error() string {
	return fmt.Sprintf("engine profile %q: %s: %v", e.Profile, e.Component, e.Cause)
}

func (e *RegistrationError) Unwrap() error { return e.Cause }

// RecordError reports a failed read or write of the profile records.
type RecordError struct {
	Op      string
	Profile string
	Cause   error
}

func (e *RecordError) Error() string {
	if e.Profile == "" {
		return fmt.Sprintf("engine profile records: %s: %v", e.Op, e.Cause)
	}
	return fmt.Sprintf("engine profile records: %s %q: %v", e.Op, e.Profile, e.Cause)
}

func (e *RecordError) Unwrap() error { return e.Cause }

// RecordCollisionError reports that a profile's record slot is held by a
// profile whose name hashes to the same entity ID.
type RecordCollisionError struct {
	Profile string
	HeldBy  string
}

func (e *RecordCollisionError) Error() string {
	return fmt.Sprintf("engine profile records: %q collides with recorded profile %q", e.Profile, e.HeldBy)
}

// UnreadableRecordsError reports records the store counts but did not return,
// so the set of recorded profiles is not known.
type UnreadableRecordsError struct {
	Read  int
	Total int
}

func (e *UnreadableRecordsError) Error() string {
	return fmt.Sprintf("engine profile records: read %d of %d", e.Read, e.Total)
}

// NilProfileError refuses a nil engine profile. Index is its place among the
// composed profiles.
type NilProfileError struct {
	Index int
}

func (e *NilProfileError) Error() string {
	return fmt.Sprintf("engine profile: the profile at index %d is nil", e.Index)
}

// DuplicateProfileError refuses two engine profiles of one name.
type DuplicateProfileError struct {
	Profile string
}

func (e *DuplicateProfileError) Error() string {
	return fmt.Sprintf("engine profile %q is composed twice", e.Profile)
}

// InUseCheckerConflictError refuses a second project-in-use checker: a project
// delete is fenced in one checker's records.
type InUseCheckerConflictError struct {
	Owners []string
}

func (e *InUseCheckerConflictError) Error() string {
	return fmt.Sprintf("engine profile: %s each bring a project-in-use checker; a server serves one", strings.Join(e.Owners, ", "))
}

// HostUnavailableError reports an engine service this node does not have.
type HostUnavailableError struct {
	Component string
}

func (e *HostUnavailableError) Error() string {
	return fmt.Sprintf("engine profile host: this node has no %s", e.Component)
}

// StartError reports the part of an engine profile's composition that failed.
type StartError struct {
	Profile   string
	Component string
	Cause     error
}

func (e *StartError) Error() string {
	return fmt.Sprintf("engine profile %q: %s: %v", e.Profile, e.Component, e.Cause)
}

func (e *StartError) Unwrap() error { return e.Cause }
