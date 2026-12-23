"""ci.yml v1.84.0 (go-quicbaas delta port): the CODE_PATTERN and WEB_PATTERN
scopes, and ci:full keeping the lint-gates scope under the merge queue.

The handbook's testdata/ci-v184-tests.py, adapted to this repository's
preflight (scripts/docs-only.sh decides docs_only, the diff reads BASE_SHA
and CI_FULL_TIER) and its job split (unit, coverage, unit-pass and
unit-passes are the template's `code` jobs; the image job also runs the web
tests and reads web_paths). The preflight step `Is every changed file docs
or markdown?` is read out of ci.yml and run under bash -e against a
temporary git repository holding this checkout's scripts/docs-only.sh; CI
Gate's `Fail closed on any non-success` is run with its needs' results
substituted.

  S0  the shape: CODE_PATTERN and WEB_PATTERN are set; preflight exports
      code_paths and web_paths; the diff step reads CI_MERGE_QUEUE; unit,
      coverage, unit-pass and unit-passes skip on code_paths false; image
      skips only on code_paths and web_paths both false; Integration reads
      integration_paths; the build-tag assertion skips and the releasability
      test runs on code_paths false; CI Gate reads CODE_SEL.
  R1  the repository's CODE_PATTERN leaves out the JavaScript SDK lock file
      and matches a Go file, go.mod, the Makefile, ci.yml, a docs file and
      the TypeScript SDK; WEB_PATTERN matches the JavaScript SDK alone.
  C1  queue, a JavaScript SDK lock file alone: code_paths=false,
      web_paths=true, integration_paths=false.
  C2  queue, the lock file and one Go file: code_paths=true.
  C3  no queue (CI_MERGE_QUEUE unset or not `true`): code_paths=true and
      web_paths=true whatever the diff.
  C4  queue, the pattern `.`: code_paths=true.
  C5  queue, an empty CODE_PATTERN: code_paths=true.
  C6  queue, a CODE_PATTERN grep refuses: code_paths=true.
  C7  queue, an unreadable diff: the step fails (docs-only.sh refuses an
      unreadable diff, as before), so no job runs on a guess.
  C8  push and merge_group: code_paths=true, web_paths=true,
      integration_paths=true.
  C9  queue, a diff matching neither pattern: code_paths=false,
      web_paths=false.
  F1  queue, ci:full, docs-only diff: docs_only=true, integration_paths=false.
  F2  queue, ci:full, a code diff that misses LINT_GATES_PATTERN:
      lint_gates=false, integration_paths by its pattern.
  F3  no queue, ci:full: lint_gates=true (v1.41, unchanged).
  G1  CI Gate, PR, CODE_SEL false: skipped code jobs pass.
  G2  CI Gate, PR, CODE_SEL false: a skipped `pr` job still fails.
  G3  CI Gate, merge_group: CODE_SEL false proves nothing.
  G4  CI Gate, ci:full PR under the queue, docs-only: a skipped Integration
      passes as `full` on integration_paths false.
  R2  the repository's INTEGRATION_PATTERN matches what the integration suite
      builds, mounts or reads, and leaves out docs, assets, the TypeScript
      and JavaScript SDKs and the Python sidecar.
  F4  ci:full, the repository's patterns: a diff outside INTEGRATION_PATTERN
      gives integration_paths=false on a pull request and true on push and
      merge_group; a module file or a test gives true.
  G5  CI Gate, INTEGRATION_SEL false: a skipped Integration passes on a
      ci:full PR that is not docs-only and fails on merge_group.

Run: python3 -I .github/workflows/testdata/ci-v184-tests.py [ci.yml]
"""
import os
import re
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
YML = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(HERE), "ci.yml")
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))
DOCS_ONLY_SH = os.path.join(ROOT, "scripts", "docs-only.sh")
FAILS = []


def check(cond, msg):
    print(("ok   " if cond else "FAIL ") + msg)
    if not cond:
        FAILS.append(msg)


TEXT = open(YML).read()


def job_block(name):
    i = TEXT.find("\n  " + name + ":\n")
    if i < 0:
        sys.exit("FAIL: no job " + name)
    m = re.compile(r"\n  [a-z][\w-]*:\n").search(TEXT, i + 1)
    return TEXT[i:m.start() if m else len(TEXT)]


def step_script(text, name):
    m = re.search(r"\n      - name: " + re.escape(name) + r"\n(?:        [^\n]*\n|          [^\n]*\n)*?        run: \|\n((?:          [^\n]*\n|\n)*)", text)
    if not m:
        sys.exit("FAIL: no step " + name)
    return "\n".join(line[10:] for line in m.group(1).splitlines()) + "\n"


def job_if(name):
    m = re.search(r"\n    if: \$\{\{(.*)\}\}", job_block(name))
    return m.group(1) if m else ""


def env_value(name):
    m = re.search(r"\n  " + name + r": '([^'\n]*)'\n", TEXT)
    return m.group(1) if m else None


# S0: shape.
CODE = env_value("CODE_PATTERN")
WEB = env_value("WEB_PATTERN")
check(CODE not in (None, "", "."), "S0 CODE_PATTERN is narrowed")
check(WEB not in (None, "", "."), "S0 WEB_PATTERN is set")
INTEG = env_value("INTEGRATION_PATTERN")
check(INTEG not in (None, "", "."), "S0 INTEGRATION_PATTERN is narrowed")
pre = job_block("preflight")
check("      code_paths: ${{ steps.diff.outputs.code_paths }}" in pre, "S0 preflight exports code_paths")
check("      web_paths: ${{ steps.diff.outputs.web_paths }}" in pre, "S0 preflight exports web_paths")
check("MERGE_QUEUE: ${{ vars.CI_MERGE_QUEUE }}" in pre, "S0 the diff step reads CI_MERGE_QUEUE")
for job in ("unit", "coverage", "unit-pass", "unit-passes"):
    check("needs.preflight.outputs.code_paths != 'false'" in job_if(job), f"S0 {job} skips on code_paths false")
check("(needs.preflight.outputs.code_paths != 'false' || needs.preflight.outputs.web_paths != 'false')" in job_if("image"),
      "S0 image skips only on code_paths and web_paths both false")
check("needs.preflight.outputs.integration_paths != 'false'" in job_if("integration"), "S0 integration reads integration_paths")
lint = job_block("lint")
m = re.search(r"- name: Releasability test \(docs-only PR\)\n        if: \$\{\{(.*)\}\}", lint)
check(m is not None and "needs.preflight.outputs.code_paths == 'false'" in m.group(1),
      "S0 the releasability test runs on code_paths false")
m = re.search(r"- name: Assert every build tag selects code\n        if: \$\{\{(.*)\}\}", lint)
check(m is not None and "needs.preflight.outputs.code_paths != 'false'" in m.group(1),
      "S0 the build-tag assertion skips on code_paths false")
gate = job_block("ci-gate")
check("CODE_SEL: ${{ needs.preflight.outputs.code_paths != 'false' }}" in gate, "S0 CI Gate reads CODE_SEL")


def matches(pat, path):
    return subprocess.run(["grep", "-qE", "--", pat], input=path + "\n", text=True).returncode == 0


# R1: the repository's own patterns.
if CODE and WEB:
    for f in ("sdk/javascript/package-lock.json", "sdk/javascript/package.json"):
        check(not matches(CODE, f), f"R1 CODE_PATTERN leaves out {f}")
        check(matches(WEB, f), f"R1 WEB_PATTERN matches {f}")
    for f in ("pkg/server/server.go", "go.mod", "sdk/go/go.sum", "Makefile", ".github/workflows/ci.yml",
              ".github/workflows/integration.yml", "scripts/docs-only.sh", "docs/mcp-server/api.md",
              "sdk/typescript/package-lock.json", "cmd/quicbaas/frontend/package-lock.json",
              "build/docker/devcontainer/Dockerfile", "docker-compose.yml", "api/proto/x.proto",
              "newdir/x.go", "newdir/Makefile", "test/integration/x_test.go", "testdata/x.yaml"):
        check(matches(CODE, f), f"R1 CODE_PATTERN matches {f}")
        check(not matches(WEB, f) or f.startswith("sdk/javascript/"), f"R1 WEB_PATTERN leaves out {f}")

# R2: INTEGRATION_PATTERN.
if INTEG:
    for f in ("test/integration/x_test.go", "test/integration/docker-compose.integration.yml",
              "test/integration/Dockerfile", "pkg/server/server.go", "cmd/quicbaasd/main.go", "internal/x/x.go",
              "go.mod", "go.sum", "sdk/go/go.mod", "sdk/go/go.sum", "sdk/go/client.go", "Makefile", "Dockerfile",
              "docker-compose.yml", "scripts/docs-only.sh", ".github/workflows/ci.yml", "workflows/autonomous.yaml",
              "deployments/prometheus/alerts.yml", "build/docker/devcontainer/Dockerfile", "api/proto/x.proto",
              "examples/x/main.go", "newdir/x.go", "newdir/Makefile"):
        check(matches(INTEG, f), f"R2 INTEGRATION_PATTERN matches {f}")
    for f in ("docs/plan.md", "changelog.d/x.md", "README.md", "LICENSE", "assets/logo.svg", "examples/README.md",
              "sdk/typescript/src/x.ts", "sdk/typescript/package-lock.json", "sdk/javascript/package.json",
              "sidecar/npu-embedding/pyproject.toml"):
        check(not matches(INTEG, f), f"R2 INTEGRATION_PATTERN leaves out {f}")

DIFF = step_script(pre, "Is every changed file docs or markdown?")


def git(d, *a):
    subprocess.run(["git", "-C", d, *a], check=True, capture_output=True)


def scenario(files, event="pull_request", full="false", queue="true", code=r"\.go$|(^|/)go\.(mod|sum)$|^Makefile$",
             web=r"^sdk/javascript/", integ=r"^pkg/", bad_base=False):
    with tempfile.TemporaryDirectory() as d:
        git(d, "init", "-q", "-b", "main")
        git(d, "config", "user.email", "t@example.invalid")
        git(d, "config", "user.name", "t")
        git(d, "config", "commit.gpgsign", "false")
        os.makedirs(os.path.join(d, "scripts"))
        shutil.copy(DOCS_ONLY_SH, os.path.join(d, "scripts", "docs-only.sh"))
        for f in ("go.mod", "main.go", "README.md", "Makefile"):
            open(os.path.join(d, f), "w").write("base\n")
        git(d, "add", "-A")
        git(d, "commit", "-qm", "base")
        base = subprocess.run(["git", "-C", d, "rev-parse", "HEAD"], capture_output=True, text=True).stdout.strip()
        for f in files:
            p = os.path.join(d, f)
            os.makedirs(os.path.dirname(p) or d, exist_ok=True)
            open(p, "a").write("change\n")
        git(d, "add", "-A")
        git(d, "commit", "-qm", "head")
        out = os.path.join(d, "out")
        env = dict(os.environ, BASE_SHA=("0" * 40 if bad_base else base), EVENT=event,
                   CI_FULL_TIER=full, MERGE_QUEUE=queue, GITHUB_OUTPUT=out, CODE_PATTERN=code,
                   WEB_PATTERN=web, LINT_GATES_PATTERN=r"^scripts/", INTEGRATION_PATTERN=integ)
        r = subprocess.run(["bash", "-e", "-c", DIFF], cwd=d, env=env, capture_output=True, text=True)
        o = dict(l.split("=", 1) for l in open(out).read().split()) if os.path.exists(out) else {}
        return r.returncode, o


JS = ["sdk/javascript/package-lock.json"]
rc, o = scenario(JS)
check(rc == 0 and o.get("code_paths") == "false" and o.get("web_paths") == "true"
      and o.get("integration_paths") == "false" and o.get("docs_only") == "false",
      "C1 queue, lock file only: code_paths=false, web_paths=true, integration_paths=false")
if CODE and WEB:
    rc, o = scenario(JS, code=CODE, web=WEB)
    check(rc == 0 and o.get("code_paths") == "false" and o.get("web_paths") == "true",
          "C1 queue, lock file only, the repository's patterns: code_paths=false, web_paths=true")
rc, o = scenario(JS + ["pkg/a.go"])
check(rc == 0 and o.get("code_paths") == "true", "C2 queue, one Go file: code_paths=true")
for q in ("", "false", "TRUE"):
    rc, o = scenario(JS, queue=q)
    check(rc == 0 and o.get("code_paths") == "true" and o.get("web_paths") == "true",
          f"C3 CI_MERGE_QUEUE={q!r}: code_paths=true, web_paths=true")
rc, o = scenario(JS, code=".")
check(rc == 0 and o.get("code_paths") == "true", "C4 the pattern '.': code_paths=true")
rc, o = scenario(JS, code="")
check(rc == 0 and o.get("code_paths") == "true", "C5 an empty CODE_PATTERN: code_paths=true")
rc, o = scenario(JS, code="(")
check(rc == 0 and o.get("code_paths") == "true", "C6 a CODE_PATTERN grep refuses: code_paths=true")
rc, o = scenario(JS, bad_base=True)
check(rc != 0, "C7 an unreadable diff: the step fails")
for ev in ("push", "merge_group"):
    rc, o = scenario(JS, event=ev, full="true")
    check(rc == 0 and o.get("code_paths") == "true" and o.get("web_paths") == "true"
          and o.get("integration_paths") == "true", f"C8 {ev}: every scope true")
rc, o = scenario(["deploy/notes.txt"])
check(rc == 0 and o.get("code_paths") == "false" and o.get("web_paths") == "false",
      "C9 queue, a diff matching neither pattern: code_paths=false, web_paths=false")

rc, o = scenario(["docs/plan.md"], full="true")
check(rc == 0 and o.get("docs_only") == "true" and o.get("integration_paths") == "false",
      "F1 queue, ci:full, docs-only: docs_only=true, integration_paths=false")
rc, o = scenario(["pkg/a.go"], full="true")
check(rc == 0 and o.get("docs_only") == "false" and o.get("lint_gates") == "false" and o.get("integration_paths") == "true"
      and o.get("code_paths") == "true", "F2 queue, ci:full, pkg Go file: lint_gates=false, integration_paths=true")
rc, o = scenario(["cmd/a.go"], full="true")
check(rc == 0 and o.get("integration_paths") == "false", "F2 queue, ci:full, a file outside INTEGRATION_PATTERN: integration_paths=false")
rc, o = scenario(["pkg/a.go"], full="true", queue="")
check(rc == 0 and o.get("lint_gates") == "true" and o.get("code_paths") == "true",
      "F3 no queue, ci:full: lint_gates=true, code_paths=true (v1.41)")

if CODE and WEB and INTEG:
    own = dict(full="true", code=CODE, web=WEB, integ=INTEG)
    OUT = ["docs/plan.md", "sdk/typescript/src/x.ts"]
    rc, o = scenario(OUT, **own)
    check(rc == 0 and o.get("docs_only") == "false" and o.get("code_paths") == "true"
          and o.get("integration_paths") == "false", "F4 ci:full PR outside the pattern: integration_paths=false")
    for f in ("go.mod", "go.sum", "sdk/go/go.sum", "test/integration/x_test.go"):
        rc, o = scenario(OUT + [f], **own)
        check(rc == 0 and o.get("integration_paths") == "true", f"F4 ci:full PR with {f}: integration_paths=true")
    for ev in ("push", "merge_group"):
        rc, o = scenario(OUT, event=ev, **own)
        check(rc == 0 and o.get("integration_paths") == "true", f"F4 {ev} outside the pattern: integration_paths=true")

GATE = step_script(gate, "Fail closed on any non-success")


def run_gate(results, event, **kw):
    s = re.sub(r"\$\{\{ needs\.([\w-]+)\.result \}\}", lambda m: results.get(m.group(1), "success"), GATE)
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "FULL_TIER": "false", "NIGHTLY": "false",
           "DRAFT": "false", "SCHEDULE": "false", "SCHEDULE_GUARD": "run", "PROOF": "", "DOCS_ONLY": "false",
           "LINT_GATES_SEL": "true", "INTEGRATION_SEL": "true", "CODE_SEL": "true",
           "PULL": "true" if event == "pull_request" else "false",
           "DIFF_EVENT": "true" if event in ("pull_request", "merge_group") else "false",
           "QUEUE": "true" if event == "merge_group" else "false", "MQ_SKIP": "", "MQ_PROOF": ""}
    env.update(kw)
    r = subprocess.run(["bash", "-e", "-c", s], env=env, capture_output=True, text=True)
    return r.returncode, r.stdout + r.stderr


CODE_JOBS = {"unit": "skipped", "coverage": "skipped", "unit-pass": "skipped", "unit-passes": "skipped"}
base = {"integration": "skipped"}
rc, log = run_gate(dict(base, image="skipped", **CODE_JOBS), "pull_request", CODE_SEL="false", INTEGRATION_SEL="false")
check(rc == 0 and "SKIP unit (no changed file matches CODE_PATTERN" in log and "SKIP image (no changed file matches CODE_PATTERN" in log,
      "G1 PR, CODE_SEL false: skipped code jobs pass")
rc, log = run_gate(dict(base, lint="skipped", **CODE_JOBS), "pull_request", CODE_SEL="false", INTEGRATION_SEL="false")
check(rc != 0 and "FAIL lint (skipped)" in log, "G2 PR, CODE_SEL false: a skipped pr job fails")
rc, log = run_gate(dict(base, **CODE_JOBS), "merge_group", FULL_TIER="true", CODE_SEL="false")
check(rc != 0 and "FAIL unit (skipped)" in log, "G3 merge_group: CODE_SEL proves nothing")
rc, log = run_gate(dict(base, image="skipped", **dict(CODE_JOBS, **{"lint-gates": "skipped"})), "pull_request",
                   FULL_TIER="true", DOCS_ONLY="true", LINT_GATES_SEL="false", INTEGRATION_SEL="false")
check(rc == 0 and "SKIP integration (no changed file matches INTEGRATION_PATTERN" in log,
      "G4 ci:full PR under the queue, docs-only: a skipped Integration passes")
rc, log = run_gate(base, "pull_request", FULL_TIER="true", INTEGRATION_SEL="false")
check(rc == 0 and "SKIP integration (no changed file matches INTEGRATION_PATTERN" in log,
      "G5 ci:full PR, not docs-only, INTEGRATION_SEL false: a skipped Integration passes")
rc, log = run_gate(base, "merge_group", FULL_TIER="true", INTEGRATION_SEL="false")
check(rc != 0 and "FAIL integration (skipped)" in log, "G5 merge_group, INTEGRATION_SEL false: a skipped Integration fails")

print(f"ci-v184-tests: {len(FAILS)} failure(s)")
sys.exit(1 if FAILS else 0)
