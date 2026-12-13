package buildgates

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/mod/semver"
)

func TestFirstPartyPinHoldsNameTheBlockingRelease(t *testing.T) {
	const hold = "held: #1389"
	reason := regexp.MustCompile(`^held: #1389; (v[0-9]+\.[0-9]+\.[0-9]+(?:-[a-z0-9.]+)?) [^ ]`)
	reasons := make(map[string]string)
	for _, file := range []string{"go.mod", "sdk/go/go.mod"} {
		for _, line := range strings.Split(readRepoFile(t, filepath.FromSlash(file)), "\n") {
			requirement, comment, _ := strings.Cut(line, "//")
			fields := strings.Fields(requirement)
			if len(fields) != 2 || !strings.HasPrefix(fields[0], "github.com/jeremyhahn/") {
				continue
			}
			_, note, ok := strings.Cut(comment, hold)
			if !ok {
				continue
			}
			module := fields[0]
			note = hold + note
			match := reason.FindStringSubmatch(note)
			if match == nil {
				t.Errorf("%s: %s hold must name the blocking release and the breakage", file, module)
			} else if semver.Compare(match[1], fields[1]) <= 0 {
				t.Errorf("%s: %s blocking release %s must be newer than %s", file, module, match[1], fields[1])
			}
			if previous, ok := reasons[module]; ok && previous != note {
				t.Errorf("%s: %s hold differs from the other module", file, module)
			}
			reasons[module] = note
		}
	}
}

