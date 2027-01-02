package buildgates

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// orchestrationExamples are the example directories whose run.sh starts a
// daemon and runs one orchestration job in it.
var orchestrationExamples = []string{"calculator", "tictactoe"}

// orchestrationTierTimeout is the time limit of each GPU profile.
var orchestrationTierTimeout = map[string]string{
	"cpu":       "30m",
	"gpu-lite":  "30m",
	"gpu-power": "45m",
	"gpu-max":   "60m",
}

const (
	standInAuditDetail = "[lead:decompose_failed] error=stand-in"
	standInWarning     = "stand-in warning"
)

// orchestrationStandIns are the programs the scripts call, by their path below
// the temporary tree. The client logs each call as one line of tab-terminated
// arguments, keeps the workflow file a job was started with, and ends the job
// with STANDIN_JOB_CODE. The daemon logs what STANDIN_DAEMON_LOG holds and is
// reachable only after that.
var orchestrationStandIns = map[string]string{
	"bin/quicbaas": `#!/bin/sh
printf '%s\t' "$@" >> "$STANDIN_STATE/client.log"; echo >> "$STANDIN_STATE/client.log"
workflow="" cert="" previous="" job="" status=""
for argument in "$@"; do
  case "$previous" in
    --workflow-file) workflow="$argument" ;;
    --admin-cert-out) cert="$argument" ;;
    orchestrator) if [ "$argument" = run ]; then job=yes; fi ;;
    barrier) if [ "$argument" = status ]; then status=yes; fi ;;
  esac
  previous="$argument"
done
if [ -n "$status" ]; then test -e "$STANDIN_STATE/serving"; exit; fi
if [ -n "$cert" ]; then echo certificate > "${cert:?}"; fi
if [ -n "$job" ]; then
  cp "$workflow" "$STANDIN_STATE/workflow.yaml"
  exit "$STANDIN_JOB_CODE"
fi
`,
	"bin/quicbaasd": `#!/bin/sh
if [ "$1" = init ]; then
  while [ "$1" != --data-dir ]; do shift; done
  : > "${2:?}/.quicbaasd_init_done"
  exit
fi
printf '%s' "$STANDIN_DAEMON_LOG"
: > "$STANDIN_STATE/serving"
exec sleep 60
`,
	// Each secret differs, so the test can look for it in the output.
	"path/openssl": `#!/bin/sh
if [ "$1" = rand ]; then echo "stand-in-secret-$$"; exit; fi
while [ $# -gt 0 ]; do
  case "$1" in -keyout|-out) echo "stand-in-secret-$$" > "${2:?}" ;; esac
  shift
done
`,
	"path/ollama":     "#!/bin/sh\nexit 0\n",
	"path/npm":        "#!/bin/sh\nexit 0\n",
	"path/opencode":   "#!/bin/sh\nexit 0\n",
	"path/nvidia-smi": "#!/bin/sh\nexit 0\n",
}

// orchestrationRun describes one run of an example's script.
type orchestrationRun struct {
	example string
	args    []string
	// jobCode is the exit code of `orchestrator run`.
	jobCode int
	// quietDaemon leaves the audit and warning lines out of the daemon's log.
	quietDaemon bool
	// outputFiles is the number of files the job left in the workspace.
	outputFiles int
}

// orchestrationResult is what one run of a script did.
type orchestrationResult struct {
	exitCode   int
	output     string
	exampleDir string
	// global and job are the arguments before and after `orchestrator run`.
	global, job []string
	// workflow is the definition the job was started with.
	workflow orchestrationWorkflow
}

type orchestrationWorkflow struct {
	Name     string `yaml:"name"`
	Settings struct {
		TotalTimeout string `yaml:"total_timeout"`
	} `yaml:"settings"`
}

func writeOrchestrationFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create the directory of %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// run copies the example into a temporary tree and runs its script there with
// the stand-ins, so nothing is written into the repository.
func (r orchestrationRun) run(t *testing.T) orchestrationResult {
	t.Helper()
	tree := t.TempDir()
	state := filepath.Join(tree, "state")
	exampleDir := filepath.Join(tree, "examples", "orchestration", r.example)
	for _, dir := range []string{state, filepath.Join(tree, "home")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}
	for name, content := range orchestrationStandIns {
		writeOrchestrationFile(t, filepath.Join(tree, name), content, 0o755)
	}
	for _, name := range []string{"run.sh", "workflow-template.yaml"} {
		writeOrchestrationFile(t, filepath.Join(exampleDir, name),
			readRepoFile(t, "examples", "orchestration", r.example, name), 0o755)
	}
	for i := range r.outputFiles {
		writeOrchestrationFile(t, filepath.Join(exampleDir, "output", fmt.Sprintf("generated-%05d.js", i)), "", 0o644)
	}
	daemonLog := "{\"msg\":\"stand-in daemon\",\"component\":\"server\"}\n"
	if !r.quietDaemon {
		daemonLog += "{\"level\":\"INFO\",\"msg\":\"orchestration: " + standInAuditDetail + "\",\"component\":\"server\"}\n" +
			"{\"level\":\"WARN\",\"msg\":\"" + standInWarning + "\",\"component\":\"server\"}\n"
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", append([]string{filepath.Join(exampleDir, "run.sh")}, r.args...)...)
	cmd.Dir = tree
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = []string{
		"PATH=" + filepath.Join(tree, "path") + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + filepath.Join(tree, "home"),
		"TMPDIR=" + state,
		"STANDIN_STATE=" + state,
		"STANDIN_DAEMON_LOG=" + daemonLog,
		"STANDIN_JOB_CODE=" + strconv.Itoa(r.jobCode),
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()
	result := orchestrationResult{output: output.String(), exampleDir: exampleDir}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		result.exitCode = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("run the script: %v\n%s", err, result.output)
	}

	jobs := 0
	for line := range strings.Lines(readFile(t, filepath.Join(state, "client.log"))) {
		args := strings.Split(strings.TrimSuffix(line, "\t\n"), "\t")
		if i := slices.Index(args, "orchestrator"); i >= 0 && i+1 < len(args) && args[i+1] == "run" {
			jobs++
			result.global, result.job = args[:i], args[i+2:]
		}
	}
	if jobs != 1 {
		t.Fatalf("the script started %d jobs, want 1\n%s", jobs, result.output)
	}
	if err := yaml.Unmarshal([]byte(readFile(t, filepath.Join(state, "workflow.yaml"))), &result.workflow); err != nil {
		t.Fatalf("parse the generated workflow: %v", err)
	}
	return result
}

// definedFlags returns the names of the flags the function fn of a file of
// cmd/quicbaas defines: the string literal of each call x.Flags().<Type>Var.
func definedFlags(t *testing.T, file, fn string) []string {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), filepath.Join(repoRoot, "cmd", "quicbaas", file), nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	var names []string
	for _, decl := range parsed.Decls {
		f, ok := decl.(*ast.FuncDecl)
		if !ok || f.Name.Name != fn {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !strings.HasSuffix(method.Sel.Name, "Var") {
				return true
			}
			if name, ok := call.Args[1].(*ast.BasicLit); ok && name.Kind == token.STRING {
				value, err := strconv.Unquote(name.Value)
				if err != nil {
					t.Fatalf("flag name %s in %s: %v", name.Value, file, err)
				}
				names = append(names, value)
			}
			return true
		})
	}
	if len(names) == 0 {
		t.Fatalf("%s in %s defines no flag", fn, file)
	}
	return names
}

func TestOrchestrationExamplesStartTheJobOfTheirTier(t *testing.T) {
	flags := append(definedFlags(t, "orchestrator.go", "newOrchRunCommand"),
		definedFlags(t, "prompt_append.go", "register")...)
	for _, example := range orchestrationExamples {
		for profile, timeout := range orchestrationTierTimeout {
			t.Run(example+"/"+profile, func(t *testing.T) {
				t.Parallel()
				got := orchestrationRun{example: example, args: []string{"--gpu-profile", profile}}.run(t)
				if got.exitCode != 0 {
					t.Errorf("exit code = %d after a job that succeeded, want 0\n%s", got.exitCode, got.output)
				}
				if value, _ := flagValue(got.global, "--timeout"); value != timeout {
					t.Errorf("--timeout = %q, want %q", value, timeout)
				}
				if got.workflow.Settings.TotalTimeout != timeout {
					t.Errorf("total_timeout of the workflow = %q, want %q", got.workflow.Settings.TotalTimeout, timeout)
				}
				if value, _ := flagValue(got.job, "--workflow"); value == "" || value != got.workflow.Name {
					t.Errorf("--workflow = %q, but the workflow file names %q", value, got.workflow.Name)
				}
				for _, arg := range got.job {
					name, isFlag := strings.CutPrefix(arg, "--")
					name, _, _ = strings.Cut(name, "=")
					if isFlag && !slices.Contains(flags, name) {
						t.Errorf("--%s is not a flag of `orchestrator run`", name)
					}
				}
			})
		}
	}
}

func TestOrchestrationExamplesEndWithTheExitCodeOfTheJob(t *testing.T) {
	cases := map[string]orchestrationRun{
		"succeeded":               {jobCode: 0},
		"failed":                  {jobCode: 1},
		"another code":            {jobCode: 7},
		"failed, nothing in log":  {jobCode: 7, quietDaemon: true},
		"succeeded, quiet log":    {jobCode: 0, quietDaemon: true},
		"succeeded, many outputs": {jobCode: 0, outputFiles: 3000},
	}
	for _, example := range orchestrationExamples {
		for name, tc := range cases {
			t.Run(example+"/"+name, func(t *testing.T) {
				t.Parallel()
				tc.example = example
				got := tc.run(t)
				if got.exitCode != tc.jobCode {
					t.Errorf("exit code = %d, want the job's %d\n%s", got.exitCode, tc.jobCode, got.output)
				}
				if finished := strings.Contains(got.output, "=== Job finished ==="); finished != (tc.jobCode == 0) {
					t.Errorf("job reported as finished: %v, with exit code %d", finished, tc.jobCode)
				}
				_, audit, shown := strings.Cut(got.output, "=== Orchestration Audit Trail ===")
				if !shown {
					t.Fatalf("no audit output\n%s", got.output)
				}
				if !tc.quietDaemon {
					for _, want := range []string{standInAuditDetail, standInWarning} {
						if !strings.Contains(audit, want) {
							t.Errorf("the audit output does not show %q\n%s", want, audit)
						}
					}
				}
				if listed := strings.Count(audit, "generated-"); listed != min(tc.outputFiles, 20) && tc.outputFiles > 0 {
					t.Errorf("%d generated files listed, want 20", listed)
				}
			})
		}
	}
}

// The server refuses a second definition under a registered name, and each
// model family makes another definition.
func TestOrchestrationExamplesNameAWorkflowPerModelFamily(t *testing.T) {
	for _, example := range orchestrationExamples {
		t.Run(example, func(t *testing.T) {
			t.Parallel()
			seen := map[string]string{}
			for _, family := range []string{"llama", "qwen", "deepseek"} {
				got := orchestrationRun{example: example, args: []string{"--gpu-profile", "gpu-power", "--model-family", family}}.run(t)
				if other, used := seen[got.workflow.Name]; used {
					t.Errorf("%s and %s both use the workflow name %q", other, family, got.workflow.Name)
				}
				seen[got.workflow.Name] = family
			}
		})
	}
}

func TestOrchestrationExamplesKeepTheirSecrets(t *testing.T) {
	for _, example := range orchestrationExamples {
		t.Run(example, func(t *testing.T) {
			t.Parallel()
			got := orchestrationRun{example: example, jobCode: 1}.run(t)
			dir := filepath.Join(got.exampleDir, "data", "example-secrets")
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("stat the secrets directory: %v", err)
			}
			if mode := info.Mode().Perm(); mode != 0o700 {
				t.Errorf("mode of the secrets directory = %o, want 700", mode)
			}
			shown := map[string]string{
				"the terminal": got.output,
				"server.log":   readFile(t, filepath.Join(got.exampleDir, "server.log")),
				"init.log":     readFile(t, filepath.Join(dir, "init.log")),
			}
			for _, name := range []string{"passphrase", "so-pin", "user-pin", "tenant-admin.key"} {
				path := filepath.Join(dir, name)
				info, err := os.Stat(path)
				if err != nil {
					t.Errorf("stat %s: %v", name, err)
					continue
				}
				if mode := info.Mode().Perm(); mode != 0o600 {
					t.Errorf("mode of %s = %o, want 600", name, mode)
				}
				secret := strings.TrimSpace(readFile(t, path))
				if secret == "" {
					t.Errorf("%s is empty", name)
					continue
				}
				for where, text := range shown {
					if strings.Contains(text, secret) {
						t.Errorf("%s reached %s", name, where)
					}
				}
			}
		})
	}
}
