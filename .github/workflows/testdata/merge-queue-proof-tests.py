"""ci.yml merge queue proof (ci-template v1.80 part (3), #3022), adapted from
the template's testdata/merge-queue-proof-tests.py for go-quicbaas: the
repository's proven jobs are lint, image, integration-image (v1.85.0), unit,
coverage, unit-pass, unit-passes, lint-gates and integration (its shards). The template's gitleaks,
template-harness, row and soak jobs are not in this ci.yml, so its Q0 lines
for them, G2 and L1-L3 are not taken.

The preflight step `Tested tree and merge queue proof (v1.80)` runs under
bash in a temporary git repository with a fake curl on PATH that answers by
URL; CI Gate's `Fail closed on any non-success` runs under bash with its
`${{ }}` results filled in.

  Q0   the shape: preflight has checks: read and exports tree, mq_skip and
       mq_proof; each proven job skips on its own `,<key>,` in mq_skip; every
       MQ_PROOF_JOBS key is a CI Gate check line and in its needs.
  Q1   a pull_request run prints the tested-tree notice and makes no call.
  Q2   a merge_group run, one green PR run of the same tree: every job that
       succeeded there is listed, mq_proof is its id.
  Q3   a job skipped or failed in the PR run (integration on a PR without
       ci:full, one integration shard) is not listed.
  Q4-Q9 as the template's.
  Q10  the unit prefixes are disjoint: a skipped -race shard unlists unit
       only, and a skipped unit-pass leg unlists unit-pass only.
  S1-S4 (#4067) with the workflow's MQ_SCOPE_JOBS: a short pull request run
       proves no queue job, nor unit without coverage, nor a scoped image; a
       ci:full run proves every key.
  G1   CI Gate on merge_group: a job skipped and listed in mq_skip passes;
       a job skipped and not listed fails.
  G3   mq_skip without mq_proof, or on a pull_request run, proves nothing.
  G4   every proven job skipped and listed passes the gate on merge_group.
  G5   integration-test-image, which has no proof key, passes skipped on
       merge_group only when integration-image and integration are both
       proven (its own if: term).

Run: python3 -I .github/workflows/testdata/merge-queue-proof-tests.py [ci.yml]
"""
import json
import os
import re
import stat
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
CI = sys.argv[1] if len(sys.argv) > 1 else os.path.join(os.path.dirname(HERE), "ci.yml")
TEXT = open(CI).read()
FAILS = []


def check(cond, msg):
    print(("ok   " if cond else "FAIL ") + msg)
    if not cond:
        FAILS.append(msg)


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


def step_env(text, name, key):
    i = text.find("      - name: " + name + "\n")
    m = re.search(r"\n          " + re.escape(key) + r": \|\n((?:            [^\n]*\n)+)", text[i:])
    return "\n".join(line[12:] for line in m.group(1).splitlines()) + "\n"


# Q0: shape.
pre = job_block("preflight")
check("      checks: read" in pre, "Q0 preflight has checks: read")
for o in ("tree", "mq_skip", "mq_proof"):
    check(f"      {o}: ${{{{ steps.tree.outputs.{o} }}}}" in pre, f"Q0 preflight exports {o}")
KEYS = ("lint", "image", "integration-image", "unit", "coverage", "unit-pass", "unit-passes", "lint-gates", "integration")
# ci-template v1.85.0: integration-image skips only when both it and
# integration were proven (integration takes its image).
SKIP = {"integration-image": "!(contains(needs.preflight.outputs.mq_skip, ',integration-image,') && contains(needs.preflight.outputs.mq_skip, ',integration,'))"}
for key in KEYS:
    b = job_block(key)
    iff = re.search(r"\n    if: \$\{\{(.*)\}\}", b)
    check(iff is not None and SKIP.get(key, f"!contains(needs.preflight.outputs.mq_skip, ',{key},')") in iff.group(1),
          f"Q0 {key} skips on ',{key},' in mq_skip")
gate = job_block("ci-gate")
needs = re.search(r"needs: \[([^\]]*)\]", gate)
gate_needs = [s.strip() for s in needs[1].split(",")] if needs else []
TREE_STEP = "Tested tree and merge queue proof (v1.80)"
SCRIPT = step_script(pre, TREE_STEP)
PROOF_JOBS = step_env(pre, TREE_STEP, "MQ_PROOF_JOBS")
SCOPE_JOBS = step_env(pre, TREE_STEP, "MQ_SCOPE_JOBS")
PROOF_KEYS = [l.split("=", 1)[0] for l in PROOF_JOBS.splitlines() if l]
check(sorted(PROOF_KEYS) == sorted(KEYS), f"Q0 MQ_PROOF_JOBS lists exactly {KEYS} (got {PROOF_KEYS})")
for key in PROOF_KEYS:
    check(key in gate_needs and re.search(r"\n +check " + re.escape(key) + r" +\"", gate) is not None,
          f"Q0 CI Gate needs and checks {key}")


FAKE_CURL = r"""#!/bin/bash
out= url=
while [ $# -gt 0 ]; do
  case "$1" in -o) out=$2; shift 2;; -H|-w|--max-time) shift 2;; -*) shift;; *) url=$1; shift;; esac
done
echo "$url" >> "$FAKE_DIR/urls"
case "$url" in
  */pulls/*) f="$FAKE_DIR/pr";;
  */actions/workflows/ci.yml/runs\?*) f="$FAKE_DIR/runs";;
  */actions/runs/*/jobs\?*) id=${url%/jobs\?*}; id=${id##*/}; f="$FAKE_DIR/jobs.$id";;
  */check-runs/*/annotations\?*) id=${url%/annotations\?*}; id=${id##*/}; f="$FAKE_DIR/ann.$id";;
  *) f=/nonexistent;;
esac
if [ ! -f "$f" ]; then printf 404; exit 0; fi
head -1 "$f" | tr -d '\n'; tail -n +2 "$f" > "${out:-/dev/null}"
"""

HEAD = "b" * 40
UNIT_SHARDS = ["Unit tests -race (shard 1)", "Unit tests -race (shard 2)"]
UNIT_PASSES = ["Unit tests [checks]", "Unit tests [test-sdk-go]"]
INTEG = ["Integration [integration image] (cli)", "Integration [integration image] (iam)"]
ALL_GREEN = ["Preflight [changed files, schedule guard, architecture gates]", "Lint [lint, build tags]",
             "Devcontainer image [build, SDK tests]", "Integration image [build once, hand to the jobs]"] + UNIT_SHARDS + ["Coverage gate [merged unit shards]"] + \
            UNIT_PASSES + ["Unit tests [checks, Go SDK, tag passes, tooling]", "Lint Gates [toolchain image]", "CI Gate"]
ALL_KEYS = ",lint,image,integration-image,unit,coverage,unit-pass,unit-passes,lint-gates,"


def git(d, *a):
    return subprocess.run(["git", "-C", d, *a], check=True, capture_output=True, text=True).stdout.strip()


def repo(d):
    git(d, "init", "-q", "-b", "main")
    git(d, "config", "user.email", "t@example.invalid")
    git(d, "config", "user.name", "t")
    open(os.path.join(d, "a.txt"), "w").write("a\n")
    git(d, "add", "-A")
    git(d, "commit", "-qm", "a")
    return git(d, "rev-parse", "HEAD^{tree}")


def run_tree(event="merge_group", server="https://github.com", ref="refs/heads/gh-readonly-queue/main/pr-7-" + "c" * 40,
             pr_code=200, runs=None, jobs=None, ann=None, tree_override=None, scope_jobs=None):
    """runs: (code, [run dicts]); jobs: {id: (code, [(name, conclusion, job id)])};
    ann: {job id: (code, [(title, message)])}; a message 'TREE' is this repo's tree."""
    with tempfile.TemporaryDirectory() as d:
        w = os.path.join(d, "w")
        os.mkdir(w)
        tree = repo(w)
        bindir = os.path.join(d, "bin")
        os.mkdir(bindir)
        p = os.path.join(bindir, "curl")
        open(p, "w").write(FAKE_CURL)
        os.chmod(p, stat.S_IRWXU)
        open(os.path.join(d, "pr"), "w").write(f"{pr_code}\n{json.dumps({'head': {'sha': HEAD}})}\n")
        if runs is not None:
            open(os.path.join(d, "runs"), "w").write(f"{runs[0]}\n{json.dumps({'workflow_runs': runs[1]})}\n")
        for i, (code, js) in (jobs or {}).items():
            open(os.path.join(d, f"jobs.{i}"), "w").write(
                f"{code}\n{json.dumps({'jobs': [{'name': n, 'conclusion': c, 'id': j} for n, c, j in js]})}\n")
        for i, (code, an) in (ann or {}).items():
            body = [{"title": t, "message": (tree_override or tree) if m == "TREE" else m} for t, m in an]
            open(os.path.join(d, f"ann.{i}"), "w").write(f"{code}\n{json.dumps(body)}\n")
        out = os.path.join(d, "output")
        open(out, "w").close()
        env = {"PATH": bindir + ":" + os.environ.get("PATH", "/usr/bin:/bin"),
               "FAKE_DIR": d, "RUNNER_TEMP": d, "GITHUB_OUTPUT": out, "EVENT": event, "SERVER": server,
               "MQ_REF": ref, "GH_RUNS_API": "https://api.github.com/repos/o/r/actions/workflows/ci.yml/runs",
               "GH_REPO_API": "https://api.github.com/repos/o/r", "JOB_TOKEN": "placeholder",
               "MQ_PROOF_JOBS": PROOF_JOBS}
        if scope_jobs is not None:
            env["MQ_SCOPE_JOBS"] = scope_jobs
        r = subprocess.run(["bash", "-c", SCRIPT], cwd=w, env=env, capture_output=True, text=True)
        o = dict(l.split("=", 1) for l in open(out).read().splitlines() if "=" in l)
        urls = open(os.path.join(d, "urls")).read().split() if os.path.exists(os.path.join(d, "urls")) else []
    return r.returncode, o, r.stdout + r.stderr, urls, tree


def prun(i, sha=HEAD):
    return {"id": i, "event": "pull_request", "head_sha": sha, "conclusion": "success"}


def jobs_of(names, overrides=None, pre_id=900):
    overrides = overrides or {}
    out = []
    for k, n in enumerate(names):
        jid = pre_id if n.startswith("Preflight [") else pre_id + 1 + k
        out.append((n, overrides.get(n, "success"), jid))
    return out


# Q1
rc, o, log, urls, tree = run_tree(event="pull_request")
check(rc == 0 and f"::notice title=tested-tree::{tree}" in log and not urls and o.get("tree") == tree,
      "Q1 pull_request: tested-tree notice, tree output, no API call")

# Q2
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]), jobs={11: (200, jobs_of(ALL_GREEN + INTEG))},
                                  ann={900: (200, [("tested-tree", "TREE")])})
check(rc == 0 and o.get("mq_proof") == "11" and o.get("mq_skip") == ALL_KEYS.rstrip(",") + ",integration,",
      f"Q2 green PR run of the same tree proves its jobs (got {o.get('mq_skip')!r}, {o.get('mq_proof')!r})")

# Q3
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]),
                                  jobs={11: (200, jobs_of(ALL_GREEN + ["Integration [integration image]"],
                                                          {"Integration [integration image]": "skipped",
                                                           "Lint Gates [toolchain image]": "skipped"}))},
                                  ann={900: (200, [("tested-tree", "TREE")])})
check(o.get("mq_proof") == "11" and ",integration," not in o.get("mq_skip", "") and ",lint-gates," not in o.get("mq_skip", "")
      and ",lint," in o.get("mq_skip", ""), "Q3 a job skipped in the PR run is not listed")
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]),
                                  jobs={11: (200, jobs_of(ALL_GREEN + INTEG, {INTEG[1]: "skipped"}))},
                                  ann={900: (200, [("tested-tree", "TREE")])})
check(o.get("mq_proof") == "11" and ",integration," not in o.get("mq_skip", ""), "Q3 one integration shard skipped: integration is not listed")

# Q4
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]), jobs={11: (200, jobs_of(ALL_GREEN))},
                                  ann={900: (200, [("tested-tree", "TREE")])}, tree_override="d" * 40)
check(rc == 0 and o.get("mq_skip") == "" and o.get("mq_proof") == "", "Q4 another tree: no proof")

# Q5
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]), jobs={11: (200, jobs_of(ALL_GREEN, {"CI Gate": "failure"}))},
                                  ann={900: (200, [("tested-tree", "TREE")])})
check(o.get("mq_skip") == "" and o.get("mq_proof") == "", "Q5 CI Gate not success: no proof")

# Q6: run 12 (newest) records another tree, run 11 this tree.
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11), prun(12)]),
                                  jobs={11: (200, jobs_of(ALL_GREEN, pre_id=900)), 12: (200, jobs_of(ALL_GREEN, pre_id=800))},
                                  ann={900: (200, [("tested-tree", "TREE")]), 800: (200, [("tested-tree", "e" * 40)])})
check(o.get("mq_proof") == "11" and any("/runs/12/jobs" in u for u in urls), "Q6 the newest proving run is found, others passed over")

# Q7
rc, o, log, urls, tree = run_tree(runs=(500, []))
check(rc == 0 and o.get("mq_skip") == "" and o.get("mq_proof") == "" and "::warning::" in log, "Q7 a failed read: no proof, a warning")
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]), jobs={11: (200, jobs_of(ALL_GREEN))}, ann={900: (500, [])})
check(o.get("mq_skip") == "" and o.get("mq_proof") == "" and "::warning::" in log, "Q7 a failed annotation read: no proof, a warning")

# Q8
rc, o, log, urls, tree = run_tree(ref="refs/heads/main")
check(o.get("mq_skip") == "" and o.get("mq_proof") == "" and not urls, "Q8 a head ref with no PR: no proof, no call")
rc, o, log, urls, tree = run_tree(server="https://forge.example.invalid")
check(o.get("mq_skip") == "" and o.get("mq_proof") == "" and not urls, "Q8 off github.com: no proof, no call")

# Q9
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]), jobs={11: (200, jobs_of(ALL_GREEN))},
                                  ann={900: (200, [("tested-tree", "TREE"), ("tested-tree", "TREE")])})
check(o.get("mq_skip") == "" and o.get("mq_proof") == "", "Q9 two tested-tree annotations: no proof")

# Q10
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]), jobs={11: (200, jobs_of(ALL_GREEN, {UNIT_SHARDS[0]: "skipped"}))},
                                  ann={900: (200, [("tested-tree", "TREE")])})
s = o.get("mq_skip", "")
check(",unit," not in s and ",unit-pass," in s and ",unit-passes," in s and ",coverage," in s,
      f"Q10 a skipped -race shard unlists unit only (got {s!r})")
rc, o, log, urls, tree = run_tree(runs=(200, [prun(11)]), jobs={11: (200, jobs_of(ALL_GREEN, {UNIT_PASSES[0]: "skipped"}))},
                                  ann={900: (200, [("tested-tree", "TREE")])})
s = o.get("mq_skip", "")
check(",unit," in s and ",unit-pass," not in s and ",unit-passes," in s, f"Q10 a skipped unit-pass leg unlists unit-pass only (got {s!r})")

# S (#4067): the short pull request run, with the workflow's MQ_SCOPE_JOBS.
SHARDS = "Integration shards [toolchain image]"
IMAGE = "Devcontainer image [build, SDK tests]"
COVERAGE = "Coverage gate [merged unit shards]"
SHORT_SKIPPED = ["Lint secure-analyzer (unit tag sets)", "Lint go vet, analyzer integration and self-test", COVERAGE,
                 "Unit tests [${{ matrix.pass }}]", "Unit tests [checks, Go SDK, tag passes, tooling]",
                 "Lint Gates [toolchain image]", SHARDS, "Integration image [build once, hand to the jobs]",
                 "Integration test-runner image [build once, hand to the jobs]", "Integration [selected shards] (${{ matrix.shard }})",
                 "Container runtime integration"]


def run_scope(names, skipped=(), scoped=()):
    """The proof of a PR run whose every job annotated ci-scope, `scoped` or full."""
    js = jobs_of(names, {n: "skipped" for n in skipped})
    ann = {jid: (200, [("ci-scope", "scoped a selection" if n in scoped else "full every package")]) for n, _, jid in js}
    ann[900] = (200, [("tested-tree", "TREE")])
    _, o, _, _, _ = run_tree(runs=(200, [prun(11)]), jobs={11: (200, js)}, ann=ann, scope_jobs=SCOPE_JOBS)
    return o.get("mq_proof"), o.get("mq_skip", "")


FULL = ALL_GREEN + [SHARDS] + INTEG
SHORT = [n for n in FULL if n not in SHORT_SKIPPED + UNIT_PASSES + INTEG] + SHORT_SKIPPED
proof, s = run_scope(SHORT, skipped=SHORT_SKIPPED, scoped=[IMAGE])
check(proof == "11" and s == ",lint,", f"S1 a short run proves none of its skipped queue jobs, nor unit, nor image (got {s!r})")
proof, s = run_scope(FULL, skipped=[COVERAGE])
check(proof == "11" and ",unit," not in s and ",coverage," not in s and ",unit-pass," in s,
      f"S2 unit green with coverage skipped proves neither (got {s!r})")
proof, s = run_scope(FULL, scoped=[IMAGE])
check(proof == "11" and ",image," not in s and ",unit," in s, f"S3 an image run annotated scoped is not proven (got {s!r})")
proof, s = run_scope(FULL)
check(proof == "11" and s == "," + ",".join(PROOF_KEYS) + ",", f"S4 a ci:full run proves every key (got {s!r})")

# G: CI Gate.
GATE = step_script(gate, "Fail closed on any non-success")


def run_gate(results, event, mq_skip="", mq_proof=""):
    s = re.sub(r"\$\{\{ needs\.([\w-]+)\.result \}\}", lambda m: results.get(m.group(1), "success"), GATE)
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "FULL_TIER": "true", "NIGHTLY": "false",
           "DRAFT": "false", "SCHEDULE": "false", "SCHEDULE_GUARD": "run", "PROOF": "", "DOCS_ONLY": "false",
           "LINT_GATES_SEL": "true",
           "QUEUE": "true" if event == "merge_group" else "false", "MQ_SKIP": mq_skip, "MQ_PROOF": mq_proof}
    r = subprocess.run(["bash", "-e", "-c", s], env=env, capture_output=True, text=True)
    return r.returncode, r.stdout + r.stderr


check("${{" not in re.sub(r"\$\{\{ needs\.([\w-]+)\.result \}\}", "", GATE), "G0 the gate script reads only env and needs results")
rc, log = run_gate(dict(lint="skipped", image="skipped"), "merge_group", ",lint,image,", "11")
check(rc == 0 and "SKIP lint (tree tested by pull_request run 11)" in log, "G1 merge_group: listed skips pass")
rc, log = run_gate(dict(lint="skipped", image="skipped"), "merge_group", ",lint,", "11")
check(rc != 0 and "FAIL image (skipped)" in log, "G1 merge_group: an unlisted skip fails")
rc, log = run_gate(dict(lint="skipped"), "merge_group", ",lint,", "")
check(rc != 0 and "FAIL lint (skipped)" in log, "G3 mq_skip without mq_proof proves nothing")
rc, log = run_gate(dict(lint="skipped"), "pull_request", ",lint,", "11")
check(rc != 0 and "FAIL lint (skipped)" in log, "G3 mq_skip on a pull_request run proves nothing")
rc, log = run_gate({k: "skipped" for k in KEYS}, "merge_group", ALL_KEYS.rstrip(",") + ",integration,", "11")
check(rc == 0 and all(f"SKIP {k} (tree tested by pull_request run 11)" in log for k in KEYS), "G4 every proven job skipped and listed passes")
rc, log = run_gate(dict(unit="skipped", coverage="skipped"), "merge_group", ",unit-pass,unit-passes,", "11")
check(rc != 0 and "FAIL unit (skipped)" in log and "FAIL coverage (skipped)" in log, "G4 ',unit-pass,' does not prove unit")
rc, log = run_gate(dict(integration="failure"), "merge_group", ",integration,", "11")
check(rc != 0 and "FAIL integration (failure)" in log, "G4 a proven job that ran and failed still fails")
rc, log = run_gate(dict({k: "skipped" for k in KEYS}, **{"integration-test-image": "skipped"}), "merge_group", ALL_KEYS.rstrip(",") + ",integration,", "11")
check(rc == 0 and "SKIP integration-test-image (tree tested by pull_request run 11)" in log,
      "G5 integration-test-image skipped with integration-image and integration proven passes")
rc, log = run_gate({"integration-test-image": "skipped"}, "merge_group", ",integration-image,", "11")
check(rc != 0 and "FAIL integration-test-image (skipped)" in log, "G5 integration-test-image skipped with integration unproven fails")
rc, log = run_gate({"integration-test-image": "skipped"}, "pull_request", ",integration-image,integration,", "11")
check(rc != 0 and "FAIL integration-test-image (skipped)" in log, "G5 integration-test-image skipped on a pull_request run fails")

print(f"merge-queue-proof-tests: {len(FAILS)} failure(s)")
sys.exit(1 if FAILS else 0)
