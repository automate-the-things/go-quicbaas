"""runner-select-tests.py -- runs ci.yml's preflight step `Balanced runner
pool (ruling 1137)` (ci-template v1.54, Tenant Agent ruling 1137; v1.85.2,
hosted first, self-hosted takes the overflow; v1.86.1, which replaces the
v1.86.0 rule: under CI_RUNNER_POOL=balanced an unset, 0 or non-integer
CI_HOSTED_SHARE, CI_SELF_HOSTED_BIGDISK or CI_SELF_HOSTED_BIGDISK_DOCKER fails
preflight, and a hosted backlog at the share, with the self-hosted pools under
their caps and nothing of this repository queued there, sends the run
self-hosted) against a fake
Actions API and asserts the runs-on JSON it outputs.

The code under test is read out of ci.yml, not copied: the `run: |` block of
the step named `Balanced runner pool (ruling 1137)`, found exactly once or
the test stops with FATAL (exit 9). It runs under `bash --noprofile --norc
-eo pipefail`, as the runner runs a step, with a fake `curl` first on PATH
that answers from canned replies; nothing reaches the network. The fake
also fails a case whose curl command line carries the token.

  A. Hosted first (ci-template v1.85.2, ruling 1914; here with v1.86.1):
     H hosted, S1 bigdisk and S2 bigdisk-docker jobs against
     HS=CI_HOSTED_SHARE, C1, C2; the run goes hosted while H < HS. The Dells
     are full when S1 >= C1, when S2 plus this run's RUN_D bigdisk-docker
     jobs passes C2, or when any self-hosted job of this repository is
     queued. The v1.54 use-ratio balance is gone.
  B. Full pools: one full sends the run to the other; both full takes the
     shorter queue, equal queues self-hosted.
  C. No silent pick: under `balanced`, C1, C2 or HS unset, 0 or not a whole
     number fails preflight with an ::error:: and no call (v1.86.1; before,
     hosted with a ::warning, or HS=12); an API read that fails gives hosted
     with a ::warning; a short list is a lower bound (v1.59).
  D. Off github.com: no call, the default output, the forge labels kept.
  E. ci-template v1.52 (kept): a pull request whose head repository is not
     this repository (a fork, or one since deleted) gets the hosted default
     with a ::notice and no call, even when self-hosted would win; a
     same-repository pull request and a push still balance.
  F. go-quicbaas #2427: the Dells' runner image refuses every event but a
     push to refs/heads/main, a same-repository pull_request and, on the
     merge queue runners alone, a merge queue run (#4279, part Q), so
     workflow_dispatch, schedule, pull_request_target, a push to another
     ref and any other event get the hosted default with a ::notice naming
     why and no call; a push to main and a same-repository pull_request
     still balance.
  G. #2427: integration.yml's preflight carries the step verbatim; its run
     block and env equal ci.yml's.
  O, W. ci-template v1.79 two-way overflow (the v1.62 WAIT_LIMIT branch is
     gone): a public repository's queued self-hosted job older than OW (90 s)
     with no hosted backlog sends the run hosted; v1.86.1 (owner order
     12-11): a hosted job queued past OW at the hosted share, with the
     self-hosted pools under their caps and nothing queued there, sends it
     self-hosted.
  M. ci-template v1.63: a push to main with CI_MAIN_RUNNER_LABEL and
     CI_MAIN_RUNNER_LABEL_DOCKER both set and valid takes those runners with
     no count and no call; either empty balances silently, an invalid one
     balances with a ::warning; no other event reads them.
  P. ci-template v1.86.1 (owner order 12-11, ruling 1959): CI_RUNNER_POOL
     is hosted, self-hosted or balanced; any other value, unset included,
     fails preflight with an ::error::, no output and no call. hosted and
     self-hosted make no count; #2427's refusal holds under every value, for
     a merge_group run without a valid CI_QUEUE_RUNNER_LABEL too.
  Q. ci-template v1.82, #4279: a merge_group run on a merge queue ref with
     CI_QUEUE_RUNNER_LABEL valid is placed by CI_RUNNER_POOL as a
     same-repository pull request, and each self-hosted list gets that label
     after its pool label, with a ::notice. Without a valid label, or on
     another ref, it is hosted with a ::notice and no call. A push to main
     (main-only lists included), a pull request and a hosted selection never
     take the label, and no other refused event is placed by it.
  R. ci-template v1.88.0 (#4279): with CI_PR_RUNNER_LABEL set, a self-hosted
     list of a pull request or of a push to main gets that label after its
     pool label, with a ::notice. Unset or empty changes nothing; an invalid
     value is not used, with one ::warning. A merge_group run, a hosted
     selection and the main-only lists never take it.
  S. ci-template v1.89.0 (#4279): under balanced, a merge_group run with a
     valid CI_QUEUE_RUNNER_LABEL takes the merge queue runners first, whatever
     the hosted share, the caps and the other events' self-hosted jobs say.
     Hosted is the overflow, only when a job that asks for the queue label has
     waited past OW and longer than the oldest queued hosted job. No label, or
     another event: unchanged. #4316: such a runner has no shellcheck, so
     preflight installs the pinned release before the step that needs it,
     and fails on a wrong digest or a failed download.

Run: python3 -I software/templates/github-actions/testdata/runner-select-tests.py
"""
import hashlib
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tarfile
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
        pool="balanced", ml="", mld="", ql=None, pl=None, run_d="5"):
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
            "PRIVATE": private, "OW": "90", "RUN_D": run_d,
            "ML": ml, "MLD": mld,
        }
        if pool is not None:
            env["POOL"] = pool
        if ql is not None:
            env["QL"] = ql
        if pl is not None:
            env["PL"] = pl
        p = subprocess.run(["bash", "--noprofile", "--norc", "-eo", "pipefail", str(d / "step.sh")],
                           env=env, capture_output=True, text=True, timeout=60)
        outs = dict(l.split("=", 1) for l in (d / "out").read_text().splitlines() if "=" in l)
        return p.returncode, p.stdout + p.stderr, outs, (d / "log").read_text().splitlines()


def case(label, resp, runner, docker, want=(), not_want=(), calls=None, rc_want=0, **kw):
    """runner and docker None with rc_want 1: the step fails and outputs nothing (v1.86.1)."""
    global FAILS
    rc, out, outs, log = run(resp, **kw)
    ok = (rc == rc_want and outs.get("runner") == runner and outs.get("runner_docker") == docker
          and all((w.search(out) if isinstance(w, re.Pattern) else w in out) for w in want)
          and not any(w in out for w in not_want)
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


# A. hosted first (v1.85.2, ruling 1914; HS, C1, C2 default to 10, RUN_D to 5)
HF = "hosted first (ruling 1914)"
case("A1 hosted below its share: hosted",
     pool(h=2, s1=5), HOSTED, HOSTED,
     ["hosted 2 of CI_HOSTED_SHARE=10", "bigdisk 5 of CI_SELF_HOSTED_BIGDISK=10", "bigdisk-docker 0 of CI_SELF_HOSTED_BIGDISK_DOCKER=10", HF], ["::warning::"])
case("A2 self-hosted use lower, hosted below its share: hosted (the v1.54 balance picked self-hosted)",
     pool(h=5, s1=2, s2=2), HOSTED, HOSTED, [HF], ["::warning::", "run on the Dells"])
case("A3 an idle repository (nothing in flight): hosted, never the v1.54 tie at 0",
     pool(), HOSTED, HOSTED, ["hosted 0 of", "bigdisk 0 of", "bigdisk-docker 0 of", HF])
case("A4 idle on the Dells, its one self-hosted job waiting for a shared unit, hosted at its share: hosted",
     pool(h=10, s2q=1), HOSTED, HOSTED, ["both pools full: hosted 0 queued, self-hosted 1 queued"])
case("A5 idle on the Dells, its self-hosted job waiting, hosted below its share: hosted",
     pool(h=3, s1q=1), HOSTED, HOSTED, ["the self-hosted pool is full", "1 self-hosted queued"])
case("A6 this run's bigdisk-docker jobs count against C2 (6 + 5 of 10): the Dells are full",
     pool(h=4, s2=6), HOSTED, HOSTED, ["bigdisk-docker 6 and this run's 5 of 10"])
case("A7 this run's jobs fit (5 + 5 of 10), hosted at its share: self-hosted",
     pool(h=10, s2=5), SELF, SELF_D, ["the hosted pool is full (10 of 10)", "run on the Dells"])
case("A8 RUN_D unset reads as 1",
     pool(h=4, s2=9), HOSTED, HOSTED, ["bigdisk-docker 9 of CI_SELF_HOSTED_BIGDISK_DOCKER=10", HF], run_d="")
case("A9 queued jobs count with in-progress ones",
     pool(h=1, hq=3, s1=1, s1q=1, s2q=1), HOSTED, HOSTED, ["hosted 4 of", "(3 queued)", "bigdisk 2 of", "bigdisk-docker 1 of", "(2 self-hosted queued)"])
case("A10 hosted jobs never count as self-hosted; completed, unlabelled and other self-hosted labels do not count",
     pool(h=10, extra=[jobj(101, "completed", SH) for _ in range(30)] + [jobj(101, "in_progress", []) for _ in range(5)]
          + [jobj(101, "in_progress", ["self-hosted", "linux", "x64", "release"])]
          + [jobj(101, "in_progress", ["self-hosted", "ubuntu-latest"])]),
     SELF, SELF_D, ["hosted 10 of", "bigdisk 0 of", "bigdisk-docker 0 of"])
case("A11 a job on bigdisk-docker counts as S2 only",
     pool(h=10, extra=[jobj(101, "in_progress", ["self-hosted", "bigdisk", "bigdisk-docker"])]),
     SELF, SELF_D, ["bigdisk 0 of", "bigdisk-docker 1 of"])
case("A12 this run's jobs are not read or counted",
     pool(h=10) + [["runs/100/jobs", 200, jobs(*[jobj(100, "in_progress", SH) for _ in range(50)])]],
     SELF, SELF_D, ["bigdisk-docker 0 of"])
case("A13 a run listed as queued and as in progress is read once",
     [["runs?status=queued", 200, runs(101)], ["runs?status=in_progress", 200, runs(100, 101)],
      ["runs/101/jobs", 200, jobs(*[jobj(101, "in_progress", U) for _ in range(10)])]],
     SELF, SELF_D, ["hosted 10 of"], calls=3)
case("A14 a second page is read",
     [["runs?status=queued", 200, runs()],
      ["runs?status=in_progress&per_page=100&page=1", 200, runs(100, total=2)],
      ["runs?status=in_progress&per_page=100&page=2", 200, runs(101, total=2)],
      ["runs/101/jobs", 200, jobs(*[jobj(101, "in_progress", U) for _ in range(10)])]],
     SELF, SELF_D, ["hosted 10 of"])

# B. full pools
case("B1 hosted full, self-hosted free: self-hosted",
     pool(h=10, s1=9, s2=5), SELF, SELF_D, ["the hosted pool is full (10 of 10)"])
case("B2 self-hosted full, hosted free: hosted",
     pool(h=9, s1=10, s2=10), HOSTED, HOSTED, ["the self-hosted pool is full"])
case("B3 only bigdisk full (C1): self-hosted full, hosted",
     pool(h=9, s1=2, s2=0), HOSTED, HOSTED, ["the self-hosted pool is full (bigdisk 2 of 2, bigdisk-docker 0 and this run's 5 of 10, 0 self-hosted queued)"], c1="2")
case("B4 only bigdisk-docker full (C2): self-hosted full, hosted",
     pool(h=9, s1=0, s2=3), HOSTED, HOSTED, ["the self-hosted pool is full (bigdisk 0 of 10, bigdisk-docker 3 and this run's 5 of 7, 0 self-hosted queued)"], c2="7")
case("B5 both full, self-hosted queue shorter: self-hosted",
     pool(h=6, hq=4, s1=9, s1q=1), SELF, SELF_D, ["both pools full: hosted 4 queued, self-hosted 1 queued"])
case("B6 both full, hosted queue shorter: hosted",
     pool(h=10, hq=1, s1=5, s2=8, s2q=2), HOSTED, HOSTED, ["both pools full: hosted 1 queued, self-hosted 2 queued"])
case("B7 both full, the self-hosted queue counts both kinds",
     pool(h=9, hq=1, s1=8, s1q=1, s2=9, s2q=1), HOSTED, HOSTED, ["hosted 1 queued, self-hosted 2 queued"])
case("B8 both full, equal queues: self-hosted",
     pool(h=12, s1=12), SELF, SELF_D, ["both pools full: hosted 0 queued, self-hosted 0 queued"])

# C. no silent pick
# v1.86.1: under balanced a cap or share that is unset, 0 or not a whole
# number fails preflight with an ::error:: naming it, before any call; no
# output is written, so no job picks a pool by default.
for var, kw in (("CI_SELF_HOSTED_BIGDISK", "c1"), ("CI_SELF_HOSTED_BIGDISK_DOCKER", "c2"), ("CI_HOSTED_SHARE", "hs")):
    for label, v in (("unset", ""), ("0", "0"), ("not a number", "ten"), ("negative", "-3"), ("00", "00"), ("a decimal", "1.5")):
        case(f"C1 {var} {label} under balanced: preflight fails with an error naming it, no output, no call (v1.86.1)",
             pool(h=10), None, None, ["::error::", f"needs {var}, a whole number above 0; it is '{v}'", "ci-template v1.86.1"],
             ["::warning::", "HS=150"], calls=0, rc_want=1, **{kw: v})
case("C1b two invalid values: both named, one failure",
     pool(h=10), None, None, ["needs CI_SELF_HOSTED_BIGDISK,", "needs CI_HOSTED_SHARE,"], calls=0, rc_want=1, c1="", hs="x")
case("C2 a value 08 reads as 8, not octal",
     pool(h=10, s1=1), SELF, SELF_D, ["CI_SELF_HOSTED_BIGDISK=8"], c1="08")
for label, hs in (("unset", ""), ("0", "0"), ("not a number", "x12")):
    case(f"C3 CI_HOSTED_SHARE {label}: no default of 150 any more, preflight fails (v1.86.1)",
         pool(h=150, s1=1), None, None, ["::error::", "CI_HOSTED_SHARE"], ["HS=150", "hosted 150 of"], calls=0, rc_want=1, hs=hs)
case("C4 CI_HOSTED_SHARE 150 set: 150 hosted jobs fill the hosted pool",
     pool(h=150, s1=9), SELF, SELF_D, ["the hosted pool is full (150 of 150)"], hs="150")
case("C4b CI_HOSTED_SHARE 150 set: 12 hosted jobs do not fill it",
     pool(h=12, s1=1), HOSTED, HOSTED, ["hosted 12 of CI_HOSTED_SHARE=150"], ["the hosted pool is full"], hs="150")
case("C5 a 403 on the run list: hosted, with a warning naming why",
     [["runs?status=queued", 403, '{"message":"Resource not accessible by integration"}']],
     HOSTED, HOSTED, ["::warning::runner selection: the Actions API gave no complete run list", "403", "ubuntu-latest"])
case("C6 a 500 on a job list: hosted, with a warning",
     pool(h=1)[:2] + [["runs/101/jobs", 500, "{}"]], HOSTED, HOSTED, ["::warning::", "no complete job list", "500"])
case("C7 a 200 with no total_count: hosted, with a warning",
     [["runs?status=queued", 200, '{"workflow_runs":[]}']], HOSTED, HOSTED, ["::warning::", "no total_count"])
# C8, C9, C12, C13 (v1.59): a list short of its total_count is a lower
# bound, counted and still chosen from, with a notice; never hosted for it.
case("C8 a run list short of its total: a lower bound, still chosen (hosted), with a notice",
     [["runs?status=queued", 200, runs()],
      ["runs?status=in_progress&per_page=100&page=1", 200, runs(101, total=5)],
      ["runs?status=in_progress&per_page=100&page=2", 200, runs(total=5)],
      ["runs/101/jobs", 200, jobs(*[jobj(101, "in_progress", U) for _ in range(10)])]],
     SELF, SELF_D, ["::notice::", "1 of 5 entries", "lower bound", "hosted 10 of CI_HOSTED_SHARE=10"], ["::warning::"])
case("C9 a job list short of its total: a lower bound, still chosen (hosted first), with a notice",
     pool(h=1)[:2] + [["runs/101/jobs?filter=latest&per_page=100&page=1", 200, jobs(jobj(101, "in_progress", U), total=4)],
                      ["runs/101/jobs?filter=latest&per_page=100&page=2", 200, jobs(total=4)]],
     HOSTED, HOSTED, ["::notice::", "runs/101/jobs?filter=latest: 1 of 4 entries", "lower bound"], ["::warning::"])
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
case("D3 Gitea with CI_RUNNER_POOL unset: no selection, no error (the forge labels are kept)",
     [], HOSTED, HOSTED, ["not github.com"], ["::error::"], calls=0, server="https://forge.example", pool=None)

# E. a fork's pull request (v1.52, kept)
WIN = pool(h=10)   # hosted at its share: the Dells (hosted first, v1.86.1)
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

# F. #2427: the Dells' runner image refuses every event but a push to main, a
# same-repository pull_request and a merge queue run on its own runners (part
# Q), so every other event goes hosted with a ::notice naming why, and no
# call, even where self-hosted would win.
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
case("F6 a merge_group event on a ref that is no merge queue ref: hosted, no call",
     WIN, HOSTED, HOSTED, ["a merge_group event on refs/heads/main", REFUSED], ["::warning::"], calls=0,
     event="merge_group", ref="refs/heads/main")
case("F7 a push to main still balances",
     WIN, SELF, SELF_D, ["run on the Dells"], [REFUSED, "a fork"], ref="refs/heads/main")
case("F8 a same-repository pull_request still balances",
     WIN, SELF, SELF_D, ["run on the Dells"], [REFUSED, "a fork"], event="pull_request", head="o/r",
     ref="refs/pull/7/merge")
case("F9 the C1 check still runs for a push to main: preflight fails with an error (v1.86.1)",
     WIN, None, None, ["::error::", "needs CI_SELF_HOSTED_BIGDISK,"], [REFUSED], calls=0, rc_want=1, c1="")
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

# O. base pool(h=10, s2=2): hosted at its share, so the Dells (v1.85.2: the v1.62
# WAIT_LIMIT branch is gone; any queued self-hosted job marks the Dells full).
OLD_D = [jobj(101, "queued", SH, age=900)]
OLD_1 = [jobj(101, "queued", B1, age=900)]
V79 = "two-way overflow (v1.79), self-hosted backlogged"
case("O1 public, a bigdisk-docker job queued 900 s, hosted 10 of 10: hosted (v1.79 now places it)",
     pool(h=10, s2=2, extra=OLD_D), HOSTED, HOSTED,
     [V79, "bigdisk-docker 9", "hosted 10, CI_HOSTED_SHARE 10"], ["::warning::"])
case("O2 public, a bigdisk job queued 900 s: hosted",
     pool(h=10, s2=2, extra=OLD_1), HOSTED, HOSTED, [V79, "oldest queued bigdisk 9"])
case("O3 public, the oldest queued job waited 60 s (under OW 90 s): both pools full, the shorter hosted queue",
     pool(h=10, s2=2, extra=[jobj(101, "queued", SH, age=60)]), HOSTED, HOSTED, ["both pools full: hosted 0 queued, self-hosted 1 queued"], [V79])
case("O4 private repository, 900 s wait: both pools full, the shorter hosted queue",
     pool(h=10, s2=2, extra=OLD_D), HOSTED, HOSTED, ["both pools full: hosted 0 queued, self-hosted 1 queued"], [V79], private="true")
case("O5 visibility not read (PRIVATE empty), 900 s wait: both pools full, the shorter hosted queue",
     pool(h=10, s2=2, extra=OLD_D), HOSTED, HOSTED, ["both pools full: hosted 0 queued, self-hosted 1 queued"], [V79], private="")
case("O6 hosted share used (10 of 10) but no hosted job queued, 900 s self-hosted wait: hosted (v1.79)",
     pool(h=10, s2=2, extra=OLD_D), HOSTED, HOSTED, [V79, "hosted 10, CI_HOSTED_SHARE 10"])
case("O7 an old in-progress self-hosted job is no wait: self-hosted",
     pool(h=10, s2=1, extra=[jobj(101, "in_progress", SH, age=3600)]), SELF, SELF_D, ["oldest queued bigdisk 0s, bigdisk-docker 0s"], ["overflow"])
case("O8 an old queued hosted job is no self-hosted wait; at the hosted share it is a hosted backlog: self-hosted (v1.86.1)",
     pool(h=10, s2=2, extra=[jobj(101, "queued", U, age=3600)]), SELF, SELF_D, ["bigdisk-docker 0s", "hosted backlogged (v1.86.1)"], ["overflow:", V79])
case("O9 a created_at with fractional seconds is read",
     pool(h=10, s2=2, extra=[dict(jobj(101, "queued", SH), created_at=iso(900)[:-1] + ".250Z")]), HOSTED, HOSTED, [V79])

# W. v1.79 two-way overflow (Tenant Agent order 05:45Z 12-03): a backlog is a
# queued job of this repository older than OW (90 s).
HB = "hosted backlogged (v1.86.1)"
OLD_H = [jobj(101, "queued", U, age=120)]
# The step reports the age against its own clock, which reads a second or
# more after the fixture stamps it, so W1 accepts 120 s to 129 s.
WAITED_120 = re.compile(r"waited 12[0-9]s")
case("W1 hosted at its share with a real hosted backlog (120 s), self-hosted under its caps: self-hosted (v1.86.1, owner order 12-11)",
     pool(h=9, extra=OLD_H), SELF, SELF_D, [HB, WAITED_120, "under their caps", "run on the Dells"], ["::warning::"])
case("W1b matrix legs held by max-parallel (queued 120 s, hosted 6 of 10) are no backlog: hosted",
     pool(h=3, extra=OLD_H * 3), HOSTED, HOSTED, [HF], [HB])
case("W2 hosted backlogged at its share, bigdisk at C1: not the backlog overflow; both pools full, the shorter self-hosted queue (v1.86.1)",
     pool(h=9, s1=10, extra=OLD_H), SELF, SELF_D, ["both pools full: hosted 1 queued, self-hosted 0 queued"], [HB])
case("W2b hosted backlogged at its share, bigdisk-docker would pass C2 with this run's jobs: both pools full, not the backlog overflow",
     pool(h=9, s2=6, extra=OLD_H), SELF, SELF_D, ["both pools full"], [HB])
case("W2c hosted backlogged, a self-hosted job of this repository queued (under OW): both full, the shorter queue, hosted",
     pool(h=9, extra=OLD_H * 1 + [jobj(101, "queued", SH, age=30) for _ in range(2)]), HOSTED, HOSTED,
     ["both pools full: hosted 1 queued, self-hosted 2 queued"], [HB])
case("W3 both backlogged (hosted 120 s at its share, self-hosted 900 s): both pools full, equal queues self-hosted",
     pool(h=9, s2=2, extra=OLD_H + OLD_D), SELF, SELF_D, ["both pools full: hosted 1 queued, self-hosted 1 queued"], [HB, V79])
case("W4 both backlogged, both full: shorter queue (hosted 1 queued, self-hosted 1 queued) self-hosted",
     pool(h=9, s1=10, extra=OLD_H + OLD_1), SELF, SELF_D, ["both pools full"], [HB, V79])
case("W5 private repository, self-hosted backlogged, hosted at its share: no v1.79, both pools full, hosted",
     pool(h=10, s2=1, extra=OLD_D), HOSTED, HOSTED, ["both pools full"], [V79], private="true")
case("W6 private repository, hosted backlogged at its share: no v1.79, the hosted pool is full",
     pool(h=9, extra=OLD_H), SELF, SELF_D, ["the hosted pool is full (10 of 10)"], [HB], private="true")
case("W7 a hosted wait under OW (80 s) is no backlog",
     pool(h=9, extra=[jobj(101, "queued", U, age=80)]), SELF, SELF_D, ["the hosted pool is full (10 of 10)"], [HB])
case("W8 go-qrdb 05:43Z shape: hosted 124 over its share 30, bigdisk-docker 9 of 9 with jobs queued 300 s, no hosted queue: hosted",
     pool(h=124, s2=9, s2q=0, extra=[jobj(101, "queued", SH, age=300) for _ in range(5)]), HOSTED, HOSTED, [V79], hs="30", c2="9")
case("W9 hosted backlogged at its share, self-hosted use higher but under its caps: self-hosted (v1.86.1)",
     pool(h=9, s1=8, s2=4, extra=OLD_H), SELF, SELF_D, [HB])

# M. v1.63: a push to main with CI_MAIN_RUNNER_LABEL (ML) and
# CI_MAIN_RUNNER_LABEL_DOCKER (MLD) both set and valid takes the main-only
# runners, with no count and no call; otherwise the pool balance.
MAIN_ONLY = "main-only runners"
case("M1 a push to main with ML and MLD set: the main-only runners, no call",
     WIN, '["self-hosted","linux","x64","main-a"]', '["self-hosted","linux","x64","main-b"]',
     ["::notice::", MAIN_ONLY, "ci-template v1.63"], ["::warning::"], calls=0, ml="main-a", mld="main-b")
case("M2 a push to main with MLD empty: the pool balance, silently",
     WIN, SELF, SELF_D, ["run on the Dells"], [MAIN_ONLY, "::warning::"], ml="main-a")
case("M3 a push to main with ML empty: the pool balance, silently",
     WIN, SELF, SELF_D, ["run on the Dells"], [MAIN_ONLY, "::warning::"], mld="main-b")
case("M4 an invalid ML: the pool balance with a ::warning naming it",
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

# P. v1.86.1 (owner order 12-11, ruling 1959; v1.64 made every value but
# `balanced` hosted): CI_RUNNER_POOL is hosted, self-hosted or balanced. Any
# other value, unset or empty included, fails preflight with an ::error::,
# no output and no call. hosted: every job hosted, no count. self-hosted:
# every job on the pools, no count, the caps unread. #2427's refusal holds
# under every value; a merge_group run needs its queue label (part Q).
V164 = "ci-template v1.64"
NO_QL = "a merge_group event without a valid CI_QUEUE_RUNNER_LABEL"
V861 = "ci-template v1.86.1"
POOL_ERR = "is not hosted, self-hosted or balanced"
HOSTED_NOTE = "CI_RUNNER_POOL=hosted; every job of this run takes the GitHub-hosted default"
SELF_NOTE = "CI_RUNNER_POOL=self-hosted; this run's jobs run on the self-hosted pools"
for p, shown in ((None, ""), ("", ""), ("Balanced", "Balanced"), ("selfhosted", "selfhosted"), ("self_hosted", "self_hosted"),
                 ("balanced ", "balanced?"), ("hosted\nx", "hosted?x")):
    case(f"P1 POOL={p!r}: a push to main fails preflight, no output, no call",
         WIN, None, None, ["::error::", f"CI_RUNNER_POOL='{shown}'", POOL_ERR, V861], [V164, REFUSED, MAIN_ONLY], calls=0, rc_want=1, pool=p)
    case(f"P2 POOL={p!r}: a same-repository pull_request fails preflight",
         WIN, None, None, ["::error::", POOL_ERR], [V164, "a fork"], calls=0, rc_want=1, pool=p,
         event="pull_request", head="o/r", ref="refs/pull/7/merge")
case("P3 an invalid POOL with the main-only labels set: fails, the labels unread",
     WIN, None, None, ["::error::"], [MAIN_ONLY], calls=0, rc_want=1, pool="x", ml="main-a", mld="main-b")
case("P4 an invalid POOL on a fork's pull request: fails too (the value is checked first)",
     WIN, None, None, ["::error::", POOL_ERR], ["a fork"], calls=0, rc_want=1, pool="x", event="pull_request", head="fork/r")
case("P5 POOL=balanced: a push to main balances",
     WIN, SELF, SELF_D, ["run on the Dells"], [V164, V861 + ")"])
case("P6 POOL=balanced: a merge_group run without the queue label goes hosted, no call",
     WIN, HOSTED, HOSTED, [NO_QL, REFUSED, "#2427"], [V164, "::warning::"], calls=0,
     event="merge_group", ref="refs/heads/gh-readonly-queue/main/pr-7-abc")
case("P7 off github.com the forge labels hold whatever POOL is",
     [], HOSTED, HOSTED, ["not github.com"], [V164, "::error::"], calls=0, server="gitea", pool="")
for label, kw in (("push to main", {}), ("same-repository pull_request", dict(event="pull_request", head="o/r", ref="refs/pull/7/merge"))):
    case(f"P8 hosted, {label}, where balanced would pick self-hosted: hosted, a notice, no call",
         WIN, HOSTED, HOSTED, ["::notice::", HOSTED_NOTE, V861], ["::warning::", "::error::"], calls=0, pool="hosted", **kw)
    case(f"P9 self-hosted, {label}, where balanced would pick hosted: self-hosted, a notice, no call",
         pool(h=0, s1=10, s2=10), SELF, SELF_D, ["::notice::", SELF_NOTE, V861], ["::warning::", "::error::"], calls=0,
         pool="self-hosted", **kw)
case("P10 hosted with the caps and the share unset: hosted, no warning, no error",
     WIN, HOSTED, HOSTED, [HOSTED_NOTE], ["::warning::", "::error::"], calls=0, pool="hosted", c1="", c2="", hs="")
case("P11 self-hosted with the caps and the share unset: self-hosted, the caps are not read",
     WIN, SELF, SELF_D, [SELF_NOTE], ["::warning::", "::error::"], calls=0, pool="self-hosted", c1="", c2="", hs="")
case("P12 self-hosted, a fork's pull request: hosted, no call",
     WIN, HOSTED, HOSTED, ["a fork"], [SELF_NOTE], calls=0, pool="self-hosted", event="pull_request", head="fork/r")
case("P13 self-hosted, a merge_group run without the queue label: hosted",
     WIN, HOSTED, HOSTED, [NO_QL, REFUSED], [SELF_NOTE], calls=0, pool="self-hosted",
     event="merge_group", ref="refs/heads/gh-readonly-queue/main/pr-7-abc")
case("P14 self-hosted, push to main with the main-only labels: the main-only lists",
     WIN, '["self-hosted","linux","x64","main-a"]', '["self-hosted","linux","x64","main-b"]',
     [MAIN_ONLY], [SELF_NOTE], calls=0, pool="self-hosted", ml="main-a", mld="main-b")
case("P15 hosted, push to main with the main-only labels: hosted, the labels unread",
     WIN, HOSTED, HOSTED, [HOSTED_NOTE], [MAIN_ONLY], calls=0, pool="hosted", ml="main-a", mld="main-b")

# Q. v1.82, #4279: CI_QUEUE_RUNNER_LABEL is appended beside the pool label on
# a merge_group run only, and such a run on a merge queue ref is placed as a
# same-repository pull request with the same load. Only the merge queue
# runners take that event, so without a valid label the run stays hosted. A
# push to main does not read the label at all: no notice and no warning, even
# for an invalid value; a pull request never takes it.
V67 = "ci-template v1.67"
V68 = "ci-template v1.68"
QREF = "refs/heads/gh-readonly-queue/main/pr-1-0123456789abcdef0123456789abcdef01234567"
QNONE = [V67, V68, "merge-queue"]
case("Q1 push to main, CI_QUEUE_RUNNER_LABEL set: the pool lists, unchanged, no queue notice",
     WIN, SELF, SELF_D, ["run on the Dells"], QNONE + ["::warning::"], ql="merge-queue")
case("Q2 push to main, CI_QUEUE_RUNNER_LABEL unset: unchanged",
     WIN, SELF, SELF_D, ["run on the Dells"], QNONE)
case("Q3 push to main, CI_QUEUE_RUNNER_LABEL empty: unchanged",
     WIN, SELF, SELF_D, ["run on the Dells"], QNONE, ql="")
Q_SELF = '["self-hosted","linux","x64","bigdisk","merge-queue"]'
Q_SELF_D = '["self-hosted","linux","x64","bigdisk-docker","merge-queue"]'
Q_NOTE = "the queue runner label merge-queue from CI_QUEUE_RUNNER_LABEL"
QUEUE = dict(event="merge_group", ref=QREF)
ONE_WARNING = re.compile(r"\A(?!.*::warning::.*::warning::).*::warning::", re.DOTALL)
case("Q4 merge_group, label set, CI_RUNNER_POOL=self-hosted: the label beside the pool label, a notice, no call",
     WIN, Q_SELF, Q_SELF_D, ["::notice::", Q_NOTE, SELF_NOTE], [REFUSED, "::warning::"], calls=0, pool="self-hosted",
     ql="merge-queue", **QUEUE)
case("Q5 same-repository pull request, label set: never taken",
     WIN, SELF, SELF_D, ["run on the Dells"], QNONE, event="pull_request", head="o/r",
     ref="refs/pull/7/merge", ql="merge-queue")
case("Q6 push to main, label set, hosted by the balance: hosted, no label",
     pool(h=2, s1=5), HOSTED, HOSTED, [], QNONE, ql="merge-queue")
case("Q7 push to main, label set, CI_RUNNER_POOL unset: preflight fails, no label (v1.86.1)",
     WIN, None, None, ["::error::"], QNONE, calls=0, rc_want=1, pool=None, ql="merge-queue")
case("Q8 push to main with the main-only labels and the queue label: the main lists, unchanged (v1.67 appended it and no runner matched)",
     WIN, '["self-hosted","linux","x64","main-a"]', '["self-hosted","linux","x64","main-b"]',
     [MAIN_ONLY], QNONE, calls=0, ml="main-a", mld="main-b", ql="merge-queue")
case("Q9 push to main, an invalid CI_QUEUE_RUNNER_LABEL: not read, no warning",
     WIN, SELF, SELF_D, ["run on the Dells"], QNONE + ["::warning::"], ql='bad"x')
case("Q10 a fork's pull request, label set: hosted, no label",
     WIN, HOSTED, HOSTED, ["a fork"], QNONE, calls=0, event="pull_request", head="f/r",
     ref="refs/pull/7/merge", ql="merge-queue")
case("Q11 off github.com, label set: no selection, no label",
     [], HOSTED, HOSTED, ["not github.com"], QNONE, calls=0, server="gitea", ql="merge-queue")
case("Q12 merge_group, label set, self-hosted by the balance: the label beside the pool label, a notice",
     WIN, Q_SELF, Q_SELF_D, ["::notice::", Q_NOTE, "run on the Dells"], [REFUSED, "::warning::"], ql="merge-queue", **QUEUE)
case("Q13 merge_group, label set, hosted below its share: the queue lists, not hosted (v1.89.0; hosted before it)",
     pool(h=2, s1=5), Q_SELF, Q_SELF_D, ["merge queue units first (v1.89.0)", Q_NOTE], [HF, REFUSED, "::warning::"],
     ql="merge-queue", **QUEUE)
case("Q14 merge_group, label set, CI_RUNNER_POOL=hosted: hosted, no label, no call",
     WIN, HOSTED, HOSTED, [HOSTED_NOTE], QNONE + [REFUSED, "::warning::"], calls=0, pool="hosted", ql="merge-queue", **QUEUE)
for p in ("self-hosted", "balanced"):
    for state, v in (("unset", None), ("empty", "")):
        case(f"Q15 merge_group, label {state}, CI_RUNNER_POOL={p}: hosted, a notice, no call",
             WIN, HOSTED, HOSTED, ["::notice::", NO_QL, REFUSED], [SELF_NOTE, "::warning::"], calls=0, pool=p, ql=v, **QUEUE)
    case(f"Q16 merge_group, an invalid label, CI_RUNNER_POOL={p}: hosted, a notice, one warning, no call",
         WIN, HOSTED, HOSTED, [ONE_WARNING, "CI_QUEUE_RUNNER_LABEL='bad?x' is not a runner label", NO_QL, REFUSED],
         ['bad"x', SELF_NOTE], calls=0, pool=p, ql='bad"x', **QUEUE)
    case(f"Q17 merge_group on refs/heads/main, label set, CI_RUNNER_POOL={p}: hosted, a notice, no call",
         WIN, HOSTED, HOSTED, ["::notice::", "a merge_group event on refs/heads/main", REFUSED], QNONE + ["::warning::"],
         calls=0, pool=p, event="merge_group", ref="refs/heads/main", ql="merge-queue")
    for event in ("workflow_dispatch", "schedule", "pull_request_target"):
        case(f"Q18 {event}, label set, CI_RUNNER_POOL={p}: still hosted, no label, no call",
             WIN, HOSTED, HOSTED, [f"a {event} event", REFUSED], QNONE + ["::warning::"], calls=0, pool=p, event=event,
             head="o/r", ref="refs/heads/main", ql="merge-queue")
case("Q19 merge_group, the main-only labels set too: the queue lists, never the main-only lists",
     WIN, Q_SELF, Q_SELF_D, [Q_NOTE], [MAIN_ONLY, "main-a", "main-b", "::warning::"], calls=0, pool="self-hosted",
     ml="main-a", mld="main-b", ql="merge-queue", **QUEUE)

# R. v1.88.0 (#4279): CI_PR_RUNNER_LABEL is appended beside the pool label on
# a self-hosted list of a pull request or of a push to main, and on nothing
# else.
PR_SELF = '["self-hosted","linux","x64","bigdisk","pr-tier"]'
PR_SELF_D = '["self-hosted","linux","x64","bigdisk-docker","pr-tier"]'
PR_NOTE = "the label pr-tier from CI_PR_RUNNER_LABEL"
RNONE = ["CI_PR_RUNNER_LABEL", "pr-tier"]
SAME_PR = dict(event="pull_request", head="o/r", ref="refs/pull/7/merge")
for label, kw in (("push to main", {}), ("same-repository pull request", SAME_PR)):
    case(f"R1 {label}, label set, self-hosted by the balance: the label beside the pool label, a notice",
         WIN, PR_SELF, PR_SELF_D, ["::notice::", PR_NOTE, "run on the Dells"], ["::warning::"], pl="pr-tier", **kw)
    case(f"R2 {label}, label set, CI_RUNNER_POOL=self-hosted: the label beside the pool label, a notice",
         WIN, PR_SELF, PR_SELF_D, ["::notice::", PR_NOTE], ["::warning::"], calls=0, pool="self-hosted", pl="pr-tier", **kw)
    for state, v in (("unset", None), ("empty", "")):
        case(f"R3 {label}, label {state}: both lists unchanged, no notice",
             WIN, SELF, SELF_D, ["run on the Dells"], RNONE + ["::warning::"], pl=v, **kw)
    case(f"R4 {label}, label set, hosted by the balance: hosted, no label",
         pool(h=2, s1=5), HOSTED, HOSTED, [HF], RNONE + ["::warning::"], pl="pr-tier", **kw)
    case(f"R5 {label}, an invalid label: not used, one warning, both lists unchanged",
         WIN, SELF, SELF_D, [ONE_WARNING, "CI_PR_RUNNER_LABEL='bad?x' is not a runner label", "run on the Dells"],
         ['bad"x', "from CI_PR_RUNNER_LABEL"], pl='bad"x', **kw)
case("R6 a fork's pull request, label set: hosted, no label",
     WIN, HOSTED, HOSTED, ["a fork"], RNONE + ["::warning::"], calls=0, event="pull_request", head="f/r",
     ref="refs/pull/7/merge", pl="pr-tier")
case("R7 off github.com, label set: no selection, no label",
     [], HOSTED, HOSTED, ["not github.com"], RNONE + ["::warning::"], calls=0, server="gitea", pl="pr-tier")
case("R8 merge_group, only the pull request label set: hosted, no label",
     WIN, HOSTED, HOSTED, [NO_QL, REFUSED], RNONE + ["::warning::"], calls=0, pl="pr-tier", **QUEUE)
case("R11 merge_group, the queue label set too: only the queue label",
     WIN, Q_SELF, Q_SELF_D, ["::notice::", Q_NOTE], RNONE + ["::warning::"], ql="merge-queue", pl="pr-tier", **QUEUE)
case("R9 push to main with the main-only labels, label set: the main-only lists, unchanged",
     WIN, '["self-hosted","linux","x64","main-a"]', '["self-hosted","linux","x64","main-b"]',
     [MAIN_ONLY], RNONE + ["::warning::"], calls=0, ml="main-a", mld="main-b", pl="pr-tier")
case("R10 same-repository pull request, the queue label set too: only the pull request label",
     WIN, PR_SELF, PR_SELF_D, ["::notice::", PR_NOTE], QNONE + ["::warning::"], ql="merge-queue", pl="pr-tier", **SAME_PR)

# S. v1.89.0 (#4279): the merge queue runners first for a merge_group run.
MF, MO = "merge queue units first (v1.89.0)", "merge queue overflow (v1.89.0)"
MQ = dict(ql="merge-queue", **QUEUE)
QB1 = ["self-hosted", "linux", "x64", "bigdisk", "merge-queue"]
QB2 = ["self-hosted", "linux", "x64", "bigdisk-docker", "merge-queue"]
case("S1 merge_group, nothing runs anywhere: the queue lists", pool(), Q_SELF, Q_SELF_D, [MF], [HF], **MQ)
case("S2 merge_group, both self-hosted caps reached and jobs of other events queued there: still the queue lists",
     pool(s1=10, s1q=3, s2=10, s2q=9), Q_SELF, Q_SELF_D, [MF], ["the self-hosted pool is full"], **MQ)
case("S3 merge_group, a pool job without the queue label queued 900 s: still the queue lists",
     pool(extra=[jobj(101, "queued", SH, 900)]), Q_SELF, Q_SELF_D, [MF], ["two-way overflow", MO], **MQ)
case("S4 merge_group, a queue job queued 900 s, no hosted job queued: hosted, the overflow",
     pool(extra=[jobj(101, "queued", QB2, 900)]), HOSTED, HOSTED, [MO], [MF], **MQ)
case("S4b the same on the plain queue list", pool(extra=[jobj(101, "queued", QB1, 900)]), HOSTED, HOSTED, [MO], [MF], **MQ)
case("S5 merge_group, a queue job queued 30 s: the queue lists",
     pool(extra=[jobj(101, "queued", QB2, 30)]), Q_SELF, Q_SELF_D, [MF], [MO], **MQ)
case("S6 merge_group, a queue job queued 900 s but a hosted job queued 7200 s: the queue lists, the shorter wait",
     pool(extra=[jobj(101, "queued", QB2, 900), jobj(101, "queued", U, 7200)]), Q_SELF, Q_SELF_D, [MF], [MO], **MQ)
case("S7 merge_group, an old queue job in progress is no wait: the queue lists",
     pool(extra=[jobj(101, "in_progress", QB2, 9000)]), Q_SELF, Q_SELF_D, [MF], [MO], **MQ)
case("S8 pull request, the queue label set, hosted below its share: hosted first, as before",
     pool(h=2), HOSTED, HOSTED, [HF], [MF, MO], event="pull_request", head="o/r", ref="refs/pull/7/merge", ql="merge-queue")

# The preflight step that gives a merge queue runner shellcheck (#4316). Its
# run block is read out of ci.yml and runs against a fake curl, a fake
# release tarball and pins that exist in no other file, on a PATH that has no
# shellcheck unless the case adds one.
SC_STEP = "      - name: Install shellcheck when the runner has none (#4316)\n"
SC_USER = "testdata/code-review-claude-v111-tests.py"
SC_CURL = r"""#!/usr/bin/env python3
import os, shutil, sys
args = sys.argv[1:]
with open(os.environ["FAKE_LOG"], "a") as f:
    f.write(" ".join(args) + "\n")
if os.environ["FAKE_CURL_RC"] != "0":
    sys.exit(int(os.environ["FAKE_CURL_RC"]))
shutil.copyfile(os.environ["FAKE_TARBALL"], args[args.index("-o") + 1])
"""


def check(label, ok, detail=""):
    global FAILS
    print(f"{'PASS' if ok else 'FAIL'}  {label}")
    if not ok:
        FAILS += 1
        if detail:
            print("      " + detail.replace("\n", "\n      "))


def sc_install(body, arch="x86_64", bad_digest=False, curl_rc=0, present=False):
    """(rc, output, curl's command lines, what the step put on PATH prints)."""
    with tempfile.TemporaryDirectory() as t:
        d = pathlib.Path(t)
        for sub in ("bin", "tmp", "repo/pkg/version", "src/shellcheck-v9.8.7"):
            (d / sub).mkdir(parents=True)
        tool = d / "src/shellcheck-v9.8.7/shellcheck"
        tool.write_text("#!/bin/sh\necho fake-shellcheck-9.8.7\n")
        tool.chmod(0o755)
        tarball = d / "release.tar.xz"
        with tarfile.open(tarball, "w:xz") as tf:
            tf.add(tool.parent, tool.parent.name)
        good = hashlib.sha256(tarball.read_bytes()).hexdigest()
        # Only this machine's digest is the tarball's: the other one is wrong.
        pins = {a: good if a == arch and not bad_digest else "0" * 64 for a in ("x86_64", "aarch64")}
        (d / "repo/pkg/version/toolchain.mk").write_text(
            "SHELLCHECK_VERSION := v9.8.7\n"
            f"SHELLCHECK_SHA256_X86_64 := {pins['x86_64']}\nSHELLCHECK_SHA256_AARCH64 := {pins['aarch64']}\n")
        for name in ("bash", "sh", "env", "sed", "mkdir", "sha256sum", "python3"):
            (d / "bin" / name).symlink_to(shutil.which(name) or fatal(f"no {name} on PATH"))
        fakes = {"curl": SC_CURL, "uname": f"#!/bin/sh\necho {arch}\n"}
        if present:
            fakes["shellcheck"] = "#!/bin/sh\n"
        for name, text in fakes.items():
            (d / "bin" / name).write_text(text)
            (d / "bin" / name).chmod(0o755)
        for name in ("log", "path"):
            (d / name).write_text("")
        env = dict(PATH=str(d / "bin"), RUNNER_TEMP=str(d / "tmp"), GITHUB_PATH=str(d / "path"),
                   FAKE_LOG=str(d / "log"), FAKE_TARBALL=str(tarball), FAKE_CURL_RC=str(curl_rc))
        p = subprocess.run(["bash", "-e", "-c", body], cwd=d / "repo", env=env, capture_output=True, text=True, timeout=60)
        added = (d / "path").read_text().split("\n")[:-1]
        got = [subprocess.run([a + "/shellcheck"], capture_output=True, text=True).stdout.strip() for a in added]
        return p.returncode, p.stdout + p.stderr, (d / "log").read_text(), got


PREFLIGHT = re.search(r"(?ms)^  preflight:\n.*?(?=^  [\w-]+:\n)", WORKFLOW.read_text()).group(0)
sc_found = PREFLIGHT.count(SC_STEP) == 1
check("S9 preflight installs shellcheck, in one step before the step that runs code-review-claude-v111-tests.py",
      sc_found and SC_USER in PREFLIGHT and PREFLIGHT.index(SC_STEP) < PREFLIGHT.index(SC_USER))
if sc_found:
    sc_text = re.split(r"(?m)^      (?:- |#)", PREFLIGHT.split(SC_STEP, 1)[1], maxsplit=1)[0]
    sc_if, sc_body = sc_text.split("        run: |\n", 1)
    sc_body = re.sub(r"(?m)^ {10}", "", sc_body)
    check("S10 the install step runs whenever its neighbours do, and may not fail softly",
          "if: ${{ steps.guard.outputs.verdict != 'held' }}" in sc_if and "continue-on-error" not in sc_text, sc_if)
    check("S11 the install step holds no copy of a pin",
          not re.search(r"[0-9a-f]{64}|v\d+\.\d+\.\d+", sc_body), sc_body)
    for sc_arch in ("x86_64", "aarch64"):
        rc, out, log, got = sc_install(sc_body, arch=sc_arch)
        check(f"S12 {sc_arch}, no shellcheck: the pinned release, checked against its digest, goes on PATH",
              rc == 0 and got == ["fake-shellcheck-9.8.7"]
              and f"/v9.8.7/shellcheck-v9.8.7.linux.{sc_arch}.tar.xz" in log
              and all(o in log for o in ("--retry ", "--connect-timeout ", "--max-time ")), out + log)
    rc, out, log, got = sc_install(sc_body, bad_digest=True)
    check("S13 a wrong digest fails the step and puts nothing on PATH", rc != 0 and log and not got, out)
    rc, out, log, got = sc_install(sc_body, curl_rc=22)
    check("S14 a failed download fails the step and puts nothing on PATH", rc != 0 and log and not got, out)
    rc, out, log, got = sc_install(sc_body, arch="riscv64")
    check("S15 a machine without a pin fails the step with no download", rc != 0 and not log and not got, out)
    rc, out, log, got = sc_install(sc_body, present=True)
    check("S16 shellcheck is on PATH: no download, PATH unchanged", rc == 0 and not log and not got, out)

print(f"{'ALL PASS' if not FAILS else f'{FAILS} FAILED'}")
sys.exit(1 if FAILS else 0)
