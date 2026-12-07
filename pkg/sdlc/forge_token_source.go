package sdlc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Defaults a CommandTokenSourceConfig's zero durations take.
const (
	DefaultForgeTokenRefreshBefore = 5 * time.Minute
	DefaultForgeTokenTimeout       = 30 * time.Second
)

// Environment variables a forge token command receives on top of the
// daemon's own environment.
const (
	ForgeCommandEnvType       = "QUICBAAS_FORGE_TYPE"
	ForgeCommandEnvBaseURL    = "QUICBAAS_FORGE_BASE_URL"
	ForgeCommandEnvRepository = "QUICBAAS_FORGE_REPOSITORY"
)

// ForgeTokenSource yields the token that authenticates calls to the forge at
// baseURL for one repository, given as "owner/repo". The token answers for
// that one repository: a source must never hand one repository's token to
// another. A source decides how the token is obtained and how long it is
// reused.
type ForgeTokenSource interface {
	ForgeToken(ctx context.Context, baseURL, repository string) (string, error)
}

// ForgeTokenRunner runs argv with env added to the daemon's environment and
// returns the command's stdout. It never returns stderr.
type ForgeTokenRunner func(ctx context.Context, argv, env []string) ([]byte, error)

// CommandTokenSourceConfig configures a CommandTokenSource.
type CommandTokenSourceConfig struct {
	// Argv is the command and its words. Argv[0] must be an absolute path;
	// no shell runs it. Required.
	Argv []string

	// Env is added to the daemon's environment, as "KEY=value" entries.
	// ForgeCommandEnvBaseURL is added per call.
	Env []string

	// RefreshBefore is how long before expires_at the token is refreshed.
	// Zero takes DefaultForgeTokenRefreshBefore.
	RefreshBefore time.Duration

	// Timeout bounds one run of the command. Zero takes
	// DefaultForgeTokenTimeout.
	Timeout time.Duration

	// AllowedBaseURLs are the forge API base URLs the command may be run
	// for. ForgeToken refuses any other base URL before the command runs,
	// so the node's credential is never minted for, or sent to, a host a
	// binding chose. Required.
	AllowedBaseURLs []string

	// Runner runs the command. Nil runs it with exec.CommandContext.
	Runner ForgeTokenRunner

	// Clock reads the time. Nil is time.Now.
	Clock func() time.Time
}

// CommandTokenSource is a ForgeTokenSource that runs an operator-configured
// command, caches the token it prints per base URL, and runs the command
// again once the token is within RefreshBefore of its expiry. Concurrent
// callers that find the token due share one run.
type CommandTokenSource struct {
	argv          []string
	env           []string
	refreshBefore time.Duration
	timeout       time.Duration
	runner        ForgeTokenRunner
	clock         func() time.Time

	// allowed holds the normalized AllowedBaseURLs.
	allowed map[string]bool

	// entries maps a cache key (the normalized base URL, a NUL and the
	// lower-cased "owner/repo") to its *commandTokenEntry.
	entries sync.Map
}

// commandTokenEntry is one base URL's cached token and its refresh slot.
type commandTokenEntry struct {
	cached atomic.Pointer[cachedForgeToken]

	// refresh holds one value while a caller runs the command.
	refresh chan struct{}
}

type cachedForgeToken struct {
	token     string
	refreshAt time.Time
}

// forgeTokenOutput is the JSON object the command prints on stdout.
type forgeTokenOutput struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// ForgeTokenCommandConfigError reports a token command configuration that
// cannot be used.
type ForgeTokenCommandConfigError struct {
	Field  string
	Reason string
}

func (e *ForgeTokenCommandConfigError) Error() string {
	return "forge token command: " + e.Field + " " + e.Reason
}

// ForgeTokenCommandError reports a token command that failed or timed out.
// It names the command and its exit code, never its output.
type ForgeTokenCommandError struct {
	Command  string
	ExitCode int
	TimedOut bool
	Err      error
}

func (e *ForgeTokenCommandError) Error() string {
	if e.TimedOut {
		return "forge token command " + e.Command + " timed out"
	}
	if e.ExitCode < 0 {
		return "forge token command " + e.Command + " could not run"
	}
	return "forge token command " + e.Command + " exited with code " + strconv.Itoa(e.ExitCode)
}

// Unwrap returns the runner's error. Callers that print it risk the output
// the runner saw; the Error text above never includes it.
func (e *ForgeTokenCommandError) Unwrap() error { return e.Err }

// ForgeTokenOutputError reports token command output that cannot be used. It
// says what was wrong, never what was printed.
type ForgeTokenOutputError struct {
	Command string
	Reason  string
}

func (e *ForgeTokenOutputError) Error() string {
	return "forge token command " + e.Command + " printed unusable output: " + e.Reason
}

// ForgeTokenOriginError reports a base URL outside the command's
// AllowedBaseURLs. The command was not run.
type ForgeTokenOriginError struct {
	BaseURL string
}

func (e *ForgeTokenOriginError) Error() string {
	return "forge token command: base URL " + e.BaseURL + " is not one of the node's allowed forge API origins"
}

// ForgeTokenGrant names one tenant and the repositories whose bindings may
// use the node's forge token command. The node's credential acts as the
// node's own forge account, so a tenant administrator's sdlc:bind alone never
// reaches it: the node's operator grants each tenant its repositories.
type ForgeTokenGrant struct {
	// TenantID is the tenant the grant is for. Required.
	TenantID string

	// BaseURL is the forge API origin the grant holds on, compared in
	// normalized form (scheme and host lower-cased, no trailing slash).
	// The same owner/repo on another origin is another repository.
	// Required: a grant without one allows nothing.
	BaseURL string

	// Repositories are "owner/repo" names, or "owner/*" for every
	// repository of one owner, compared case-insensitively as the forges
	// do. Required.
	Repositories []string
}

// ForgeTokenGrants are the grants of one forge type's token command. The
// zero value grants nothing.
type ForgeTokenGrants []ForgeTokenGrant

// Allows reports whether a grant names tenantID and owner/repo on some
// well-formed origin. It is the onboarding preflight's question, asked
// before a binding exists; the token itself is minted only through
// AllowsAt, which also matches the binding's API origin.
func (g ForgeTokenGrants) Allows(tenantID, owner, repo string) bool {
	if tenantID == "" || owner == "" || repo == "" {
		return false
	}
	for _, grant := range g {
		if grant.TenantID != tenantID {
			continue
		}
		if _, ok := normalizeForgeBaseURL(grant.BaseURL); !ok {
			continue
		}
		for _, pattern := range grant.Repositories {
			if forgeTokenRepoMatches(pattern, owner, repo) {
				return true
			}
		}
	}
	return false
}

// AllowsAt reports whether a grant names tenantID, the forge API origin
// baseURL and owner/repo. Both base URLs are compared normalized; an empty
// or malformed origin on either side allows nothing, so a tenant granted
// acme/web on one origin cannot bind acme/web on another allowed origin.
// The node's token is minted only for a binding AllowsAt accepts.
func (g ForgeTokenGrants) AllowsAt(tenantID, baseURL, owner, repo string) bool {
	if tenantID == "" || owner == "" || repo == "" {
		return false
	}
	origin, ok := normalizeForgeBaseURL(baseURL)
	if !ok {
		return false
	}
	for _, grant := range g {
		if grant.TenantID != tenantID {
			continue
		}
		if granted, ok := normalizeForgeBaseURL(grant.BaseURL); !ok || granted != origin {
			continue
		}
		for _, pattern := range grant.Repositories {
			if forgeTokenRepoMatches(pattern, owner, repo) {
				return true
			}
		}
	}
	return false
}

// ValidForgeTokenGrantRepo reports whether pattern is "owner/repo" or
// "owner/*": a non-empty owner that is not a wildcard, a non-empty repo,
// exactly one slash and no surrounding space.
func ValidForgeTokenGrantRepo(pattern string) bool {
	owner, repo, ok := strings.Cut(pattern, "/")
	return ok && owner != "" && owner != "*" && repo != "" && !strings.Contains(repo, "/") &&
		strings.TrimSpace(pattern) == pattern
}

func forgeTokenRepoMatches(pattern, owner, repo string) bool {
	if !ValidForgeTokenGrantRepo(pattern) {
		return false
	}
	pOwner, pRepo, _ := strings.Cut(pattern, "/")
	if !strings.EqualFold(pOwner, owner) {
		return false
	}
	return pRepo == "*" || strings.EqualFold(pRepo, repo)
}

// ForgeTokenGrantError reports a binding whose tenant and repository no
// grant of the node's token command names. The command was not run, and the
// tenant's own token secret was not read in its place.
type ForgeTokenGrantError struct {
	TenantID string
	Owner    string
	Repo     string
}

func (e *ForgeTokenGrantError) Error() string {
	return "sdlc: the node's forge token command is not granted to tenant " + strconv.Quote(e.TenantID) +
		" for repository " + strconv.Quote(e.Owner+"/"+e.Repo)
}

// Unwrap returns ErrInvalidInput: the binding names a repository the node's
// operator has not granted the tenant.
func (e *ForgeTokenGrantError) Unwrap() error { return ErrInvalidInput }

// normalizeForgeBaseURL is the form base URLs are compared in: scheme and
// host lower-cased, no trailing slash. ok is false for anything that is not
// an absolute http(s) URL without credentials, query or fragment.
func normalizeForgeBaseURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", false
	}
	return scheme + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/"), true
}

// NewCommandTokenSource validates cfg and builds the source.
func NewCommandTokenSource(cfg CommandTokenSourceConfig) (*CommandTokenSource, error) {
	if len(cfg.Argv) == 0 || cfg.Argv[0] == "" {
		return nil, &ForgeTokenCommandConfigError{Field: "argv", Reason: "must name a command"}
	}
	if !filepath.IsAbs(cfg.Argv[0]) {
		return nil, &ForgeTokenCommandConfigError{Field: "argv", Reason: "must start with an absolute path"}
	}
	if cfg.RefreshBefore < 0 {
		return nil, &ForgeTokenCommandConfigError{Field: "refresh_before", Reason: "must not be negative"}
	}
	if cfg.Timeout < 0 {
		return nil, &ForgeTokenCommandConfigError{Field: "timeout", Reason: "must not be negative"}
	}
	if len(cfg.AllowedBaseURLs) == 0 {
		return nil, &ForgeTokenCommandConfigError{Field: "allowed_base_urls", Reason: "must name the forge API origins the command may be run for"}
	}
	allowed := make(map[string]bool, len(cfg.AllowedBaseURLs))
	for _, raw := range cfg.AllowedBaseURLs {
		norm, ok := normalizeForgeBaseURL(raw)
		if !ok {
			return nil, &ForgeTokenCommandConfigError{Field: "allowed_base_urls", Reason: "must hold absolute http(s) URLs with no credentials, query or fragment"}
		}
		allowed[norm] = true
	}
	s := &CommandTokenSource{
		allowed:       allowed,
		argv:          append([]string(nil), cfg.Argv...),
		env:           append([]string(nil), cfg.Env...),
		refreshBefore: cfg.RefreshBefore,
		timeout:       cfg.Timeout,
		runner:        cfg.Runner,
		clock:         cfg.Clock,
	}
	if s.refreshBefore == 0 {
		s.refreshBefore = DefaultForgeTokenRefreshBefore
	}
	if s.timeout == 0 {
		s.timeout = DefaultForgeTokenTimeout
	}
	if s.runner == nil {
		s.runner = runForgeTokenCommand
	}
	if s.clock == nil {
		s.clock = time.Now
	}
	return s, nil
}

// ForgeToken returns the cached token for baseURL and repository while it is
// fresh, and otherwise runs the command. One token is cached per base URL and
// repository; only one caller per base URL and repository runs the command,
// and the others wait for that run or for ctx.
func (s *CommandTokenSource) ForgeToken(ctx context.Context, baseURL, repository string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	norm, ok := normalizeForgeBaseURL(baseURL)
	if !ok || !s.allowed[norm] {
		return "", &ForgeTokenOriginError{BaseURL: baseURL}
	}
	if !validForgeTokenRepository(repository) {
		return "", &InvalidInputError{Field: "repository", Message: fmt.Sprintf("the forge token command is asked for one repository as owner/repo, not %q", repository)}
	}
	entry, err := s.entry(norm + "\x00" + strings.ToLower(repository))
	if err != nil {
		return "", err
	}
	if token, ok := entry.fresh(s.clock()); ok {
		return token, nil
	}
	select {
	case entry.refresh <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-entry.refresh }()

	// The caller that held the slot before this one may have refreshed.
	if token, ok := entry.fresh(s.clock()); ok {
		return token, nil
	}
	cached, err := s.run(ctx, baseURL, repository)
	if err != nil {
		return "", err
	}
	entry.cached.Store(cached)
	return cached.token, nil
}

func (s *CommandTokenSource) entry(key string) (*commandTokenEntry, error) {
	if found, ok := s.entries.Load(key); ok {
		entry, ok := found.(*commandTokenEntry)
		if !ok {
			return nil, fmt.Errorf("sdlc: forge token entry for key %q (base URL and repository) has type %T", key, found)
		}
		return entry, nil
	}
	found, _ := s.entries.LoadOrStore(key, &commandTokenEntry{refresh: make(chan struct{}, 1)})
	entry, ok := found.(*commandTokenEntry)
	if !ok {
		return nil, fmt.Errorf("sdlc: forge token entry for key %q (base URL and repository) has type %T", key, found)
	}
	return entry, nil
}

// validForgeTokenRepository reports whether repository is exactly
// "owner/repo": one slash, both halves non-empty, and no whitespace.
func validForgeTokenRepository(repository string) bool {
	owner, repo, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return false
	}
	return strings.IndexFunc(repository, unicode.IsSpace) < 0
}

func (e *commandTokenEntry) fresh(now time.Time) (string, bool) {
	cached := e.cached.Load()
	if cached == nil || !now.Before(cached.refreshAt) {
		return "", false
	}
	return cached.token, true
}

// run runs the command once and parses what it printed.
func (s *CommandTokenSource) run(ctx context.Context, baseURL, repository string) (*cachedForgeToken, error) {
	runCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	env := append(append([]string(nil), s.env...),
		ForgeCommandEnvBaseURL+"="+baseURL,
		ForgeCommandEnvRepository+"="+repository)
	stdout, err := s.runner(runCtx, s.argv, env)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		cmdErr := &ForgeTokenCommandError{Command: s.argv[0], ExitCode: -1, Err: err}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			cmdErr.ExitCode = exitErr.ExitCode()
		}
		if runCtx.Err() != nil {
			cmdErr.TimedOut = true
		}
		return nil, cmdErr
	}
	return s.parse(stdout)
}

func (s *CommandTokenSource) parse(stdout []byte) (*cachedForgeToken, error) {
	var out forgeTokenOutput
	if err := json.Unmarshal(stdout, &out); err != nil {
		return nil, s.outputError("stdout is not one JSON object")
	}
	if out.Token == "" {
		return nil, s.outputError("token is missing or empty")
	}
	if out.ExpiresAt == "" {
		return nil, s.outputError("expires_at is missing")
	}
	expiresAt, err := time.Parse(time.RFC3339, out.ExpiresAt)
	if err != nil {
		return nil, s.outputError("expires_at is not an RFC 3339 time")
	}
	refreshAt := expiresAt.Add(-s.refreshBefore)
	if !s.clock().Before(refreshAt) {
		return nil, s.outputError("expires_at is already within refresh_before of now")
	}
	return &cachedForgeToken{token: out.Token, refreshAt: refreshAt}, nil
}

func (s *CommandTokenSource) outputError(reason string) error {
	return &ForgeTokenOutputError{Command: s.argv[0], Reason: reason}
}

// runForgeTokenCommand is the default ForgeTokenRunner: argv runs without a
// shell, stdout is captured and stderr is discarded, so neither reaches an
// error value.
// forgeTokenCommandWaitDelay bounds how long runForgeTokenCommand waits for
// the command's output pipes to close after its context is done and the
// command is killed. A descendant that inherited stdout would otherwise keep
// the pipe open, and Output would block until it exits.
const forgeTokenCommandWaitDelay = 2 * time.Second

func runForgeTokenCommand(ctx context.Context, argv, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = forgeTokenCommandWaitDelay
	return cmd.Output()
}
