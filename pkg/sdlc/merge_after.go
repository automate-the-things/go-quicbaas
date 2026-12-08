package sdlc

import (
	"context"
	"errors"
	"fmt"
)

// IssueReader reads one issue from the forge.
type IssueReader interface {
	GetIssue(ctx context.Context, repo RepoRef, number int) (*ForgeIssue, error)
}

// IssueCloseReport is what a re-read of the issues a merge should have
// closed found. AllClosed is true only when every issue is closed; an issue
// left open, or one the forge no longer has, is reported by number.
type IssueCloseReport struct {
	Closed    []int
	Open      []int
	Missing   []int
	AllClosed bool
}

// ConfirmIssuesClosed re-reads each issue after a merge and reports which
// are closed, which are still open and which the forge does not have. A
// merge closes its issues on the forge's own schedule, so the forge is
// asked rather than trusted. Any read error other than not found is
// returned, with the report so far; an empty list is all closed.
func ConfirmIssuesClosed(ctx context.Context, issues IssueReader, repo RepoRef, numbers []int) (IssueCloseReport, error) {
	var report IssueCloseReport
	if len(numbers) > 0 && issues == nil {
		return report, errors.New("confirm issues closed: no issue reader")
	}
	for _, number := range numbers {
		issue, err := issues.GetIssue(ctx, repo, number)
		switch {
		case errors.Is(err, ErrNotFound):
			report.Missing = append(report.Missing, number)
			continue
		case err != nil:
			return report, fmt.Errorf("confirm issue #%d closed: %w", number, err)
		case issue == nil:
			report.Missing = append(report.Missing, number)
			continue
		}
		if issue.State == "closed" {
			report.Closed = append(report.Closed, number)
		} else {
			report.Open = append(report.Open, number)
		}
	}
	report.AllClosed = len(report.Open) == 0 && len(report.Missing) == 0
	return report, nil
}
