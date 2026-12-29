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

package execruntime

import (
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// TestListOwned_DescribesEveryOwnedContainer runs the real runtime adapter
// against the fake CLI: one ps by label, one inspect, parsed into identities.
func TestListOwned_DescribesEveryOwnedContainer(t *testing.T) {
	fake := newFakeRuntimeCLI(t)
	const owner = "/var/lib/quicbaas-agent"
	fake.add("aaaa", owner)
	fake.describe("aaaa", "2026-09-24T09:56:49.924465602Z", "ses-a", "job-a", "acme")
	fake.add("bbbb", owner)
	fake.describe("bbbb", "2026-09-24 03:58:52.671196155 +0000 UTC", "", "", "")
	fake.add("cccc", "/someone/else")
	fake.describe("cccc", "2026-09-24T00:00:00Z", "ses-c", "", "")

	got, err := fake.runtime().ListOwned(t.Context(), owner)
	if err != nil {
		t.Fatalf("ListOwned: %v", err)
	}
	sort.Slice(got, func(i, j int) bool { return got[i].ID < got[j].ID })
	if len(got) != 2 || got[0].ID != "aaaa" || got[1].ID != "bbbb" {
		t.Fatalf("ListOwned = %+v, want this owner's two containers", got)
	}
	a := got[0]
	if a.Name != "aaaa" || a.SessionID != "ses-a" || a.JobID != "job-a" || a.TenantID != "acme" {
		t.Errorf("container a = %+v", a)
	}
	if want := time.Date(2026, 9, 24, 9, 56, 49, 924465602, time.UTC); !a.CreatedAt.Equal(want) {
		t.Errorf("docker created = %s, want %s", a.CreatedAt, want)
	}
	if got[1].CreatedAt.IsZero() {
		t.Error("podman's created format did not parse")
	}
}

// TestListOwned_ReportsAnInspectItCouldNotMake is the failure twin.
func TestListOwned_ReportsAnInspectItCouldNotMake(t *testing.T) {
	fake := newFakeRuntimeCLI(t)
	fake.add("aaaa", "/var/lib/quicbaas-agent")
	fake.inspectExit = 1
	fake.write()

	if _, err := fake.runtime().ListOwned(t.Context(), "/var/lib/quicbaas-agent"); !errors.Is(err, container.ErrContainerSweep) {
		t.Fatalf("err = %v, want ErrContainerSweep", err)
	}
	if _, err := fake.runtime().ListOwned(t.Context(), " "); !errors.Is(err, container.ErrContainerSweep) {
		t.Fatalf("an empty owner err = %v, want a refusal", err)
	}
}

// TestParseContainerCreated_UnreadableIsZero: a time the reaper cannot read
// must never look old.
func TestParseContainerCreated_UnreadableIsZero(t *testing.T) {
	if !parseContainerCreated("yesterday-ish").IsZero() {
		t.Fatal("garbage parsed as a time")
	}
	if parseContainerCreated("2026-09-24T00:09:28.809990574Z").IsZero() {
		t.Fatal("RFC 3339 did not parse")
	}
}
