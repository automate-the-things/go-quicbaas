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

package sdlc

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// =============================================================================
// The weekly security scan
// =============================================================================
//
// THE SCAN IS WORK, AND THE FACTORY ALREADY DOES WORK. Once per ISO week a
// project that opts in gets one issue on its own repository: the week's scan,
// naming the scanners to run and what to do with each finding. From there it
// is an issue like any other — triaged, worked in the project's worker
// container (which has the toolchain, the network policy and the credentials
// the project allows), reviewed and merged — so a scan's fixes arrive as a
// reviewed pull request and its findings on the issue, with nothing run on
// the daemon host and no scanner the engine has to carry.
//
// ONCE PER WEEK, DECIDED BY THE FORGE. The sweep runs often (hourly by
// default) and files only when the repository holds no issue with the week's
// title updated since the week began, so a restart, a second node or a missed
// pass neither skips a week nor files it twice in the ordinary case. A week
// already filed is remembered in memory as well, so the rest of the week
// costs no forge listing. A listing that fails files nothing: CreateIssue is
// sent once and never retried, and filing blind is how a week is filed twice.

// DefaultSecurityScanSweepInterval is how often the scan pass runs. The pass
// files at most once per project per week; the interval bounds how late in
// the week the first filing comes.
const DefaultSecurityScanSweepInterval = time.Hour

// securityScanTitlePrefix opens every weekly scan issue's title.
const securityScanTitlePrefix = "Weekly security scan, "

// SecurityScanPolicy is whether a project's repository is scanned weekly.
type SecurityScanPolicy struct {
	// Weekly files the week's security scan issue on the project's
	// repository once per ISO week (UTC).
	Weekly bool `json:"weekly,omitempty"`

	// Labels are put on the scan issue, each a label the repository already
	// defines. Naming the binding's trigger label hands the scan straight to
	// a worker; without it the issue waits for triage like any other.
	Labels []string `json:"labels,omitempty"`
}

// Validate refuses labels for a scan that never runs, and a label that is
// empty or listed twice.
func (p SecurityScanPolicy) Validate() error {
	if !p.Weekly && len(p.Labels) > 0 {
		return &InvalidInputError{
			Field:   "security_scan.labels",
			Message: "labels a scan that is off; set security_scan.weekly or drop the labels",
		}
	}
	seen := make(map[string]bool, len(p.Labels))
	for i, label := range p.Labels {
		field := "security_scan.labels[" + strconv.Itoa(i) + "]"
		key := strings.ToLower(strings.TrimSpace(label))
		switch {
		case key == "":
			return &InvalidInputError{Field: field, Message: "must name a label"}
		case seen[key]:
			return &InvalidInputError{Field: field, Message: strconv.Quote(label) + " is listed twice"}
		}
		seen[key] = true
	}
	return nil
}

// SecurityScanWeek names the ISO week t falls in, in UTC, and the instant
// that week began (Monday 00:00 UTC).
func SecurityScanWeek(t time.Time) (name string, start time.Time) {
	t = t.UTC()
	year, week := t.ISOWeek()
	daysSinceMonday := (int(t.Weekday()) + 6) % 7
	start = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -daysSinceMonday)
	return fmt.Sprintf("%04d-W%02d", year, week), start
}

// SecurityScanIssue is the issue a project's weekly scan files for the week
// named.
func SecurityScanIssue(repo RepoRef, week string, policy SecurityScanPolicy) IssueSpec {
	labels := make([]string, 0, len(policy.Labels))
	for _, label := range policy.Labels {
		labels = append(labels, strings.TrimSpace(label))
	}
	body := "The weekly security scan of " + repo.String() + " for " + week + ", filed by go-quicbaas.\n\n" +
		"Scan the default branch with every scanner below that applies to this repository:\n\n" +
		"- Known vulnerabilities in dependencies: `govulncheck ./...` for Go modules; `npm audit`, `pip-audit` or `cargo audit` where the repository uses them.\n" +
		"- Static analysis for security defects: `gosec ./...` for Go, the language's own equivalent elsewhere.\n" +
		"- Committed secrets: `gitleaks detect` over the default branch's history.\n\n" +
		"Fix each finding this change can fix: upgrade the dependency, correct the code, or remove the secret and name it for rotation (never paste its value). " +
		"A finding that cannot be fixed here is listed with the reason.\n\n" +
		"## Acceptance\n\n" +
		"- Every applicable scanner above was run, and each is listed with its result.\n" +
		"- Each finding is fixed, or listed with the reason it is not fixed here.\n" +
		"- A clean scan says so here, with the scanners run.\n"
	return IssueSpec{Title: securityScanTitlePrefix + week, Body: body, Labels: labels}
}

// SecurityScanSweeperConfig wires the sweeper.
type SecurityScanSweeperConfig struct {
	// Bindings lists the projects and their scan policy.
	Bindings BindingReader

	// Forges builds a project's forge adapter.
	Forges ForgeResolver

	// Now is the clock that names the week; nil takes time.Now.
	Now func() time.Time
}

// SecurityScanSweeper files each opted-in project's weekly scan issue.
type SecurityScanSweeper struct {
	bindings BindingReader
	forges   ForgeResolver
	now      func() time.Time

	// filed maps tenant/project to the last week this sweeper saw filed for
	// it. Only the sweep goroutine touches it, and there is exactly one.
	filed map[string]string

	// failures are what the sweeps deferred, drained by SweepFailures.
	failures []error
}

// NewSecurityScanSweeper builds the sweeper; Bindings and Forges are required.
func NewSecurityScanSweeper(cfg SecurityScanSweeperConfig) (*SecurityScanSweeper, error) {
	switch {
	case cfg.Bindings == nil:
		return nil, &InvalidInputError{Field: "bindings", Message: "only a bound project has a repository to scan"}
	case cfg.Forges == nil:
		return nil, &InvalidInputError{Field: "forges", Message: "the scan is filed through the binding's forge adapter"}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &SecurityScanSweeper{bindings: cfg.Bindings, forges: cfg.Forges, now: now, filed: map[string]string{}}, nil
}

// Sweep files the week's scan for every opted-in project of every tenant that
// has none yet, and reports how many it filed. Only failing to enumerate the
// tenants stops it; a tenant or project that fails costs that one a pass.
func (s *SecurityScanSweeper) Sweep(ctx context.Context, tenants orchestration.TenantLister) (int, error) {
	if tenants == nil {
		return 0, &InvalidInputError{Field: "tenants", Message: "a sweep that enumerates no tenant visits nothing while claiming a clean pass"}
	}
	tenantIDs, err := tenants.ListTenantIDs(ctx)
	if err != nil {
		return 0, backendError("ListTenantIDs", err)
	}
	week, start := SecurityScanWeek(s.now())
	filed := 0
	for _, tenantID := range tenantIDs {
		if err := ctx.Err(); err != nil {
			return filed, err
		}
		tenantCtx := orchestration.ContextWithTenant(ctx, tenantID)
		bindings, err := s.bindings.ListBindings(tenantCtx, tenantID)
		if err != nil {
			s.failures = append(s.failures, err)
			continue
		}
		for _, binding := range bindings {
			if binding == nil || !binding.SecurityScan.Weekly {
				continue
			}
			if err := ctx.Err(); err != nil {
				return filed, err
			}
			did, err := s.scanProject(tenantCtx, tenantID, binding, week, start)
			if err != nil {
				s.failures = append(s.failures, fmt.Errorf("security scan of project %s: %w", binding.ProjectID, err))
				continue
			}
			if did {
				filed++
			}
		}
	}
	return filed, nil
}

// SweepFailures returns and clears what the last sweeps deferred.
func (s *SecurityScanSweeper) SweepFailures() []error {
	failures := s.failures
	s.failures = nil
	return failures
}

// scanProject files the week's scan for one project unless it is filed.
func (s *SecurityScanSweeper) scanProject(ctx context.Context, tenantID string, binding *ProjectBinding, week string, start time.Time) (bool, error) {
	key := tenantID + "/" + binding.ProjectID
	if s.filed[key] == week {
		return false, nil
	}
	forge, err := s.forges.ForgeFor(ctx, tenantID, binding.Forge)
	if err != nil {
		return false, err
	}
	if forge == nil {
		return false, &InvalidInputError{Field: "forge", Message: "the binding's forge has no adapter"}
	}
	repo := binding.Repo()
	spec := SecurityScanIssue(repo, week, binding.SecurityScan)
	existing, err := forge.ListIssues(ctx, repo, IssueFilter{State: "all", Since: start})
	if err != nil {
		return false, backendError("ListIssues", err)
	}
	for _, issue := range existing {
		if strings.TrimSpace(issue.Title) == spec.Title {
			s.filed[key] = week
			return false, nil
		}
	}
	if _, err := forge.CreateIssue(ctx, repo, spec); err != nil {
		return false, err
	}
	s.filed[key] = week
	return true, nil
}
