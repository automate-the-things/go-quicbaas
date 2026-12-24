package buildgates

// Issue #4067: a pull request under the merge queue, without the ci:full
// label, is a short run (format, lint, build and the unit tests of the touched
// packages); the merge_group run runs the full suite once.

// queueTerm is the `if:` term of a job that skips on a short run.
const queueTerm = "(github.event_name != 'pull_request' || vars.CI_MERGE_QUEUE != 'true' || contains(github.event.pull_request.labels.*.name, 'ci:full'))"

// queueTermJobs are the jobs that carry queueTerm. integration skips on a
// short run as well, but through its needs.
var queueTermJobs = map[string]bool{
	"lint-secure-analyzer":         true,
	"lint-vet":                     true,
	"coverage":                     true,
	"unit-pass":                    true,
	"unit-passes":                  true,
	"lint-gates":                   true,
	"integration-shards":           true,
	"integration-image":            true,
	"integration-test-image":       true,
	"containerruntime-integration": true,
}
