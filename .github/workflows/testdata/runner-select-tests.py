"""runner-select-tests.py -- runs ci.yml's preflight step `Balanced runner
pool (ruling 1137)` (ci-template v1.54, Tenant Agent ruling 1137, which
replaces the hosted first rule of rulings 999 and 1024) against a fake
Actions API and asserts the runs-on JSON it outputs.

The code under test is read out of ci.yml, not copied: the `run: |` block of
the step named `Balanced runner pool (ruling 1137)`, found exactly once or
the test stops with FATAL (exit 9). It runs under `bash --noprofile --norc
-eo pipefail`, as the runner runs a step, with a fake `curl` first on PATH
that answers from canned replies; nothing reaches the network. The fake
also fails a case whose curl command line carries the token.

  A. Balance: H hosted, S1 bigdisk and S2 bigdisk-docker jobs (in progress
     plus queued, this run's jobs not counted) against HS=CI_HOSTED_SHARE,
     C1=CI_SELF_HOSTED_BIGDISK and C2=CI_SELF_HOSTED_BIGDISK_DOCKER; hosted
     use H/HS against self-hosted use max(S1/C1, S2/C2), by
     cross-multiplication, and a tie goes self-hosted. Completed jobs, jobs with
     no runner label and other self-hosted labels do not count; a hosted job
     never counts as self-hosted.
  B. Full pools: one full sends the run to the other (the self-hosted pool
     is full when S1 >= C1 or S2 >= C2, each alone); both full takes the
     shorter queue (bigdisk and bigdisk-docker queued together), and equal
     queues go self-hosted.
  C. No silent pick: C1 or C2 unset, 0 or not a whole number gives hosted
     with a ::warning and no call; HS unset, 0 or not a number gives a ::warning and
     HS=12; a reply that is not 200, no total_count, more than 1000
     entries, or a job list that cannot be counted gives hosted with a
     ::warning. A list short of its total is a lower bound (v1.59): it is
     counted and the choice still made, with a ::notice naming the
     shortfall (C8, C9, C12, C13).
  D. Off github.com: no call, the default output, the forge labels kept.
  E. ci-template v1.52 (kept): a pull request whose head repository is not
     this repository (a fork, or one since deleted) gets the hosted default
     with a ::notice and no call, even when self-hosted would win; a
     same-repository pull request and a push still balance.
  F. go-quicbaas #2427: the Dells' runner image refuses every event but a
     push to refs/heads/main and a same-repository pull_request, so
     workflow_dispatch, schedule, pull_request_target, a push to another
     ref and any other event get the hosted default with a ::notice naming
     why and no call; a push to main and a same-repository pull_request
     still balance.
  G. #2427: integration.yml's preflight carries the step verbatim; its run
     block and env equal ci.yml's.
  O. ci-template v1.62 overflow: a public repository whose oldest queued
     bigdisk or bigdisk-docker job waited more than WAIT_LIMIT (600 s) goes
     hosted when the hosted pool has a free slot, even where self-hosted
     would win on use; a shorter wait, a private repository (or none read),
     a full hosted pool, and old jobs that are in progress rather than
     queued keep the v1.60 choice.
  M. ci-template v1.63: a push to main with CI_MAIN_RUNNER_LABEL and
     CI_MAIN_RUNNER_LABEL_DOCKER both set and valid takes those runners with
     no count and no call; either empty balances silently, an invalid one
     balances with a ::warning; no other event reads them.
  P. ci-template v1.64: unless CI_RUNNER_POOL is `balanced`, every event
     takes the hosted default with a ::notice and no call; under `balanced`
     A to M hold, and a merge_group event goes hosted by the #2427 refusal.
  Q. ci-template v1.67: on a push to main, CI_QUEUE_RUNNER_LABEL is added to
     every self-hosted list (the main-only lists included); unset or empty
     adds nothing, an invalid value adds nothing with a ::warning, and a
     pull request, a hosted selection and a merge_group run (hosted here by
     the #2427 refusal) never take it.

Run: python3 -I software/templates/github-actions/testdata/runner-select-tests.py
"""
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import time

HERE = pathlib.Path(__file__).resolve().parent
WORKFLOW = HERE.parent / "ci.yml"
STEP = "      - name: Balanced runner pool (ruling 1137)\n"
TOKEN = "<fake-token-0123456789>"
FAILS = 0
HOSTED = '"ubuntu-latest"'


def fatal(msg):
    print(f"FATAL: {msg}")
    sys.exit(9)


def script(workflow=WORKFLOW):
    text = workflow.read_text()
    if text.count(STEP) != 1:
        fatal(f"the step `Balanced runner pool (ruling 1137)` is not in {workflow.name} exactly once")
    rest = text.split(STEP, 1)[1].split("\n")
    out, inside = [], False
    for line in rest:
        if not inside:
            if line == "        run: |":
                inside = True
            elif line.startswith("      - "):
                break
            continue
        if line.strip() and not line.startswith(" " * 10):
            break
        out.append(line[10:])
    if not out:
        fatal("the step's run block is not found")
    return "\n".join(out) + "\n"


SCRIPT = script()

FAKE_CURL = r'''#!/usr/bin/env python3
import json, os, sys
args = sys.argv[1:]
if any(os.environ["FAKE_TOKEN"] in a for a in args):
    print("token on the curl command line", file=sys.stderr)
    sys.exit(97)
out = args[args.index("-o") + 1]
url = args[-1]
with open(os.environ["FAKE_LOG"], "a") as f:
    f.write(url + "\n")
for key, code, body in json.load(open(os.environ["FAKE_RESP"])):
    if key in url:
        with open(out, "w") as f:
            f.write(body)
        sys.stdout.write(str(code))
        sys.exit(0)
with open(out, "w") as f:
    f.write('{"message":"Not Found"}')
sys.stdout.write("404")
'''


def iso(age):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - age))


def jobj(run, status, labels, age=5):
    return {"run_id": run, "status": status, "labels": labels, "created_at": iso(age), "started_at": iso(age)}


def runs(*ids, total=None):
    return json.dumps({"total_count": len(ids) if total is None else total, "workflow_runs": [{"id": i} for i in ids]})


def jobs(*js, total=None):
    return json.dumps({"total_count": len(js) if total is None else total, "jobs": list(js)})


def run(resp, server="https://github.com", hs="10", c1="10", c2="10", event="push", head="", ref="refs/heads/main", private="false",
        pool="balanced", ml="", mld="", ql=None):
    with tempfile.TemporaryDirectory() as d:
        d = pathlib.Path(d)
        (d / "bin").mkdir()
        curl = d / "bin" / "curl"
        curl.write_text(FAKE_CURL)
        curl.chmod(0o755)
        (d / "resp.json").write_text(json.dumps(resp))
        (d / "out").write_text("")
        (d / "log").write_text("")
        (d / "tmp").mkdir()
        (d / "step.sh").write_text(SCRIPT)
        env = {
            "PATH": f"{d / 'bin'}:{os.environ.get('PATH', '/usr/bin:/bin')}",
            "FAKE_RESP": str(d / "resp.json"), "FAKE_LOG": str(d / "log"), "FAKE_TOKEN": TOKEN,
            "GITHUB_OUTPUT": str(d / "out"), "RUNNER_TEMP": str(d / "tmp"),
            "SERVER": server, "API": "https://api.github.com/repos/o/r/actions", "RUN_ID": "100",
            "JOB_TOKEN": TOKEN, "HS": hs, "C1": c1, "C2": c2,
            "EVENT": event, "HEAD_REPO": head, "REPO": "o/r", "REF": ref,
            "PRIVATE": private, "WAIT_LIMIT": "600",
            "POOL": pool, "ML": ml, "MLD": mld,
        }
        if ql is not None:
            env["QL"] = ql
        p = subprocess.run(["bash", "--noprofile", "--norc", "-eo", "pipefail", str(d / "step.sh")],
                           env=env, capture_output=True, text=True, timeout=60)
        outs = dict(l.split("=", 1) for l in (d / "out").read_text().splitlines() if "=" in l)
        return p.returncode, p.stdout + p.stderr, outs, (d / "log").read_text().splitlines()


def case(label, resp, runner, docker, want=(), not_want=(), calls=None, **kw):
    global FAILS
    rc, out, outs, log = run(resp, **kw)
    ok = (rc == 0 and outs.get("runner") == runner and outs.get("runner_docker") == docker
          and all(w in out for w in want) and not any(w in out for w in not_want)
          and (calls is None or len(log) == calls) and TOKEN not in out)
    print(f"{'PASS' if ok else 'FAIL'}: {label}")
    if not ok:
        FAILS += 1
        print(f"  exit {rc}; outputs {outs}; wanted runner={runner} runner_docker={docker}; calls {len(log)}")
        print("  " + out.replace("\n", "\n  "))


U = ["ubuntu-latest"]
SH = ["self-hosted", "linux", "x64", "bigdisk-docker"]


SELF = '["self-hosted","linux","x64","bigdisk"]'
SELF_D = '["self-hosted","linux","x64","bigdisk-docker"]'
B1 = ["self-hosted", "linux", "x64", "bigdisk"]


def pool(h=0, hq=0, s1=0, s1q=0, s2=0, s2q=0, extra=()):
    """Run 101 holds h hosted in progress and hq queued, s1/s1q bigdisk and
    s2/s2q bigdisk-docker; run 100 (this run) is listed but its jobs are
    never read (the fake answers 404 for them)."""
    js = ([jobj(101, "in_progress", U) for _ in range(h)] + [jobj(101, "queued", U) for _ in range(hq)]
          + [jobj(101, "in_progress", B1) for _ in range(s1)] + [jobj(101, "queued", B1) for _ in range(s1q)]
          + [jobj(101, "in_progress", SH) for _ in range(s2)] + [jobj(101, "queued", SH) for _ in range(s2q)]
          + list(extra))
    return [["runs?status=queued", 200, runs()], ["runs?status=in_progress", 200, runs(100, 101)],
            ["runs/101/jobs", 200, jobs(*js)]]


# A. balance (HS, C1, C2 default to 10)
case("A1 hosted use lower: hosted",
     pool(h=2, s1=5), HOSTED, HOSTED,
     ["hosted 2 of CI_HOSTED_SHARE=10", "bigdisk 5 of CI_SELF_HOSTED_BIGDISK=10", "bigdisk-docker 0 of CI_SELF_HOSTED_BIGDISK_DOCKER=10"], ["::warning::"])
case("A2 self-hosted use lower: self-hosted",
     pool(h=5, s1=2, s2=2), SELF, SELF_D, ["::notice::", "run on the Dells"], ["::warning::"])
case("A3 equal use: self-hosted",
     pool(h=3, s2=3), SELF, SELF_D, ["use hosted 3/10, bigdisk 0/10, bigdisk-docker 3/10"])
case("A4 equal use by cross-multiplication (2/10 against 4/20): self-hosted",
     pool(h=2, s1=4), SELF, SELF_D, c1="20")
case("A5 self-hosted use is the larger kind: S2/C2 3/6 against hosted 4/20 goes hosted",
     pool(h=4, s1=0, s2=3), HOSTED, HOSTED, hs="20", c2="6")
case("A6 both kinds below hosted use: 9/20 hosted against 1/6 and 1/6 goes self-hosted",
     pool(h=9, s1=1, s2=1), SELF, SELF_D, hs="20", c1="6", c2="6")
case("A7 one kind ties hosted use: self-hosted (1/10 hosted, bigdisk 1/10)",
     pool(h=1, s1=1, s2=0), SELF, SELF_D)
case("A8 nothing in flight: self-hosted (a tie at 0)",
     pool(), SELF, SELF_D, ["hosted 0 of", "bigdisk 0 of", "bigdisk-docker 0 of"])
case("A9 queued jobs count with in-progress ones",
     pool(h=1, hq=3, s1=1, s1q=1, s2q=1), SELF, SELF_D, ["hosted 4 of", "(3 queued)", "bigdisk 2 of", "bigdisk-docker 1 of", "(2 self-hosted queued)"])
case("A10 hosted jobs never count as self-hosted; completed, unlabelled and other self-hosted labels do not count",
     pool(h=1, extra=[jobj(101, "completed", SH) for _ in range(30)] + [jobj(101, "in_progress", []) for _ in range(5)]
          + [jobj(101, "in_progress", ["self-hosted", "linux", "x64", "release"])]
          + [jobj(101, "in_progress", ["self-hosted", "ubuntu-latest"])]),
     SELF, SELF_D, ["hosted 1 of", "bigdisk 0 of", "bigdisk-docker 0 of"])
case("A11 a job on bigdisk-docker counts as S2 only",
     pool(h=5, extra=[jobj(101, "in_progress", ["self-hosted", "bigdisk", "bigdisk-docker"])]),
     SELF, SELF_D, ["bigdisk 0 of", "bigdisk-docker 1 of"])
case("A12 this run's jobs are not read or counted",
     pool(h=1) + [["runs/100/jobs", 200, jobs(*[jobj(100, "in_progress", SH) for _ in range(50)])]],
     SELF, SELF_D, ["bigdisk-docker 0 of"])
case("A13 a run listed as queued and as in progress is read once",
     [["runs?status=queued", 200, runs(101)], ["runs?status=in_progress", 200, runs(100, 101)],
      ["runs/101/jobs", 200, jobs(*[jobj(101, "in_progress", U) for _ in range(3)])]],
     SELF, SELF_D, ["hosted 3 of"], calls=3)
case("A14 a second page is read",
     [["runs?status=queued", 200, runs()],
      ["runs?status=in_progress&per_page=100&page=1", 200, runs(100, total=2)],
      ["runs?status=in_progress&per_page=100&page=2", 200, runs(101, total=2)],
      ["runs/101/jobs", 200, jobs(*[jobj(101, "in_progress", U) for _ in range(4)])]],
     SELF, SELF_D, ["hosted 4 of"])

# B. full pools
case("B1 hosted full, self-hosted free: self-hosted",
     pool(h=10, s1=9, s2=9), SELF, SELF_D, ["the hosted pool is full (10 of 10)"])
case("B2 self-hosted full, hosted free: hosted",
     pool(h=9, s1=10, s2=10), HOSTED, HOSTED, ["the self-hosted pool is full"])
case("B3 only bigdisk full (C1): self-hosted full, hosted",
     pool(h=9, s1=2, s2=0), HOSTED, HOSTED, ["the self-hosted pool is full (bigdisk 2 of 2, bigdisk-docker 0 of 10)"], c1="2")
case("B4 only bigdisk-docker full (C2): self-hosted full, hosted",
     pool(h=9, s1=0, s2=3), HOSTED, HOSTED, ["the self-hosted pool is full (bigdisk 0 of 10, bigdisk-docker 3 of 3)"], c2="3")
case("B5 both full, self-hosted queue shorter: self-hosted",
     pool(h=6, hq=4, s1=9, s1q=1), SELF, SELF_D, ["both pools full: hosted 4 queued, self-hosted 1 queued"])
case("B6 both full, hosted queue shorter: hosted",
     pool(h=10, hq=1, s1=5, s2=8, s2q=2), HOSTED, HOSTED, ["both pools full: hosted 1 queued, self-hosted 2 queued"])
case("B7 both full, the self-hosted queue counts both kinds",
     pool(h=9, hq=1, s1=8, s1q=1, s2=9, s2q=1), HOSTED, HOSTED, ["hosted 1 queued, self-hosted 2 queued"])
case("B8 both full, equal queues: self-hosted",
     pool(h=12, s1=12), SELF, SELF_D, ["both pools full: hosted 0 queued, self-hosted 0 queued"])

# C. no silent pick
for var, kw in (("CI_SELF_HOSTED_BIGDISK", "c1"), ("CI_SELF_HOSTED_BIGDISK_DOCKER", "c2")):
    for label, v in (("unset", ""), ("0", "0"), ("not a number", "ten"), ("negative", "-3"), ("00", "00"), ("a decimal", "1.5")):
        case(f"C1 {var} {label}: hosted, with a warning, no call",
             pool(h=10), HOSTED, HOSTED, ["::warning::", f"{var}='{v}'"], calls=0, **{kw: v})
case("C2 a value 08 reads as 8, not octal",
     pool(h=5, s1=1), SELF, SELF_D, ["CI_SELF_HOSTED_BIGDISK=8"], c1="08")
for label, hs in (("unset", ""), ("0", "0"), ("not a number", "x12")):
    case(f"C3 CI_HOSTED_SHARE {label}: a warning and HS=12",
         pool(h=11, s1=1), SELF, SELF_D, ["::warning::", "CI_HOSTED_SHARE", "HS=12", "hosted 11 of CI_HOSTED_SHARE=12"], hs=hs)
case("C4 CI_HOSTED_SHARE unset: 12 hosted jobs fill the hosted pool",
     pool(h=12, s1=9), SELF, SELF_D, ["the hosted pool is full (12 of 12)"], hs="")
case("C5 a 403 on the run list: hosted, with a warning naming why",
     [["runs?status=queued", 403, '{"message":"Resource not accessible by integration"}']],
     HOSTED, HOSTED, ["::warning::runner selection: the Actions API gave no complete run list", "403", "ubuntu-latest"])
case("C6 a 500 on a job list: hosted, with a warning",
     pool(h=1)[:2] + [["runs/101/jobs", 500, "{}"]], HOSTED, HOSTED, ["::warning::", "no complete job list", "500"])
case("C7 a 200 with no total_count: hosted, with a warning",
     [["runs?status=queued", 200, '{"workflow_runs":[]}']], HOSTED, HOSTED, ["::warning::", "no total_count"])
# C8, C9, C12, C13 (v1.59): a list short of its total_count is a lower
# bound, counted and still chosen from, with a notice; never hosted for it.
case("C8 a run list short of its total: a lower bound, still chosen (self-hosted), with a notice",
     [["runs?status=queued", 200, runs()],
      ["runs?status=in_progress&per_page=100&page=1", 200, runs(101, total=5)],
      ["runs?status=in_progress&per_page=100&page=2", 200, runs(total=5)],
      ["runs/101/jobs", 200, jobs(*[jobj(101, "in_progress", U) for _ in range(9)])]],
     SELF, SELF_D, ["::notice::", "1 of 5 entries", "lower bound", "hosted 9 of CI_HOSTED_SHARE=10"], ["::warning::"])
case("C9 a job list short of its total: a lower bound, still chosen (self-hosted), with a notice",
     pool(h=1)[:2] + [["runs/101/jobs?filter=latest&per_page=100&page=1", 200, jobs(jobj(101, "in_progress", U), total=4)],
                      ["runs/101/jobs?filter=latest&per_page=100&page=2", 200, jobs(total=4)]],
     SELF, SELF_D, ["::notice::", "runs/101/jobs?filter=latest: 1 of 4 entries", "lower bound"], ["::warning::"])
case("C12 go-qrdb #1680: runs?status=queued gives 1 of 2 entries, hosted full: self-hosted",
     [["runs?status=queued&per_page=100&page=1", 200, runs(101, total=2)],
      ["runs?status=queued&per_page=100&page=2", 200, runs(total=2)],
      ["runs?status=in_progress", 200, runs(100)],
      ["runs/101/jobs", 200, jobs(*[jobj(101, "queued", U) for _ in range(10)])]],
     SELF, SELF_D, ["::notice::", "runs?status=queued: 1 of 2 entries", "the hosted pool is full (10 of 10)"],
     ["::warning::", "no complete run list"])
case("C13 a short list where hosted use is the lower: hosted, with the notice and no warning",
     [["runs?status=queued&per_page=100&page=1", 200, runs(101, total=2)],
      ["runs?status=queued&per_page=100&page=2", 200, runs(total=2)],
      ["runs?status=in_progress", 200, runs(100)],
      ["runs/101/jobs", 200, jobs(jobj(101, "in_progress", U), *[jobj(101, "in_progress", B1) for _ in range(5)])]],
     HOSTED, HOSTED, ["::notice::", "1 of 2 entries", "hosted 1 of CI_HOSTED_SHARE=10"], ["::warning::"])
case("C10 a job list that is not a list of objects: hosted, with a warning",
     pool(h=1)[:2] + [["runs/101/jobs", 200, '{"total_count":1,"jobs":[7]}']],
     HOSTED, HOSTED, ["::warning::", "could not be counted"])
case("C11 a route the API does not answer (404): hosted, with a warning",
     [], HOSTED, HOSTED, ["::warning::", "404"])

# D. off github.com
case("D1 Gitea: no call, the default output",
     [], HOSTED, HOSTED, ["not github.com"], ["::warning::"], calls=0, server="https://forge.example")
case("D2 Gitea with the self-hosted variables unset: no call, no warning",
     [], HOSTED, HOSTED, ["not github.com"], ["::warning::"], calls=0, server="https://forge.example", c1="", c2="")

# E. a fork's pull request (v1.52, kept)
WIN = pool(h=9)
case("E1 a fork's pull request where self-hosted would win: hosted, no call",
     WIN, HOSTED, HOSTED, ["::notice::", "a fork", "ci-template v1.52"], ["::warning::"], calls=0,
     event="pull_request", head="fork/r")
case("E2 a pull request whose head repository is gone: hosted, no call",
     WIN, HOSTED, HOSTED, ["a fork"], calls=0, event="pull_request", head="")
case("E3 a fork under pull_request_target: hosted, no call",
     WIN, HOSTED, HOSTED, ["a fork"], calls=0, event="pull_request_target", head="fork/r")
case("E4 a same-repository pull request still balances",
     WIN, SELF, SELF_D, ["::notice::", "run on the Dells"], ["a fork"], event="pull_request", head="o/r")
case("E5 a push still balances",
     WIN, SELF, SELF_D, ["run on the Dells"], ["a fork"])
case("E6 off github.com a fork keeps the forge labels: no call, no fork notice",
     [], HOSTED, HOSTED, ["not github.com"], ["a fork"], calls=0, server="gitea", event="pull_request", head="fork/r")

# F. #2427: the Dells' runner image refuses every event but a push to main
# and a same-repository pull_request, so every other event goes hosted with
# a ::notice naming why, and no call, even where self-hosted would win.
REFUSED = "which the Dells' runner image refuses"
case("F1 workflow_dispatch on main: hosted, no call",
     WIN, HOSTED, HOSTED, ["::notice::", "a workflow_dispatch event", REFUSED, "#2427"], ["::warning::"], calls=0,
     event="workflow_dispatch")
case("F2 a push to a ref other than main: hosted, no call",
     WIN, HOSTED, HOSTED, ["::notice::", "a push to refs/heads/feature, not to refs/heads/main", REFUSED], ["::warning::"],
     calls=0, ref="refs/heads/feature")
case("F3 a push of a tag: hosted, no call",
     WIN, HOSTED, HOSTED, ["a push to refs/tags/v1.0.0", REFUSED], ["::warning::"], calls=0, ref="refs/tags/v1.0.0")
case("F4 a same-repository pull_request_target: hosted, no call",
     WIN, HOSTED, HOSTED, ["::notice::", "a pull_request_target event", REFUSED], ["::warning::", "a fork"], calls=0,
     event="pull_request_target", head="o/r", ref="refs/heads/main")
case("F5 a schedule run: hosted, no call",
     WIN, HOSTED, HOSTED, ["a schedule event", REFUSED], ["::warning::"], calls=0, event="schedule")
case("F6 any other event: hosted, no call",
     WIN, HOSTED, HOSTED, ["a merge_group event", REFUSED], ["::warning::"], calls=0, event="merge_group")
case("F7 a push to main still balances",
     WIN, SELF, SELF_D, ["run on the Dells"], [REFUSED, "a fork"], ref="refs/heads/main")
case("F8 a same-repository pull_request still balances",
     WIN, SELF, SELF_D, ["run on the Dells"], [REFUSED, "a fork"], event="pull_request", head="o/r",
     ref="refs/pull/7/merge")
case("F9 the C1 check still runs for a push to main: hosted with a warning",
     WIN, HOSTED, HOSTED, ["::warning::", "CI_SELF_HOSTED_BIGDISK=''"], [REFUSED], calls=0, c1="")
case("F10 off github.com a workflow_dispatch keeps the forge labels: no call, no refusal notice",
     [], HOSTED, HOSTED, ["not github.com"], [REFUSED], calls=0, server="gitea", event="workflow_dispatch")

# G. #2427: integration.yml's preflight carries this step verbatim.
INTEGRATION = HERE.parent / "integration.yml"
ok = script(INTEGRATION) == SCRIPT
print(f"{'PASS' if ok else 'FAIL'}: G1 integration.yml's `Balanced runner pool (ruling 1137)` run block equals ci.yml's")
FAILS += 0 if ok else 1


def step_env(workflow):
    lines = workflow.read_text().split(STEP, 1)[1].split("\n")
    env, inside = [], False
    for line in lines:
        if line == "        env:":
            inside = True
            continue
        if inside and not line.startswith(" " * 10):
            break
        if inside:
            env.append(line)
    return env


ok = step_env(INTEGRATION) == step_env(WORKFLOW) and any(l.strip() == "REF: ${{ github.ref }}" for l in step_env(WORKFLOW))
print(f"{'PASS' if ok else 'FAIL'}: G2 the two copies read the same env, REF from github.ref included")
FAILS += 0 if ok else 1

# O. v1.62 overflow: base pool(h=5, s2=2) picks self-hosted on use.
OLD_D = [jobj(101, "queued", SH, age=900)]
OLD_1 = [jobj(101, "queued", B1, age=900)]
case("O1 public, a bigdisk-docker job queued 900 s, hosted 5 of 10: hosted",
     pool(h=5, s2=2, extra=OLD_D), HOSTED, HOSTED,
     ["overflow: the oldest queued self-hosted job waited past 600s", "bigdisk-docker 9", "(5 of 10)", "ci-template v1.62"], ["::warning::"])
case("O2 public, a bigdisk job queued 900 s: hosted",
     pool(h=5, s2=2, extra=OLD_1), HOSTED, HOSTED, ["overflow:", "oldest queued bigdisk 9"])
case("O3 public, the oldest queued job waited 500 s: self-hosted",
     pool(h=5, s2=2, extra=[jobj(101, "queued", SH, age=500)]), SELF, SELF_D, ["run on the Dells"], ["overflow:"])
case("O4 private repository, 900 s wait: self-hosted (no spend)",
     pool(h=5, s2=2, extra=OLD_D), SELF, SELF_D, ["run on the Dells"], ["overflow:"], private="true")
case("O5 visibility not read (PRIVATE empty), 900 s wait: self-hosted",
     pool(h=5, s2=2, extra=OLD_D), SELF, SELF_D, ["run on the Dells"], ["overflow:"], private="")
case("O6 hosted full (10 of 10), 900 s wait: self-hosted",
     pool(h=10, s2=2, extra=OLD_D), SELF, SELF_D, ["the hosted pool is full (10 of 10)"], ["overflow:"])
case("O7 an old in-progress self-hosted job is no wait: self-hosted",
     pool(h=5, s2=1, extra=[jobj(101, "in_progress", SH, age=3600)]), SELF, SELF_D, ["oldest queued bigdisk 0s, bigdisk-docker 0s"], ["overflow:"])
case("O8 an old queued hosted job is no self-hosted wait: self-hosted",
     pool(h=5, s2=2, extra=[jobj(101, "queued", U, age=3600)]), SELF, SELF_D, ["bigdisk-docker 0s"], ["overflow:"])
case("O9 a created_at with fractional seconds is read",
     pool(h=5, s2=2, extra=[dict(jobj(101, "queued", SH), created_at=iso(900)[:-1] + ".250Z")]), HOSTED, HOSTED, ["overflow:"])

# M. v1.63: a push to main with CI_MAIN_RUNNER_LABEL (ML) and
# CI_MAIN_RUNNER_LABEL_DOCKER (MLD) both set and valid takes the main-only
# runners, with no count and no call; otherwise the v1.62 balance.
MAIN_ONLY = "main-only runners"
case("M1 a push to main with ML and MLD set: the main-only runners, no call",
     WIN, '["self-hosted","linux","x64","main-a"]', '["self-hosted","linux","x64","main-b"]',
     ["::notice::", MAIN_ONLY, "ci-template v1.63"], ["::warning::"], calls=0, ml="main-a", mld="main-b")
case("M2 a push to main with MLD empty: the v1.62 balance, silently",
     WIN, SELF, SELF_D, ["run on the Dells"], [MAIN_ONLY, "::warning::"], ml="main-a")
case("M3 a push to main with ML empty: the v1.62 balance, silently",
     WIN, SELF, SELF_D, ["run on the Dells"], [MAIN_ONLY, "::warning::"], mld="main-b")
case("M4 an invalid ML: the v1.62 balance with a ::warning naming it",
     WIN, SELF, SELF_D, ["::warning::", "CI_MAIN_RUNNER_LABEL='Main_A' is not a runner label", "run on the Dells"],
     [MAIN_ONLY + ", which"], ml="Main_A", mld="main-b")
case("M5 an invalid MLD is shown with no shell or workflow syntax",
     WIN, SELF, SELF_D, ["CI_MAIN_RUNNER_LABEL_DOCKER='x??y?' is not a runner label"], ["$(y)"],
     ml="main-a", mld="x$(y)")
case("M6 a same-repository pull_request never reads ML and MLD",
     WIN, SELF, SELF_D, ["run on the Dells"], [MAIN_ONLY, "::warning::"], event="pull_request", head="o/r",
     ref="refs/pull/7/merge", ml="main-a", mld="main-b")
case("M7 a push to another ref with ML and MLD set: refused, hosted, no call",
     WIN, HOSTED, HOSTED, [REFUSED], [MAIN_ONLY], calls=0, ref="refs/heads/feature", ml="main-a", mld="main-b")

# P. v1.64: every event takes the hosted default with a ::notice and no call
# unless CI_RUNNER_POOL (POOL) is `balanced`, which keeps A to M above.
V164 = "ci-template v1.64; CI_RUNNER_POOL=balanced restores the self-hosted balance"
for p in ("", "hosted", "Balanced"):
    case(f"P1 POOL={p!r}: a push to main takes the hosted default, no call",
         WIN, HOSTED, HOSTED, ["::notice::", V164], ["::warning::", REFUSED, MAIN_ONLY], calls=0, pool=p)
    case(f"P2 POOL={p!r}: a same-repository pull_request takes the hosted default, no call",
         WIN, HOSTED, HOSTED, ["::notice::", V164], ["::warning::", REFUSED, "a fork"], calls=0, pool=p,
         event="pull_request", head="o/r", ref="refs/pull/7/merge")
    case(f"P3 POOL={p!r}: the main-only labels are not read",
         WIN, HOSTED, HOSTED, [V164], [MAIN_ONLY], calls=0, pool=p, ml="main-a", mld="main-b")
    case(f"P4 POOL={p!r}: an unset C1 gives no warning",
         WIN, HOSTED, HOSTED, [V164], ["::warning::"], calls=0, pool=p, c1="")
case("P5 POOL=balanced: a push to main balances",
     WIN, SELF, SELF_D, ["run on the Dells"], [V164])
case("P6 POOL=balanced: a merge_group event goes hosted by the #2427 refusal, no call",
     WIN, HOSTED, HOSTED, ["a merge_group event", REFUSED, "#2427"], [V164, "::warning::"], calls=0,
     event="merge_group", ref="refs/heads/gh-readonly-queue/main/pr-7-abc")
case("P7 off github.com the forge labels hold whatever POOL is",
     [], HOSTED, HOSTED, ["not github.com"], [V164], calls=0, server="gitea", pool="")

# Q. v1.67 (Tenant Agent order 2026-12-01 19:03Z): CI_QUEUE_RUNNER_LABEL is
# added to every self-hosted list on a push to main; a merge_group run stays
# hosted here (#2427), so it never takes it; unset or empty changes nothing;
# a pull request never takes it.
V67 = "ci-template v1.67"
QREF = "refs/heads/gh-readonly-queue/main/pr-1-0123456789abcdef0123456789abcdef01234567"
QSELF = '["self-hosted","linux","x64","bigdisk","merge-queue"]'
QSELF_D = '["self-hosted","linux","x64","bigdisk-docker","merge-queue"]'
case("Q1 push to main, CI_QUEUE_RUNNER_LABEL set: both self-hosted lists take it, with a notice",
     WIN, QSELF, QSELF_D, ["::notice::", "a push to main run", "runner label merge-queue", V67], ["::warning::"], ql="merge-queue")
case("Q2 push to main, CI_QUEUE_RUNNER_LABEL unset: unchanged",
     WIN, SELF, SELF_D, ["run on the Dells"], [V67])
case("Q3 push to main, CI_QUEUE_RUNNER_LABEL empty: unchanged",
     WIN, SELF, SELF_D, ["run on the Dells"], [V67], ql="")
case("Q4 merge_group, label set: hosted by the #2427 refusal, no label",
     WIN, HOSTED, HOSTED, ["a merge_group event", REFUSED], [V67, "merge-queue"], calls=0,
     event="merge_group", ref=QREF, ql="merge-queue")
case("Q5 same-repository pull request, label set: never taken",
     WIN, SELF, SELF_D, ["run on the Dells"], [V67, "merge-queue"], event="pull_request", head="o/r",
     ref="refs/pull/7/merge", ql="merge-queue")
case("Q6 push to main, label set, hosted by the balance: hosted, no label, no notice",
     pool(h=2, s1=5), HOSTED, HOSTED, [], [V67, "merge-queue"], ql="merge-queue")
case("Q7 push to main, label set, CI_RUNNER_POOL unset: hosted, no label",
     WIN, HOSTED, HOSTED, [], [V67, "merge-queue"], calls=0, pool="", ql="merge-queue")
case("Q8 push to main with the main-only labels and the queue label: each main list takes it",
     WIN, '["self-hosted","linux","x64","main-a","merge-queue"]', '["self-hosted","linux","x64","main-b","merge-queue"]',
     [MAIN_ONLY, "runner label merge-queue"], calls=0, ml="main-a", mld="main-b", ql="merge-queue")
case("Q9 push to main, an invalid CI_QUEUE_RUNNER_LABEL: unchanged, with a warning",
     WIN, SELF, SELF_D, ["::warning::", "CI_QUEUE_RUNNER_LABEL='bad?x' is not a runner label", V67],
     ["also takes the runner label"], ql='bad"x')
case("Q10 a fork's pull request, label set: hosted, no label",
     WIN, HOSTED, HOSTED, ["a fork"], [V67, "merge-queue"], calls=0, event="pull_request", head="f/r",
     ref="refs/pull/7/merge", ql="merge-queue")
case("Q11 off github.com, label set: no selection, no label",
     [], HOSTED, HOSTED, ["not github.com"], [V67], calls=0, server="gitea", ql="merge-queue")

print(f"{'ALL PASS' if not FAILS else f'{FAILS} FAILED'}")
sys.exit(1 if FAILS else 0)
