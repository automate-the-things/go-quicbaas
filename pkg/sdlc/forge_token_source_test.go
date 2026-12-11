package sdlc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testForgeToken     = "tok-forge-source-value"
	testStderrMarker   = "stderr-marker-text"
	testForgeTokenArgv = "/usr/local/bin/token-helper"
	testForgeBaseURL   = "https://api.github.com"

	testForgeRepository = "acme/api"

	testForgeEnterpriseURL = "https://github.example.test/api/v3"
)

var testTokenEpoch = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

// fakeTokenClock is a settable clock.
type fakeTokenClock struct{ now atomic.Pointer[time.Time] }

func newFakeTokenClock() *fakeTokenClock {
	c := &fakeTokenClock{}
	c.set(testTokenEpoch)
	return c
}

func (c *fakeTokenClock) set(t time.Time) { c.now.Store(&t) }
func (c *fakeTokenClock) Now() time.Time  { return *c.now.Load() }

// tokenOutput is the stdout a well-behaved command prints.
func tokenOutput(token string, expiresAt time.Time) []byte {
	return []byte(`{"token":"` + token + `","expires_at":"` + expiresAt.Format(time.RFC3339) + `"}`)
}

// countingRunner returns stdout and counts its calls.
type countingRunner struct {
	calls  atomic.Int32
	stdout []byte
	err    error
	env    atomic.Pointer[[]string]
}

func (r *countingRunner) run(_ context.Context, _, env []string) ([]byte, error) {
	r.calls.Add(1)
	r.env.Store(&env)
	return r.stdout, r.err
}

func newTestTokenSource(t *testing.T, runner ForgeTokenRunner, clock *fakeTokenClock) *CommandTokenSource {
	t.Helper()
	s, err := NewCommandTokenSource(CommandTokenSourceConfig{
		Argv:            []string{testForgeTokenArgv, "--app", "pilot"},
		Env:             []string{ForgeCommandEnvType + "=github"},
		Runner:          runner,
		Clock:           clock.Now,
		AllowedBaseURLs: []string{testForgeBaseURL, testForgeEnterpriseURL},
	})
	if err != nil {
		t.Fatalf("NewCommandTokenSource: %v", err)
	}
	return s
}

// assertNoLeak fails when err's text carries the token or the stderr marker.
func assertNoLeak(t *testing.T, err error) {
	t.Helper()
	if strings.Contains(err.Error(), testForgeToken) {
		t.Fatalf("error text carries the token: %q", err.Error())
	}
	if strings.Contains(err.Error(), testStderrMarker) {
		t.Fatalf("error text carries stderr: %q", err.Error())
	}
}

func TestCommandTokenSource_FirstCallRunsCommandWithEnv(t *testing.T) {
	clock := newFakeTokenClock()
	runner := &countingRunner{stdout: tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour))}
	s := newTestTokenSource(t, runner.run, clock)

	got, err := s.ForgeToken(context.Background(), testForgeBaseURL, testForgeRepository)
	if err != nil {
		t.Fatalf("ForgeToken: %v", err)
	}
	if got != testForgeToken {
		t.Fatal("ForgeToken returned a different token than the command printed")
	}
	if runner.calls.Load() != 1 {
		t.Fatalf("runner calls = %d, want 1", runner.calls.Load())
	}
	env := *runner.env.Load()
	want := []string{ForgeCommandEnvType + "=github", ForgeCommandEnvBaseURL + "=" + testForgeBaseURL, ForgeCommandEnvRepository + "=" + testForgeRepository}
	if strings.Join(env, "\n") != strings.Join(want, "\n") {
		t.Fatalf("env = %v, want %v", env, want)
	}
}

func TestCommandTokenSource_ReusesTokenUntilRefreshPoint(t *testing.T) {
	clock := newFakeTokenClock()
	runner := &countingRunner{stdout: tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour))}
	s := newTestTokenSource(t, runner.run, clock)
	ctx := context.Background()

	if _, err := s.ForgeToken(ctx, testForgeBaseURL, testForgeRepository); err != nil {
		t.Fatalf("first ForgeToken: %v", err)
	}
	clock.set(testTokenEpoch.Add(54 * time.Minute))
	if _, err := s.ForgeToken(ctx, testForgeBaseURL, testForgeRepository); err != nil {
		t.Fatalf("second ForgeToken: %v", err)
	}
	if runner.calls.Load() != 1 {
		t.Fatalf("runner calls before the refresh point = %d, want 1", runner.calls.Load())
	}

	// At expires_at - refresh_before the next caller runs the command.
	runner.stdout = tokenOutput(testForgeToken, testTokenEpoch.Add(2*time.Hour))
	clock.set(testTokenEpoch.Add(55 * time.Minute))
	if _, err := s.ForgeToken(ctx, testForgeBaseURL, testForgeRepository); err != nil {
		t.Fatalf("third ForgeToken: %v", err)
	}
	if runner.calls.Load() != 2 {
		t.Fatalf("runner calls after the refresh point = %d, want 2", runner.calls.Load())
	}
}

func TestCommandTokenSource_CachesPerBaseURL(t *testing.T) {
	clock := newFakeTokenClock()
	runner := &countingRunner{stdout: tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour))}
	s := newTestTokenSource(t, runner.run, clock)
	ctx := context.Background()

	for _, baseURL := range []string{testForgeBaseURL, testForgeEnterpriseURL, testForgeBaseURL} {
		if _, err := s.ForgeToken(ctx, baseURL, testForgeRepository); err != nil {
			t.Fatalf("ForgeToken(%s): %v", baseURL, err)
		}
	}
	if runner.calls.Load() != 2 {
		t.Fatalf("runner calls = %d, want one per base URL (2)", runner.calls.Load())
	}
}

// The command is asked for one repository at a time, and each repository's
// token is cached apart, so one repository's token is never handed to another.
func TestCommandTokenSource_EachRepositoryGetsItsOwnToken(t *testing.T) {
	clock := newFakeTokenClock()
	var mu sync.Mutex
	var envs [][]string
	runner := func(_ context.Context, _, env []string) ([]byte, error) {
		mu.Lock()
		envs = append(envs, append([]string(nil), env...))
		mu.Unlock()
		repo := ""
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, ForgeCommandEnvRepository+"="); ok {
				repo = v
			}
		}
		return tokenOutput("tok-"+strings.ReplaceAll(repo, "/", "-"), testTokenEpoch.Add(time.Hour)), nil
	}
	s := newTestTokenSource(t, runner, clock)
	ctx := context.Background()

	api, err := s.ForgeToken(ctx, testForgeBaseURL, "acme/api")
	if err != nil {
		t.Fatalf("ForgeToken(acme/api): %v", err)
	}
	web, err := s.ForgeToken(ctx, testForgeBaseURL, "acme/web")
	if err != nil {
		t.Fatalf("ForgeToken(acme/web): %v", err)
	}
	if api != "tok-acme-api" || web != "tok-acme-web" {
		t.Errorf("tokens = %q, %q; want each repository's own", api, web)
	}
	again, err := s.ForgeToken(ctx, testForgeBaseURL, "ACME/API")
	if err != nil {
		t.Fatalf("ForgeToken(ACME/API): %v", err)
	}
	if again != api {
		t.Errorf("ForgeToken(ACME/API) = %q, want acme/api's cached token", again)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(envs) != 2 {
		t.Fatalf("runner ran %d times, want 2 (one per repository)", len(envs))
	}
	for i, repo := range []string{"acme/api", "acme/web"} {
		var got []string
		for _, kv := range envs[i] {
			if v, ok := strings.CutPrefix(kv, ForgeCommandEnvRepository+"="); ok {
				got = append(got, v)
			}
		}
		if len(got) != 1 || got[0] != repo {
			t.Errorf("run %d repository env = %v, want exactly [%s]", i, got, repo)
		}
	}
}

func TestCommandTokenSource_RefusesARepositoryThatIsNotOwnerSlashRepo(t *testing.T) {
	for _, repo := range []string{"", "acme", "acme/", "/api", "acme/api/x", "acme /api"} {
		clock := newFakeTokenClock()
		runner := &countingRunner{stdout: tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour))}
		s := newTestTokenSource(t, runner.run, clock)
		_, err := s.ForgeToken(context.Background(), testForgeBaseURL, repo)
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ForgeToken(%q) error = %v, want ErrInvalidInput", repo, err)
		}
		if runner.calls.Load() != 0 {
			t.Errorf("ForgeToken(%q) ran the command %d times, want 0", repo, runner.calls.Load())
		}
	}
}

func TestCommandTokenSource_ConcurrentCallersShareOneRun(t *testing.T) {
	clock := newFakeTokenClock()
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	runner := func(context.Context, []string, []string) ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour)), nil
	}
	s := newTestTokenSource(t, runner, clock)

	const callers = 20
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, err := s.ForgeToken(context.Background(), testForgeBaseURL, testForgeRepository)
			if err == nil && token != testForgeToken {
				err = errors.New("a caller got a different token")
			}
			errs <- err
		}()
	}
	<-started
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("ForgeToken: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("runner calls = %d, want 1", calls.Load())
	}
}

func TestCommandTokenSource_FailingRunnerIsTypedAndRetried(t *testing.T) {
	clock := newFakeTokenClock()
	runner := &countingRunner{err: errors.New(testForgeToken + " " + testStderrMarker)}
	s := newTestTokenSource(t, runner.run, clock)
	ctx := context.Background()

	_, err := s.ForgeToken(ctx, testForgeBaseURL, testForgeRepository)
	var cmdErr *ForgeTokenCommandError
	if !errors.As(err, &cmdErr) {
		t.Fatalf("err = %v, want *ForgeTokenCommandError", err)
	}
	if cmdErr.Command != testForgeTokenArgv || cmdErr.ExitCode != -1 || cmdErr.TimedOut {
		t.Fatalf("command error = %+v, want argv[0], exit -1, not timed out", cmdErr)
	}
	if !strings.Contains(err.Error(), testForgeTokenArgv) {
		t.Fatalf("error %q does not name argv[0]", err.Error())
	}
	assertNoLeak(t, err)

	runner.err = nil
	runner.stdout = tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour))
	if _, err := s.ForgeToken(ctx, testForgeBaseURL, testForgeRepository); err != nil {
		t.Fatalf("ForgeToken after a failure: %v", err)
	}
	if runner.calls.Load() != 2 {
		t.Fatalf("runner calls = %d, want 2 (the failure is not cached)", runner.calls.Load())
	}
}

func TestCommandTokenSource_TimeoutIsTyped(t *testing.T) {
	runner := func(ctx context.Context, _, _ []string) ([]byte, error) {
		<-ctx.Done()
		return nil, errors.New(testStderrMarker)
	}
	s, err := NewCommandTokenSource(CommandTokenSourceConfig{
		Argv:            []string{testForgeTokenArgv},
		Timeout:         time.Millisecond,
		Runner:          runner,
		AllowedBaseURLs: []string{testForgeBaseURL},
	})
	if err != nil {
		t.Fatalf("NewCommandTokenSource: %v", err)
	}

	_, err = s.ForgeToken(context.Background(), testForgeBaseURL, testForgeRepository)
	var cmdErr *ForgeTokenCommandError
	if !errors.As(err, &cmdErr) || !cmdErr.TimedOut {
		t.Fatalf("err = %v, want a timed-out *ForgeTokenCommandError", err)
	}
	assertNoLeak(t, err)
}

func TestCommandTokenSource_UnusableOutputIsRefused(t *testing.T) {
	cases := []struct {
		name   string
		stdout string
	}{
		{"malformed JSON", `{"token":"` + testForgeToken + `", ` + testStderrMarker},
		{"two objects", `{"token":"` + testForgeToken + `"} {}`},
		{"empty token", `{"token":"","expires_at":"2026-11-07T13:00:00Z"}`},
		{"missing token", `{"expires_at":"2026-11-07T13:00:00Z"}`},
		{"missing expires_at", `{"token":"` + testForgeToken + `"}`},
		{"expires_at not RFC 3339", `{"token":"` + testForgeToken + `","expires_at":"tomorrow ` + testForgeToken + `"}`},
		{"already expiring", `{"token":"` + testForgeToken + `","expires_at":"2026-11-07T12:04:00Z"}`},
		{"already expired", `{"token":"` + testForgeToken + `","expires_at":"2026-11-07T11:00:00Z"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &countingRunner{stdout: []byte(tc.stdout)}
			s := newTestTokenSource(t, runner.run, newFakeTokenClock())

			_, err := s.ForgeToken(context.Background(), testForgeBaseURL, testForgeRepository)
			var outErr *ForgeTokenOutputError
			if !errors.As(err, &outErr) {
				t.Fatalf("err = %v, want *ForgeTokenOutputError", err)
			}
			if outErr.Command != testForgeTokenArgv {
				t.Fatalf("output error names %q, want argv[0]", outErr.Command)
			}
			assertNoLeak(t, err)
		})
	}
}

func TestCommandTokenSource_CancelledContext(t *testing.T) {
	runner := &countingRunner{stdout: tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour))}
	s := newTestTokenSource(t, runner.run, newFakeTokenClock())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := s.ForgeToken(ctx, testForgeBaseURL, testForgeRepository); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if runner.calls.Load() != 0 {
		t.Fatalf("runner calls = %d, want 0", runner.calls.Load())
	}
}

func TestCommandTokenSource_CancelledWhileWaitingForRefresh(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	runner := func(context.Context, []string, []string) ([]byte, error) {
		close(started)
		<-release
		return tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour)), nil
	}
	s := newTestTokenSource(t, runner, newFakeTokenClock())

	done := make(chan error, 1)
	go func() {
		_, err := s.ForgeToken(context.Background(), testForgeBaseURL, testForgeRepository)
		done <- err
	}()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan error, 1)
	go func() {
		_, err := s.ForgeToken(ctx, testForgeBaseURL, testForgeRepository)
		waiting <- err
	}()
	cancel()
	if err := <-waiting; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting caller err = %v, want context.Canceled", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("refreshing caller: %v", err)
	}
}

func TestCommandTokenSource_RunnerCancelledReturnsCtxErr(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	runner := func(runCtx context.Context, _, _ []string) ([]byte, error) {
		cancel()
		<-runCtx.Done()
		return nil, errors.New(testStderrMarker)
	}
	s := newTestTokenSource(t, runner, newFakeTokenClock())

	if _, err := s.ForgeToken(ctx, testForgeBaseURL, testForgeRepository); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestRunForgeTokenCommand_TimeoutBoundsInheritedPipes checks that the
// command's timeout also bounds the wait for its output pipes when a
// descendant that inherited stdout outlives the killed command.
func TestRunForgeTokenCommand_TimeoutBoundsInheritedPipes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := runForgeTokenCommand(ctx, []string{"/bin/sh", "-c", "sleep 30 & sleep 30"}, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("runForgeTokenCommand returned no error, want a timeout error")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("runForgeTokenCommand took %v, want under 5s", elapsed)
	}
}

func TestNewCommandTokenSource_Defaults(t *testing.T) {
	s, err := NewCommandTokenSource(CommandTokenSourceConfig{Argv: []string{testForgeTokenArgv}, AllowedBaseURLs: []string{testForgeBaseURL}})
	if err != nil {
		t.Fatalf("NewCommandTokenSource: %v", err)
	}
	if s.refreshBefore != DefaultForgeTokenRefreshBefore || s.timeout != DefaultForgeTokenTimeout {
		t.Fatalf("defaults = %v/%v, want %v/%v", s.refreshBefore, s.timeout,
			DefaultForgeTokenRefreshBefore, DefaultForgeTokenTimeout)
	}
	if s.runner == nil || s.clock == nil {
		t.Fatal("runner and clock must default")
	}
}

func TestNewCommandTokenSource_RefusesBadConfig(t *testing.T) {
	cases := []struct {
		name  string
		cfg   CommandTokenSourceConfig
		field string
	}{
		{"empty argv", CommandTokenSourceConfig{}, "argv"},
		{"empty argv[0]", CommandTokenSourceConfig{Argv: []string{""}}, "argv"},
		{"relative argv[0]", CommandTokenSourceConfig{Argv: []string{"bin/token-helper"}}, "argv"},
		{"negative refresh_before", CommandTokenSourceConfig{Argv: []string{testForgeTokenArgv}, RefreshBefore: -time.Second}, "refresh_before"},
		{"negative timeout", CommandTokenSourceConfig{Argv: []string{testForgeTokenArgv}, Timeout: -time.Second}, "timeout"},
		{"no allowed base URLs", CommandTokenSourceConfig{Argv: []string{testForgeTokenArgv}}, "allowed_base_urls"},
		{"allowed base URL with credentials", CommandTokenSourceConfig{Argv: []string{testForgeTokenArgv}, AllowedBaseURLs: []string{"https://u:p@api.github.com"}}, "allowed_base_urls"},
		{"allowed base URL not http", CommandTokenSourceConfig{Argv: []string{testForgeTokenArgv}, AllowedBaseURLs: []string{"file:///etc"}}, "allowed_base_urls"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewCommandTokenSource(tc.cfg)
			var cfgErr *ForgeTokenCommandConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("err = %v, want *ForgeTokenCommandConfigError", err)
			}
			if cfgErr.Field != tc.field {
				t.Fatalf("field = %q, want %q", cfgErr.Field, tc.field)
			}
		})
	}
}

func TestCommandTokenSource_RefusesABaseURLOutsideTheAllowedOrigins(t *testing.T) {
	runner := &countingRunner{stdout: tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour))}
	s := newTestTokenSource(t, runner.run, newFakeTokenClock())

	for _, baseURL := range []string{
		"https://attacker.example.test",
		"https://api.github.com.attacker.example.test",
		"http://api.github.com",
		"https://api.github.com/other",
		"https://user@api.github.com",
		"not a url",
	} {
		_, err := s.ForgeToken(context.Background(), baseURL, testForgeRepository)
		var originErr *ForgeTokenOriginError
		if !errors.As(err, &originErr) {
			t.Fatalf("ForgeToken(%q) err = %v, want *ForgeTokenOriginError", baseURL, err)
		}
		assertNoLeak(t, err)
	}
	if n := runner.calls.Load(); n != 0 {
		t.Fatalf("the command ran %d times for refused base URLs, want 0", n)
	}
}

func TestCommandTokenSource_AllowedOriginsCompareNormalized(t *testing.T) {
	runner := &countingRunner{stdout: tokenOutput(testForgeToken, testTokenEpoch.Add(time.Hour))}
	s := newTestTokenSource(t, runner.run, newFakeTokenClock())

	for _, baseURL := range []string{"https://API.GitHub.com/", testForgeEnterpriseURL + "/"} {
		if _, err := s.ForgeToken(context.Background(), baseURL, testForgeRepository); err != nil {
			t.Fatalf("ForgeToken(%q): %v", baseURL, err)
		}
	}
}

func TestForgeTokenGrants_AllowsRepositories(t *testing.T) {
	grants := ForgeTokenGrants{
		{TenantID: "acme", BaseURL: testForgeBaseURL, Repositories: []string{"acme/web", "Tools/*"}},
		{TenantID: "beta", BaseURL: testForgeBaseURL, Repositories: []string{"beta/api", "*/*", "bad", "a/b/c"}},
		{TenantID: "gamma", Repositories: []string{"acme/web"}}, // no origin: allows nothing
	}
	cases := []struct {
		tenant, owner, repo string
		want                bool
	}{
		{"acme", "acme", "web", true},
		{"acme", "ACME", "Web", true},
		{"acme", "tools", "anything", true},
		{"acme", "acme", "api", false},
		{"acme", "beta", "api", false},
		{"beta", "beta", "api", true},
		{"beta", "acme", "web", false}, // "*/*" is never a valid grant
		{"beta", "a", "b", false},
		{"", "acme", "web", false},
		{"acme", "", "web", false},
		{"acme", "acme", "", false},
		{"gamma", "acme", "web", false},
	}
	for _, tc := range cases {
		if got := grants.AllowsAt(tc.tenant, testForgeBaseURL, tc.owner, tc.repo); got != tc.want {
			t.Errorf("AllowsAt(%q, %q, %q, %q) = %v, want %v", tc.tenant, testForgeBaseURL, tc.owner, tc.repo, got, tc.want)
		}
	}
	if (ForgeTokenGrants)(nil).AllowsAt("acme", testForgeBaseURL, "acme", "web") {
		t.Error("nil grants allowed a binding")
	}
}

// A grant holds on one API origin: the same owner/repo on another origin
// the command also allows is another repository and is refused.
func TestForgeTokenGrants_AllowsAtMatchesTheOrigin(t *testing.T) {
	const ghes = "https://ghes.example.com/api/v3"
	grants := ForgeTokenGrants{
		{TenantID: "acme", BaseURL: "https://api.github.com", Repositories: []string{"acme/web"}},
		{TenantID: "beta", BaseURL: ghes + "/", Repositories: []string{"beta/*"}},
		{TenantID: "gamma", Repositories: []string{"gamma/web"}},
		{TenantID: "delta", BaseURL: "not a url", Repositories: []string{"delta/web"}},
	}
	cases := []struct {
		tenant, baseURL, owner, repo string
		want                         bool
	}{
		{"acme", "https://api.github.com", "acme", "web", true},
		{"acme", "https://API.GitHub.com/", "ACME", "Web", true},
		{"acme", ghes, "acme", "web", false},
		{"acme", "http://api.github.com", "acme", "web", false},
		{"acme", "https://api.github.com/other", "acme", "web", false},
		{"acme", "", "acme", "web", false},
		{"acme", "not a url", "acme", "web", false},
		{"beta", ghes, "beta", "api", true},
		{"beta", "https://GHES.example.com/api/v3/", "beta", "api", true},
		{"beta", "https://api.github.com", "beta", "api", false},
		{"gamma", "https://api.github.com", "gamma", "web", false},
		{"gamma", "", "gamma", "web", false},
		{"delta", "not a url", "delta", "web", false},
		{"", "https://api.github.com", "acme", "web", false},
		{"acme", "https://api.github.com", "", "web", false},
		{"acme", "https://api.github.com", "acme", "", false},
	}
	for _, tc := range cases {
		if got := grants.AllowsAt(tc.tenant, tc.baseURL, tc.owner, tc.repo); got != tc.want {
			t.Errorf("AllowsAt(%q, %q, %q, %q) = %v, want %v", tc.tenant, tc.baseURL, tc.owner, tc.repo, got, tc.want)
		}
	}
	if (ForgeTokenGrants)(nil).AllowsAt("acme", "https://api.github.com", "acme", "web") {
		t.Error("nil grants allowed a binding")
	}
}

func TestValidForgeTokenGrantRepo(t *testing.T) {
	for pattern, want := range map[string]bool{
		"acme/web": true, "acme/*": true,
		"": false, "acme": false, "/web": false, "acme/": false, "*/web": false, "*/*": false,
		"acme/web/x": false, " acme/web": false,
	} {
		if got := ValidForgeTokenGrantRepo(pattern); got != want {
			t.Errorf("ValidForgeTokenGrantRepo(%q) = %v, want %v", pattern, got, want)
		}
	}
}

func TestForgeTokenGrantError_IsInvalidInputAndNamesTheRepo(t *testing.T) {
	err := error(&ForgeTokenGrantError{TenantID: "acme", Owner: "other", Repo: "web"})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("errors.Is(%v, ErrInvalidInput) = false", err)
	}
	if !strings.Contains(err.Error(), `"other/web"`) || !strings.Contains(err.Error(), `"acme"`) {
		t.Fatalf("error %q does not name the tenant and repository", err)
	}
}
