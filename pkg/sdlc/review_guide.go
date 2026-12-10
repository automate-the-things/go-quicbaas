package sdlc

import (
	"strconv"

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

// loadReviewGuide reads REVIEW.md as the base branch holds it on the remote,
// in the checkout at dir. A file the base does not hold is no guide ("" and
// no error): its absence is a conformance finding, not a reason to withhold a
// review. A file over orchestration.MaxPromptAppendBytes is refused with a
// *ReviewGuideTooLargeError.
func loadReviewGuide(steps *gitSteps, dir, baseRef string) (string, error) {
	result, err := steps.probe(dir, "show", gitRemote+"/"+baseRef+":"+ReviewGuidePath)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", nil
	}
	if size := len(result.Stdout); size > orchestration.MaxPromptAppendBytes {
		return "", &ReviewGuideTooLargeError{Ref: baseRef, Size: size, Limit: orchestration.MaxPromptAppendBytes}
	}
	return result.Stdout, nil
}
