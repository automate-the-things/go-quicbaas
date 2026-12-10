package sdlc

import (
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// ReviewGuidePath is the repository's review guide: the project's own rules
// for its reviewer, at the repository root. Under the ai-native profile the
// reviewer's prompt carries it as the pull request's BASE branch holds it,
// never as the head does, so a pull request cannot rewrite the rules it is
// reviewed under.
const ReviewGuidePath = "REVIEW.md"

// auditReviewGuide records the read of the review guide.
const auditReviewGuide = "sdlc:review_guide"

// ReviewGuideTooLargeError refuses a review guide over the prompt-append
// limit. The guide is never truncated: a reviewer given half the rules would
// review against rules nobody wrote, so the review is not started.
type ReviewGuideTooLargeError struct {
	// Ref is the base branch the guide was read from.
	Ref string

	// Size is the guide's length in bytes, and Limit the most a prompt takes.
	Size  int
	Limit int
}

func (e *ReviewGuideTooLargeError) Error() string {
	return ReviewGuidePath + " on " + e.Ref + " is " + strconv.Itoa(e.Size) +
		" bytes, over the " + strconv.Itoa(e.Limit) + "-byte limit a reviewer's prompt takes; " +
		"the review was not started rather than reviewed against a truncated guide"
}

// ReviewGuideUnreadableError is a review guide git could not read for a reason
// other than the base not holding it: a base ref that does not resolve, a
// broken checkout. It fails closed: a review never runs without the project's
// rules by accident.
type ReviewGuideUnreadableError struct {
	// Ref is the base branch the guide was read from.
	Ref string

	// ExitCode and Detail are git show's exit status and the tail of its
	// stderr.
	ExitCode int
	Detail   string
}

func (e *ReviewGuideUnreadableError) Error() string {
	return ReviewGuidePath + " on " + e.Ref + " could not be read: git show exited " +
		strconv.Itoa(e.ExitCode) + ": " + e.Detail +
		"; the review was not started rather than run without the project's rules"
}

// loadReviewGuide reads REVIEW.md as the base branch holds it on the remote,
// in the checkout at dir. Only a path the base does not hold is no guide (""
// and no error): git's exit 128 saying the path does not exist in the ref, or
// exists on disk but not in it. Its absence is a conformance finding, not a
// reason to withhold a review. Any other failure of git show (a base ref that
// does not resolve among them) is a *ReviewGuideUnreadableError, so the review
// is not run without the project's rules. A file over
// orchestration.MaxPromptAppendBytes is refused with a
// *ReviewGuideTooLargeError.
func loadReviewGuide(steps *gitSteps, dir, baseRef string) (string, error) {
	result, err := steps.probe(dir, "show", gitRemote+"/"+baseRef+":"+ReviewGuidePath)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		if result.ExitCode == 128 && (strings.Contains(result.Stderr, "does not exist in '") ||
			strings.Contains(result.Stderr, "exists on disk, but not in '")) {
			return "", nil
		}
		return "", &ReviewGuideUnreadableError{Ref: baseRef, ExitCode: result.ExitCode, Detail: diagnosticTail(result.Stderr)}
	}
	if size := len(result.Stdout); size > orchestration.MaxPromptAppendBytes {
		return "", &ReviewGuideTooLargeError{Ref: baseRef, Size: size, Limit: orchestration.MaxPromptAppendBytes}
	}
	return result.Stdout, nil
}
