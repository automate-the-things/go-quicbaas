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

package sdlc

import (
	"fmt"
	"regexp"
	"strings"
)

// Security-review paths (SF-VG-05, SF-D-21): a lane diff that touches a
// security-review path gets the code-review label (EpicCodeReviewLabel) on
// its PR, and no other diff does. The decision only labels: it never refuses
// a push (owner Q5 (a)). The rule is the code-review workflow's, ported
// verbatim: the built-in always-sensitive list plus a repository's
// `<repository> <path>` list.

// SecurityReviewPath is one `<repository> <path>` entry. Repo is a
// repository name or `*` (every repository). Path ending in `/` is a
// directory prefix, `**` is every path, any other Path is one exact file.
type SecurityReviewPath struct {
	Repo string
	Path string
}

// ChangedPath is one path a diff changes. Previous is its old name when the
// change is a rename, else empty.
type ChangedPath struct {
	Path     string
	Previous string
}

// SecurityReviewMatch names a changed path (by the name that matched) and
// the rule it matched.
type SecurityReviewMatch struct {
	Path string
	Rule string
}

const (
	builtinReviewRule      = "built-in always-sensitive list"
	failsClosedNoChanges   = "fails closed: the change lists no paths"
	failsClosedNoEntryRule = "fails closed: no security-review path entry for repository %q"
)

var reviewRepoPattern = regexp.MustCompile(`^[A-Za-z0-9._*-]+$`)

// alwaysSensitivePaths is the code-review workflow's built-in list, matched
// unanchored and case-sensitive exactly as its jq test.
var alwaysSensitivePaths = regexp.MustCompile(`(^|/)(\.github|\.gitea|\.forgejo|\.circleci|\.devcontainer|ci)/|(^|/)(Makefile|GNUmakefile|[^/]*\.mk|Dockerfile[^/]*|Containerfile[^/]*|[^/]*\.dockerfile|compose\.ya?ml|docker-compose[^/]*|CODEOWNERS|allowed_signers|\.goreleaser[^/]*|go\.(mod|sum|work|work\.sum)|package(-lock)?\.json|npm-shrinkwrap\.json|yarn\.lock|pnpm-lock\.yaml|bun\.lockb?|Cargo\.(toml|lock)|Gemfile(\.lock)?|poetry\.lock|pyproject\.toml|Pipfile(\.lock)?|uv\.lock|requirements[^/]*\.txt|[^/]*\.lock(file)?|[^/]*\.gradle(\.kts)?|gradle\.properties|gradle-wrapper\.(jar|properties)|gradlew(\.bat)?|[^/]*\.versions\.toml|verification-metadata\.xml|modules\.txt|VERSION|\.trivyignore|\.gitleaks[^/]*|\.golangci\.ya?ml|[^/]*(release|signing|signers|cosign|sigstore|provenance|slsa)[^/]*\.(ya?ml|json|toml|conf|cfg|env)|[^/]*\.(pem|pub|asc|gpg|sig|crt|key))$|(^|/)(scripts|build|tools|hack)/([^/]+/)*[^/]*(ci|release|sign|publish|deploy|tag|pin|deps|install|image|verify|gate|lib)[^/]*$`)

// ParseSecurityReviewPaths parses a security-review path list (SF-VG-05):
// one `<repository> <path>` entry per line, surrounding spaces trimmed,
// blank lines and `#` lines skipped. A line without exactly two fields, or
// with a repository that is not a name or `*`, is an *InvalidInputError
// naming its line number.
func ParseSecurityReviewPaths(text string) ([]SecurityReviewPath, error) {
	var out []SecurityReviewPath
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, &InvalidInputError{
				Field:   "security_review_paths",
				Message: fmt.Sprintf("line %d: want `<repository> <path>`, got %d fields", i+1, len(fields)),
			}
		}
		if !reviewRepoPattern.MatchString(fields[0]) {
			return nil, &InvalidInputError{
				Field:   "security_review_paths",
				Message: fmt.Sprintf("line %d: repository %q is not a name or *", i+1, fields[0]),
			}
		}
		out = append(out, SecurityReviewPath{Repo: fields[0], Path: fields[1]})
	}
	return out, nil
}

// MatchSecurityReviewPaths decides whether a diff of repo needs the
// code-review label (SF-VG-05, SF-D-21). A changed path counts by its new and
// its previous name; it matches the built-in always-sensitive list or an
// entry for repo or `*`. A repository with no entry, and an empty change
// list, need review (fail closed). The result only labels the PR; it never
// refuses a push. The inputs are not modified.
func MatchSecurityReviewPaths(repo string, changed []ChangedPath, entries []SecurityReviewPath) (needsReview bool, matches []SecurityReviewMatch) {
	if len(changed) == 0 {
		return true, []SecurityReviewMatch{{Rule: failsClosedNoChanges}}
	}
	var applicable []SecurityReviewPath
	for _, e := range entries {
		if e.Repo == repo || e.Repo == "*" {
			applicable = append(applicable, e)
		}
	}
	seen := make(map[SecurityReviewMatch]bool)
	add := func(m SecurityReviewMatch) {
		if !seen[m] {
			seen[m] = true
			matches = append(matches, m)
		}
	}
	for _, c := range changed {
		names := []string{c.Path}
		if c.Previous != "" && c.Previous != c.Path {
			names = append(names, c.Previous)
		}
		for _, name := range names {
			if name == "" {
				continue
			}
			if alwaysSensitivePaths.MatchString(name) {
				add(SecurityReviewMatch{Path: name, Rule: builtinReviewRule})
			}
			for _, e := range applicable {
				if reviewPathMatches(e.Path, name) {
					add(SecurityReviewMatch{Path: name, Rule: e.Repo + " " + e.Path})
				}
			}
		}
	}
	if len(applicable) == 0 {
		matches = append(matches, SecurityReviewMatch{Rule: fmt.Sprintf(failsClosedNoEntryRule, repo)})
	}
	return len(matches) > 0, matches
}

// reviewPathMatches applies one entry's path: `**` is every path, a trailing
// `/` is a directory prefix, anything else is one exact file.
func reviewPathMatches(pattern, name string) bool {
	switch {
	case pattern == "**":
		return true
	case strings.HasSuffix(pattern, "/"):
		return strings.HasPrefix(name, pattern)
	default:
		return name == pattern
	}
}
