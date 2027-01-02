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
	"errors"
	"fmt"
	"net/http"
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
// ONCE PER WEEK, DECIDED BY ONE SHARED RECORD. The sweep runs often (hourly by
// default) on every node. The project's filing record (see
// store_security_scan.go) says whether the week is filed; a sweeper files only
// after it won the record's claim by compare-and-swap, so of many sweepers one
// files. The record then holds the issue's number, and the week is filed while
// the forge has that issue, open or closed. An issue that only has the week's
// title decides nothing: anybody may open one.
//
// A CREATE WITH NO ANSWER IS NOT SENT AGAIN BLIND. CreateIssue may land while
// its answer, or its sender, is lost. The claim then stays, and the issue's
// body carries the claim's token. Whoever takes the claim over once it is
// stale first looks for that token among the week's issues, records the issue
// that has it, and files only when none does. A listing that fails files
// nothing.

// DefaultSecurityScanSweepInterval is how often the scan pass runs. The pass
// files at most once per project per week; the interval bounds how late in
// the week the first filing comes.
const DefaultSecurityScanSweepInterval = time.Hour

// securityScanCreateTimeout bounds the create. It is well below
// SecurityScanClaimTTL, so a claim is not taken over while its holder's create
// is still on its way.
const securityScanCreateTimeout = 2 * time.Minute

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

// securityScanMarker is the HTML comment that ends the body of an issue filed
// under the claim token names.
func securityScanMarker(token string) string {
	return "<!-- go-quicbaas security scan claim: " + token + " -->"
}

// securityScanRepository names the repository of a filing record: the forge,
// its address and the repository on it.
func securityScanRepository(binding *ProjectBinding) string {
	return string(binding.Forge.Type) + " " + strings.TrimRight(binding.Forge.BaseURL, "/") + " " + binding.Repo().String()
}

// SecurityScanFilings reads and writes the shared filing records. *Store is
// the implementation.
type SecurityScanFilings interface {
	// GetSecurityScanFiling returns the project's record, or nil for none.
	GetSecurityScanFiling(ctx context.Context, tenantID, projectID string) (*SecurityScanFiling, error)

	// SwapSecurityScanFiling writes next only while the store still holds
	// held (nil: no record), and reports whether it did.
	SwapSecurityScanFiling(ctx context.Context, tenantID string, held, next *SecurityScanFiling) (bool, error)
}

// SecurityScanSweeperConfig wires the sweeper.
type SecurityScanSweeperConfig struct {
	// Bindings lists the projects and their scan policy.
	Bindings BindingReader

	// Forges builds a project's forge adapter.
	Forges ForgeResolver

	// Filings holds each project's filing record, shared by every node.
	Filings SecurityScanFilings

	// Now is the clock that names the week and ages a claim; nil takes time.Now.
	Now func() time.Time
}

// SecurityScanSweeper files each opted-in project's weekly scan issue.
type SecurityScanSweeper struct {
	bindings BindingReader
	forges   ForgeResolver
	filings  SecurityScanFilings
	now      func() time.Time

	// seen maps tenant/project to the filed record whose issue this sweeper
	// filed or read on the forge, so the rest of the week costs no forge call.
	// It decides nothing alone: the record is read on every pass. Only the
	// sweep goroutine touches it, and there is exactly one.
	seen map[string]securityScanSeen

	// failures are what the sweeps deferred, drained by SweepFailures.
	failures []error
}

// securityScanSeen names one filed issue.
type securityScanSeen struct {
	repository string
	week       string
	issue      int
}

// NewSecurityScanSweeper builds the sweeper; Bindings, Forges and Filings are
// required.
func NewSecurityScanSweeper(cfg SecurityScanSweeperConfig) (*SecurityScanSweeper, error) {
	switch {
	case cfg.Bindings == nil:
		return nil, &InvalidInputError{Field: "bindings", Message: "only a bound project has a repository to scan"}
	case cfg.Forges == nil:
		return nil, &InvalidInputError{Field: "forges", Message: "the scan is filed through the binding's forge adapter"}
	case cfg.Filings == nil:
		return nil, &InvalidInputError{Field: "filings", Message: "without the shared record every node files its own scan"}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &SecurityScanSweeper{
		bindings: cfg.Bindings, forges: cfg.Forges, filings: cfg.Filings,
		now: now, seen: map[string]securityScanSeen{},
	}, nil
}

// Sweep files the week's scan for every opted-in project that has none yet,
// of the system tenant and of every listed tenant, and reports how many it filed. Only failing to enumerate the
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
	// The listing holds the tenants somebody created, so the system tenant may
	// or may not be in it. It owns projects like any other: it is visited
	// first, and a second mention of a tenant is passed over.
	visited := make(map[string]bool, len(tenantIDs)+1)
	for _, tenantID := range append([]string{orchestration.SystemTenantID}, tenantIDs...) {
		if visited[tenantID] {
			continue
		}
		visited[tenantID] = true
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
			}
			// An issue that was filed counts even when recording it failed.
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

// scanProject files the week's scan for one project unless its record says it
// is filed, or another sweeper holds the claim. It reports whether it filed.
func (s *SecurityScanSweeper) scanProject(ctx context.Context, tenantID string, binding *ProjectBinding, week string, start time.Time) (bool, error) {
	repository := securityScanRepository(binding)
	held, err := s.filings.GetSecurityScanFiling(ctx, tenantID, binding.ProjectID)
	if err != nil {
		return false, err
	}
	current := held != nil && held.Repository == repository
	if current && held.Week > week {
		// This node's clock is still in the week that ended.
		return false, nil
	}
	current = current && held.Week == week
	key := tenantID + "/" + binding.ProjectID
	if current {
		if held.Issue != 0 && s.seen[key] == (securityScanSeen{repository, week, held.Issue}) {
			return false, nil
		}
		if held.Issue == 0 && s.now().Sub(held.ClaimedAt) < SecurityScanClaimTTL {
			return false, nil
		}
	}

	forge, err := s.forges.ForgeFor(ctx, tenantID, binding.Forge)
	if err != nil {
		return false, err
	}
	if forge == nil {
		return false, &InvalidInputError{Field: "forge", Message: "the binding's forge has no adapter"}
	}
	if current {
		var settled bool
		if held.Issue != 0 {
			settled, err = s.issueExists(ctx, forge, binding.Repo(), held.Issue)
			if settled {
				s.seen[key] = securityScanSeen{repository, week, held.Issue}
			}
		} else {
			settled, err = s.adoptIssue(ctx, forge, binding.Repo(), tenantID, held, start)
		}
		if err != nil || settled {
			return false, err
		}
	}
	return s.fileScan(ctx, forge, tenantID, binding, held, week)
}

// issueExists reports whether the forge still has the recorded issue, in any
// state. GitHub answers 410 Gone for a deleted issue, the others 404.
func (s *SecurityScanSweeper) issueExists(ctx context.Context, forge ForgeBackend, repo RepoRef, number int) (bool, error) {
	issue, err := forge.GetIssue(ctx, repo, number)
	var missing *NotFoundError
	var refused *ForgeAPIError
	switch {
	case errors.As(err, &missing),
		errors.As(err, &refused) && refused.Status == http.StatusGone:
		return false, nil
	case err != nil:
		return false, backendError("GetIssue", err)
	case issue == nil:
		return false, &IncompleteResponseError{Op: "GetIssue", Missing: "the issue"}
	}
	return true, nil
}

// adoptIssue looks for the issue a stale claim's holder filed without
// recording it, and records it. It reports whether the claim is settled: the
// issue was found, whether this sweeper or another one recorded it.
func (s *SecurityScanSweeper) adoptIssue(ctx context.Context, forge ForgeBackend, repo RepoRef, tenantID string, stale *SecurityScanFiling, start time.Time) (bool, error) {
	issues, err := forge.ListIssues(ctx, repo, IssueFilter{State: "all", Since: start})
	if err != nil {
		return false, backendError("ListIssues", err)
	}
	marker := securityScanMarker(stale.Token)
	found := 0
	for _, issue := range issues {
		// The lowest number is the original; a later one copied its body.
		if strings.Contains(issue.Body, marker) && (found == 0 || issue.Number < found) {
			found = issue.Number
		}
	}
	if found == 0 {
		return false, nil
	}
	adopted := *stale
	adopted.Issue = found
	if _, err := s.filings.SwapSecurityScanFiling(ctx, tenantID, stale, &adopted); err != nil {
		return false, err
	}
	return true, nil
}

// fileScan claims the week over the record held, files the scan issue and
// records its number. Losing the claim is not an error: the winner files.
func (s *SecurityScanSweeper) fileScan(ctx context.Context, forge ForgeBackend, tenantID string, binding *ProjectBinding, held *SecurityScanFiling, week string) (bool, error) {
	token, err := newNonce()
	if err != nil {
		return false, err
	}
	claim := &SecurityScanFiling{
		ProjectID: binding.ProjectID, Repository: securityScanRepository(binding),
		Week: week, Token: token, ClaimedAt: s.now().UTC(),
	}
	won, err := s.filings.SwapSecurityScanFiling(ctx, tenantID, held, claim)
	if err != nil || !won {
		return false, err
	}

	repo := binding.Repo()
	spec := SecurityScanIssue(repo, week, binding.SecurityScan)
	spec.Body += "\n" + securityScanMarker(token) + "\n"
	createCtx, cancel := context.WithTimeout(ctx, securityScanCreateTimeout)
	defer cancel()
	// From here a failure leaves the claim: the issue may exist, and only the
	// takeover's listing can tell.
	issue, err := forge.CreateIssue(createCtx, repo, spec)
	if err != nil {
		return false, err
	}
	if issue == nil || issue.Number <= 0 {
		return false, &IncompleteResponseError{Op: "CreateIssue", Missing: "the issue's number"}
	}
	filed := *claim
	filed.Issue = issue.Number
	recorded, err := s.filings.SwapSecurityScanFiling(ctx, tenantID, claim, &filed)
	if err != nil {
		return true, err
	}
	if !recorded {
		return true, &VersionConflictError{Entity: securityScanFilingEntityName, TenantID: tenantID, ID: binding.ProjectID}
	}
	s.seen[tenantID+"/"+binding.ProjectID] = securityScanSeen{filed.Repository, week, filed.Issue}
	return true, nil
}
