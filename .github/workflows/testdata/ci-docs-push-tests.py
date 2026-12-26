"""ci.yml v1.87.0: a push to main that changes documentation only runs only the
docs checks (#4279).

  D   the preflight step `Is every changed file docs or markdown?`, read out of
      ci.yml and run under bash -e in a temporary git repository that holds
      this checkout's scripts/docs-only.sh. A docs-only push: docs_push=true,
      docs_only=true, lint_gates=false, integration_paths=false. One code
      file, an empty previous tip, another branch, merge_group: docs_push and
      docs_only false, lint_gates and integration_paths true. A docs-only pull
      request: docs_push=false.
  G   CI Gate's `Fail closed on any non-success`, run with its needs' results
      substituted. A docs-only push passes with preflight and lint alone; it
      fails when either is skipped, failed or cancelled and when any other job
      failed or was cancelled. On any other push a skipped job of class pr,
      code, scoped, once or selected fails.
  I   the wiring: the preflight output and the step's inputs, the three job
      conditions, the two Lint steps, no docs condition on `lint` itself, and
      every other job in CI Gate's needs skips on docs_only or lint_gates.
  P   one rule: DOCS_ONLY_PATTERN in ci.yml is the expression of
      scripts/docs-only.sh; signatures.yml, codeql.yml and toolchain-image.yml
      carry the same paths-ignore list, once, under push only; the expression
      and the list agree on a table of paths.

Run: python3 -I .github/workflows/testdata/ci-docs-push-tests.py
"""
import concurrent.futures
import os
import re
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
WORKFLOWS = os.path.dirname(HERE)
ROOT = os.path.dirname(os.path.dirname(WORKFLOWS))
DOCS_ONLY_SH = os.path.join(ROOT, "scripts", "docs-only.sh")
FAILS = []


def check(cond, msg, detail=""):
    print(("PASS " if cond else "FAIL ") + msg)
    if not cond:
        FAILS.append(msg)
        if detail:
            print("     " + str(detail).strip().replace("\n", "\n     "))


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read()


TEXT = read(os.path.join(WORKFLOWS, "ci.yml"))


def job_block(name):
    i = TEXT.find("\n  " + name + ":\n")
    if i < 0:
        sys.exit("FAIL no job " + name)
    m = re.compile(r"\n  [a-z][\w-]*:\n").search(TEXT, i + 1)
    return TEXT[i:m.start() if m else len(TEXT)]


def step_block(job, name):
    """The one step of a job with this name, up to the next step."""
    found = [s for s in re.split(r"\n(?=      - )", job) if s.startswith("      - name: " + name + "\n")]
    if len(found) != 1:
        sys.exit(f"FAIL {len(found)} steps named {name}")
    return found[0] + "\n"


def step_script(job, name):
    m = re.search(r"\n        run: \|\n((?:          [^\n]*\n|\n)*)", step_block(job, name))
    if not m:
        sys.exit("FAIL no script in step " + name)
    return "\n".join(line[10:] for line in m.group(1).splitlines()) + "\n"


def job_if(name):
    m = re.search(r"\n    if: \$\{\{(.*)\}\}", job_block(name))
    return m.group(1) if m else ""


def step_if(step):
    m = re.search(r"\n        if: \$\{\{(.*)\}\}", step)
    return m.group(1) if m else ""


PRE = job_block("preflight")
LINT = job_block("lint")
GATE_JOB = job_block("ci-gate")
DIFF = step_script(PRE, "Is every changed file docs or markdown?")
GATE = step_script(GATE_JOB, "Fail closed on any non-success")

# D: the diff step.


def git(d, *a):
    return subprocess.run(["git", "-C", d, *a], check=True, capture_output=True, text=True).stdout.strip()


def diff_step(files, event="push", ref="refs/heads/main", before=None):
    with tempfile.TemporaryDirectory() as d:
        git(d, "init", "-q", "-b", "main")
        for k, v in (("user.email", "t@example.invalid"), ("user.name", "t"), ("commit.gpgsign", "false")):
            git(d, "config", k, v)
        os.makedirs(os.path.join(d, "scripts"))
        shutil.copy(DOCS_ONLY_SH, os.path.join(d, "scripts", "docs-only.sh"))
        for f in ("go.mod", "main.go", "README.md"):
            with open(os.path.join(d, f), "w") as h:
                h.write("base\n")
        git(d, "add", "-A")
        git(d, "commit", "-qm", "base")
        base = git(d, "rev-parse", "HEAD")
        for f in files:
            p = os.path.join(d, f)
            os.makedirs(os.path.dirname(p), exist_ok=True)
            with open(p, "a") as h:
                h.write("change\n")
        git(d, "add", "-A")
        git(d, "commit", "-qm", "head")
        out = os.path.join(d, "out")
        pull = event == "pull_request"
        env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": d, "EVENT": event, "REF": ref,
               "BASE_SHA": base if pull else "",
               "BEFORE": before if before is not None else base if event == "push" else "",
               "CI_FULL_TIER": "false" if pull else "true", "MERGE_QUEUE": "true", "GITHUB_OUTPUT": out,
               "CODE_PATTERN": ".", "WEB_PATTERN": ".", "LINT_GATES_PATTERN": ".", "INTEGRATION_PATTERN": ".",
               "DOCS_ONLY_PATTERN": "", "CI_COMPONENTS": "", "CI_AFFECTED_ALL_PATTERN": ""}
        r = subprocess.run(["bash", "-e", "-c", DIFF], cwd=d, env=env, capture_output=True, text=True)
        o = dict(line.split("=", 1) for line in read(out).splitlines()) if os.path.exists(out) else {}
        return r.returncode, o, r.stdout + r.stderr


DOCS = ["docs/plan.md", "changelog.d/x.md", "README.md", "sdk/go/README.md"]
KEYS = ("docs_push", "docs_only", "lint_gates", "integration_paths")
SHORT = ("true", "true", "false", "false")
FULL = ("false", "false", "true", "true")
D_CASES = [
    ("D1 a docs-only push to main", SHORT, dict(files=DOCS)),
    ("D2 a push with one code file", FULL, dict(files=DOCS + ["pkg/a.go"])),
    ("D3 a docs-only push with an empty previous tip", FULL, dict(files=DOCS, before="")),
    ("D4 a docs-only push with a zero previous tip", FULL, dict(files=DOCS, before="0" * 40)),
    ("D5 a docs-only push to another branch", FULL, dict(files=DOCS, ref="refs/heads/x")),
    ("D6 a docs-only merge_group", FULL, dict(files=DOCS, event="merge_group", ref="refs/heads/gh-readonly-queue/main/pr-1-x")),
    ("D7 a docs-only pull request", ("false", "true", "true", "false"), dict(files=DOCS, event="pull_request", ref="refs/pull/1/merge")),
]

# G: CI Gate.
LINES = re.findall(r'^check ([\w-]+)\s+"\$\{\{ needs\.([\w-]+)\.result \}\}"\s+(\w+)$', GATE, re.M)
CLASS = {name: cls for name, _, cls in LINES}
NEEDS = re.search(r"\n    needs: \[([^\]]*)\]", GATE_JOB).group(1).split(", ")
# What a docs-only push to main leaves: preflight, template-tests and lint ran, the rest skipped.
RAN = ("preflight", "template-tests", "lint")


def run_gate(results, docs_push, **kw):
    script = re.sub(r"\$\{\{ needs\.([\w-]+)\.result \}\}", lambda m: results.get(m.group(1), "success"), GATE)
    on = "true" if docs_push else "false"
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "FULL_TIER": "true", "NIGHTLY": "false",
           "DRAFT": "false", "SCHEDULE": "false", "SCHEDULE_GUARD": "run", "PROOF": "", "DOCS_ONLY": on,
           "DOCS_PUSH": on, "LINT_GATES_SEL": "false" if docs_push else "true", "QUEUE": "false",
           "MQ_SKIP": "", "MQ_PROOF": "", "DIFF_EVENT": "false",
           "INTEGRATION_SEL": "false" if docs_push else "true", "CODE_SEL": "true", "GO_SEL": "true",
           "IT_NONE": "false", "SHARDS_NONE": "false", "PULL": "false", "TOOLCHAIN_HIT": "false",
           "RUNNER_DOCKER": '"ubuntu-latest"', "SERVER_URL": "https://github.com"}
    env.update(kw)
    r = subprocess.run(["bash", "-e", "-c", script], env=env, capture_output=True, text=True)
    return r.returncode, r.stdout + r.stderr


def docs_push_results(**changed):
    results = {job: "success" if job in RAN else "skipped" for job in NEEDS}
    results.update({k.replace("_", "-"): v for k, v in changed.items()})
    return results


# G cases: message, results, docs_push, whether the gate passes, a line of its log.
G_CASES = [("G1 docs-only push: preflight, template-tests and lint alone pass", docs_push_results(), True, True,
            "SKIP lint-vet (docs-only push to main: only the docs checks run)")]
for job in NEEDS:
    for result in ("skipped", "failure", "cancelled"):
        if result == "skipped" and job not in RAN:
            continue
        G_CASES.append((f"G2 docs-only push: {job} {result} fails", docs_push_results(**{job: result}), True, False,
                        f"FAIL {job} ({result})"))
for job in NEEDS:
    if CLASS.get(job) in ("pr", "code", "scoped", "once", "selected"):
        G_CASES.append((f"G3 any other push: {job} ({CLASS[job]}) skipped fails", {job: "skipped", "gitleaks": "skipped"},
                        False, False, f"FAIL {job} (skipped)"))
G_CASES.append(("G4 any other push: every job green passes", {"gitleaks": "skipped"}, False, True, "OK   unit"))

# Each case is its own processes, so they run a few at a time; the results
# print in order.
with concurrent.futures.ThreadPoolExecutor(max_workers=min(4, os.cpu_count() or 1)) as pool:
    d_runs = [pool.submit(diff_step, **kw) for _, _, kw in D_CASES]
    g_runs = [pool.submit(run_gate, results, docs_push) for _, results, docs_push, _, _ in G_CASES]
    for (msg, want, _), run in zip(D_CASES, d_runs):
        rc, o, log = run.result()
        got = tuple(o.get(k) for k in KEYS)
        check(rc == 0 and got == want, msg + ": " + ", ".join(f"{k}={v}" for k, v in zip(KEYS, want)), f"rc {rc}, got {got}\n{log}")
    check(sorted(NEEDS) == sorted(CLASS) and all(a == b for a, b, _ in LINES), "G0 CI Gate has one check line per job it needs",
          f"needs {sorted(NEEDS)}\nchecks {sorted(CLASS)}")
    check({"pr", "code", "scoped", "once", "selected"} <= set(CLASS.values()), "G0 every class under test has a job")
    for (msg, _, _, passes, line), run in zip(G_CASES, g_runs):
        rc, log = run.result()
        check((rc == 0) == passes and line in log, msg, f"rc {rc}\n{log}")

# I: the wiring.
NOT_PUSH = "needs.preflight.outputs.docs_push != 'true'"
check("\n      docs_push: ${{ steps.diff.outputs.docs_push }}" in PRE, "I1 preflight exports docs_push")
diff_block = step_block(PRE, "Is every changed file docs or markdown?")
for line in ("REF: ${{ github.ref }}", "BEFORE: ${{ github.event.before }}"):
    check("\n          " + line in diff_block, f"I2 the diff step reads {line}")
check("\n          fetch-depth: 0\n" in PRE, "I3 preflight's checkout has the full history")
# CUSTOMIZE (go-quicbaas, #4067): the two lint jobs carry the short pull request
# run's term too. It is `and`ed whole, in its parentheses, so only that exact
# term may hold an `||`.
SHORT_RUN = (" && (github.event_name != 'pull_request' || vars.CI_MERGE_QUEUE != 'true'"
             " || contains(github.event.pull_request.labels.*.name, 'ci:full'))")
for job, term in (("toolchain", ""), ("lint-secure-analyzer", SHORT_RUN), ("lint-vet", SHORT_RUN)):
    cond = job_if(job)
    check(f" && {NOT_PUSH}" in cond and term in cond and "||" not in cond.replace(term, "", 1),
          f"I4 {job} skips on a docs-only push", cond)
for step in ("Pull the toolchain image from the registry cache", "Build the toolchain image"):
    cond = step_if(step_block(LINT, step))
    check(NOT_PUSH in cond and "||" not in cond, f"I5 lint: `{step}` skips on a docs-only push")
check("docs" not in job_if("lint"), "I6 the job `lint` has no docs condition")
check("docs" not in step_if(step_block(LINT, "Releasability (private patterns)")), "I7 lint: the releasability gate has no docs condition")
check("DOCS_PUSH: ${{ needs.preflight.outputs.docs_push == 'true' }}" in GATE_JOB, "I8 CI Gate reads DOCS_PUSH")
for job in NEEDS:
    if job in RAN:
        continue
    cond = job_if(job)
    skips = any(term in cond for term in (NOT_PUSH, "needs.preflight.outputs.docs_only != 'true'",
                                          "needs.preflight.outputs.lint_gates != 'false'"))
    # gitleaks reads a diff: it runs on a pull request and in the merge queue.
    never = cond.strip().startswith("(github.event_name == 'pull_request' || github.event_name == 'merge_group') &&")
    check(skips or never, f"I9 {job} does not run on a docs-only push", cond)

# P: one rule of what documentation is.
m = re.search(r"\n  DOCS_ONLY_PATTERN: '([^'\n]*)'\n", TEXT)
pattern = m.group(1) if m else None
in_script = re.findall(r"'(\^\(docs/[^'\n]*)'", read(DOCS_ONLY_SH))
check(pattern is not None and in_script == [pattern], "P1 DOCS_ONLY_PATTERN is the one expression of scripts/docs-only.sh",
      f"ci.yml {pattern}\nscript {in_script}")
IGNORE = ["docs/**", "changelog.d/**", "*.md", "**/README.md"]
lists = []
for name in ("signatures.yml", "codeql.yml", "toolchain-image.yml"):
    lines = [line for line in read(os.path.join(WORKFLOWS, name)).splitlines() if not line.lstrip().startswith("#")]
    at = [i for i, line in enumerate(lines) if "paths-ignore" in line]
    # The trigger a key belongs to: the nearest line above at two spaces.
    owner = next((line for line in reversed(lines[:at[0]]) if re.match(r"  \S", line)), "") if at else ""
    check(len(at) == 1 and owner == "  push:", f"P2 {name}: one paths-ignore, under push", f"lines {at}, under {owner!r}")
    lists.append(re.findall(r"'([^']*)'", lines[at[0]]) if at else [])
    check(lists[-1] == IGNORE, f"P3 {name}: the list is the documentation rule", lists[-1])


def glob_match(glob, path):
    """A workflow path filter: ** crosses directories, * does not, **/ may be empty."""
    rx = ""
    for part in re.split(r"(\*\*/|\*\*|\*)", glob):
        rx += {"**/": "(?:.*/)?", "**": ".*", "*": "[^/]*"}.get(part, re.escape(part))
    return re.fullmatch(rx, path) is not None


for path, docs in (("docs/a.png", True), ("changelog.d/x.md", True), ("README.md", True), ("NOTES.md", True),
                   ("sdk/go/README.md", True), ("sdk/go/NOTES.md", False), ("pkg/a/prompt.md", False), ("main.go", False)):
    by_rule = subprocess.run(["grep", "-qE", "--", pattern or ""], input=path + "\n", text=True).returncode == 0
    by_list = all(any(glob_match(g, path) for g in ignore) for ignore in lists)
    by_any = any(any(glob_match(g, path) for g in ignore) for ignore in lists)
    check(by_rule == by_list == by_any == docs, f"P4 {path}: documentation={docs} by the expression and by the lists",
          f"expression {by_rule}, lists all {by_list}, any {by_any}")

print(f"ci-docs-push-tests: {len(FAILS)} failure(s)")
sys.exit(1 if FAILS else 0)
