"""runner-select-tests.py -- runs ci.yml's preflight step `Balanced runner
pool (ruling 1137)` (ci-template v1.90.0: under CI_RUNNER_POOL=balanced the
queues of this repository, measured, choose the pool; an unset, 0 or
non-integer CI_HOSTED_SHARE, CI_SELF_HOSTED_BIGDISK or
CI_SELF_HOSTED_BIGDISK_DOCKER fails preflight) against a fake Actions API and
asserts the runs-on JSON it outputs.

The code under test is read out of ci.yml, not copied: the `run: |` block of
the step named `Balanced runner pool (ruling 1137)`, found exactly once or
the test stops with FATAL (exit 9). It runs under `bash --noprofile --norc
-eo pipefail`, as the runner runs a step, with a fake `curl` first on PATH
that answers from canned replies; nothing reaches the network. The fake
also fails a case whose curl command line carries the token.

  A. The counts: which jobs count, in which pool, and from which pages.
  N. The measured choice (ci-template v1.90.0): no job of this repository
     waits for the self-hosted units this run would use, self-hosted; one
     waits there and no hosted job is queued, hosted; both have queued jobs,
     the pool whose oldest job waited less, a tie self-hosted. The share and
     the caps do not decide for a public repository; one that is not public
     goes hosted only below its share.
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
     push to refs/heads/main and a same-repository pull_request (a
     merge_group run: part H), so workflow_dispatch, schedule, pull_request_target, a push to another
     ref and any other event get the hosted default with a ::notice naming
     why and no call; a push to main and a same-repository pull_request
     still balance.
  G. #2427: integration.yml's preflight carries the step verbatim; its run
     block and env equal ci.yml's.
  M. ci-template v1.63: a push to main with CI_MAIN_RUNNER_LABEL and
     CI_MAIN_RUNNER_LABEL_DOCKER both set and valid takes those runners with
     no count and no call; either empty balances silently, an invalid one
     balances with a ::warning; no other event reads them.
  P. ci-template v1.86.1 (owner order 12-11, ruling 1959): CI_RUNNER_POOL
     is hosted, self-hosted or balanced; any other value, unset included,
     fails preflight with an ::error::, no output and no call, on every event
     but merge_group (part H). hosted and self-hosted make no count; #2427's
     refusal holds under every value.
  H. ci-template v1.94.0 (#4790): every job of a merge_group run is hosted,
     whatever CI_RUNNER_POOL holds (unset, empty and invalid values
     included), with a ::notice and no call; no runner label, cap or wait
     changes that.
  Q. CI_QUEUE_RUNNER_LABEL is no longer read (v1.94.0): set, empty or
     invalid it changes no event's runners and gives no warning.
  R. ci-template v1.88.0 (#4279): with CI_PR_RUNNER_LABEL set, a self-hosted
     list of a pull request or of a push to main gets that label after its
     pool label, with a ::notice. Unset or empty changes nothing; an invalid
     value is not used, with one ::warning. A merge_group run, a hosted
     selection and the main-only lists never take it.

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
        pool="balanced", ml="", mld="", ql=None, pl=None):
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
            "PRIVATE": private,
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
# The same lists with the label of a pull request's units, of the merge queue
# units, and of the units for light jobs.
PRT = ["self-hosted", "linux", "x64", "bigdisk", "pr-tier"]
PRT_D = ["self-hosted", "linux", "x64", "bigdisk-docker", "pr-tier"]
QB1 = ["self-hosted", "linux", "x64", "bigdisk", "merge-queue"]
QB2 = ["self-hosted", "linux", "x64", "bigdisk-docker", "merge-queue"]
LIGHT = ["self-hosted", "linux", "x64", "light", "pr-tier"]
PR_SELF = '["self-hosted","linux","x64","bigdisk","pr-tier"]'
PR_SELF_D = '["self-hosted","linux","x64","bigdisk-docker","pr-tier"]'
# The four reasons of the measured choice (v1.90.0).
OWN = "own runners free (v1.90.0)"
HFREE = "hosted free (v1.90.0)"
BOTHW = "both pools wait (v1.90.0)"
SHARE = "hosted share used (v1.90.0)"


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


def q(labels, age=5):
    """A job of run 101, queued for age seconds."""
    return jobj(101, "queued", labels, age)


# A. the counts (HS, C1, C2 default to 10)
case("A9 queued jobs count with in-progress ones",
     pool(h=1, s1=1, extra=[q(U, 60)] * 3 + [q(B1), q(SH)]), SELF, SELF_D,
     ["hosted 4 of", "(3 queued)", "bigdisk 2 of", "bigdisk-docker 1 of", "(2 self-hosted queued)", BOTHW])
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

# N. the measured choice (v1.90.0)
ON_PR = dict(event="pull_request", head="o/r", ref="refs/pull/1/merge", pl="pr-tier")
case("N1 nothing in flight: own runners (hosted before v1.90.0)",
     pool(), SELF, SELF_D, [OWN, "this run's jobs run on", "hosted 0 of", "bigdisk 0 of", "bigdisk-docker 0 of"], ["::warning::"])
case("N2 hosted far below its share, none waiting for own runners: own runners",
     pool(h=2, s1=5), SELF, SELF_D,
     [OWN, "hosted 2 of CI_HOSTED_SHARE=10", "bigdisk 5 of CI_SELF_HOSTED_BIGDISK=10", "bigdisk-docker 0 of CI_SELF_HOSTED_BIGDISK_DOCKER=10"],
     ["::warning::"])
case("N3 own use at and over C1 and C2 but nothing queued there: own runners, the caps do not decide",
     pool(s1=30, s2=30), SELF, SELF_D, [OWN, "bigdisk 30 of CI_SELF_HOSTED_BIGDISK=10"])
case("N4 one job waits for own runners, no hosted job queued: hosted",
     pool(h=3, s1q=1), HOSTED, HOSTED, [HFREE, "1 self-hosted queued"], ["::warning::"])
case("N4b the same on bigdisk-docker", pool(s2q=1), HOSTED, HOSTED, [HFREE])
case("N5 public, hosted over its share, none queued, own queued: hosted, the share does not decide",
     pool(h=124, s2q=5), HOSTED, HOSTED, [HFREE], hs="30")
# The step reads the ages against its own clock, a second or more after the
# fixture stamps them.
case("N6 both wait, own 300 s and hosted 30 s: hosted",
     pool(extra=[q(SH, 300), q(U, 30)]), HOSTED, HOSTED,
     [BOTHW, re.compile(r"oldest queued bigdisk 0s, bigdisk-docker 30[0-9]s"), re.compile(r"self-hosted 30[0-9]s \(1 queued\), hosted 3[0-9]s \(1 queued\)")])
case("N7 both wait, own 30 s and hosted 300 s: own runners",
     pool(extra=[q(B1, 30), q(U, 300)]), SELF, SELF_D, [BOTHW])
case("N8 the longer own wait of the two labels counts (bigdisk 20 s, bigdisk-docker 400 s, hosted 200 s): hosted",
     pool(extra=[q(B1, 20), q(SH, 400), q(U, 200)]), HOSTED, HOSTED, [BOTHW])
case("N8b the same with the labels exchanged",
     pool(extra=[q(SH, 20), q(B1, 400), q(U, 200)]), HOSTED, HOSTED, [BOTHW])
case("N9 the oldest job decides, not the number queued: 9 own jobs for 30 s, 1 hosted for 300 s: own runners",
     pool(extra=[q(SH, 30) for _ in range(9)] + [q(U, 300)]), SELF, SELF_D, [BOTHW])
case("N10 an old job in progress is no wait",
     pool(extra=[jobj(101, "in_progress", SH, 9000)]), SELF, SELF_D, [OWN, "oldest queued bigdisk 0s, bigdisk-docker 0s"])
case("N11 a created_at with fractional seconds is read",
     pool(extra=[dict(q(SH, 900), created_at=iso(900)[:-1] + ".250Z"), q(U, 60)]), HOSTED, HOSTED, [BOTHW])
for label, priv in (("private", "true"), ("visibility not read", "")):
    case(f"N12 {label}, own queued, hosted below its share and none queued: hosted",
         pool(h=9, s2q=1), HOSTED, HOSTED, [HFREE], private=priv)
    case(f"N13 {label}, own queued, hosted at its share: own runners",
         pool(h=10, s2q=1), SELF, SELF_D, [SHARE], private=priv)
    case(f"N14 {label}, both wait, hosted shorter but at its share: own runners",
         pool(h=10, extra=[q(SH, 300), q(U, 30)]), SELF, SELF_D, [SHARE], private=priv)
    case(f"N15 {label}, nothing waits for own runners, hosted free: own runners",
         pool(), SELF, SELF_D, [OWN], private=priv)
case("N16 a pull request with CI_PR_RUNNER_LABEL: a queued job of the merge queue units is no wait for it",
     pool(extra=[q(QB2, 900)]), PR_SELF, PR_SELF_D, [OWN, "(0 self-hosted queued)"], **ON_PR)
case("N17 a pull request with CI_PR_RUNNER_LABEL: a queued job of the same label is",
     pool(extra=[q(PRT, 20)]), HOSTED, HOSTED, [HFREE], **ON_PR)
case("N17b the same on bigdisk-docker", pool(extra=[q(PRT_D, 20)]), HOSTED, HOSTED, [HFREE], **ON_PR)
case("N18 a queued light job (CI_LIGHT_RUNNER=light) is no wait for the heavy units",
     pool(extra=[q(LIGHT, 900)]), PR_SELF, PR_SELF_D, [OWN], **ON_PR)
case("N19 no label set: every self-hosted job on the pools counts",
     pool(extra=[q(QB2, 900)]), HOSTED, HOSTED, [HFREE])
SAME = q(U, 60)["created_at"]
case("N20 both wait, equally long: a tie goes to own runners",
     pool(extra=[dict(q(SH), created_at=SAME), dict(q(U), created_at=SAME)]), SELF, SELF_D, [BOTHW])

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
case("C4 CI_HOSTED_SHARE 150 set, not public: 150 hosted jobs use the share",
     pool(h=150, s1q=1), SELF, SELF_D, [SHARE, "hosted 150 of 150"], hs="150", private="true")
case("C4b CI_HOSTED_SHARE 150 set, not public: 12 hosted jobs do not",
     pool(h=12, s1q=1), HOSTED, HOSTED, [HFREE, "hosted 12 of CI_HOSTED_SHARE=150"], [SHARE], hs="150", private="true")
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
      ["runs/101/jobs", 200, jobs(*[jobj(101, "in_progress", U) for _ in range(10)])]],
     SELF, SELF_D, ["::notice::", "1 of 5 entries", "lower bound", "hosted 10 of CI_HOSTED_SHARE=10"], ["::warning::"])
case("C9 a job list short of its total: a lower bound, still chosen (self-hosted), with a notice",
     pool(h=1)[:2] + [["runs/101/jobs?filter=latest&per_page=100&page=1", 200, jobs(jobj(101, "in_progress", U), total=4)],
                      ["runs/101/jobs?filter=latest&per_page=100&page=2", 200, jobs(total=4)]],
     SELF, SELF_D, ["::notice::", "runs/101/jobs?filter=latest: 1 of 4 entries", "lower bound"], ["::warning::"])
case("C12 go-qrdb #1680: runs?status=queued gives 1 of 2 entries, only hosted jobs queued: self-hosted",
     [["runs?status=queued&per_page=100&page=1", 200, runs(101, total=2)],
      ["runs?status=queued&per_page=100&page=2", 200, runs(total=2)],
      ["runs?status=in_progress", 200, runs(100)],
      ["runs/101/jobs", 200, jobs(*[jobj(101, "queued", U) for _ in range(10)])]],
     SELF, SELF_D, ["::notice::", "runs?status=queued: 1 of 2 entries", OWN],
     ["::warning::", "no complete run list"])
case("C13 a short list with a job queued on own runners alone: hosted, with the notice and no warning",
     [["runs?status=queued&per_page=100&page=1", 200, runs(101, total=2)],
      ["runs?status=queued&per_page=100&page=2", 200, runs(total=2)],
      ["runs?status=in_progress", 200, runs(100)],
      ["runs/101/jobs", 200, jobs(jobj(101, "in_progress", U), q(B1), *[jobj(101, "in_progress", B1) for _ in range(5)])]],
     HOSTED, HOSTED, ["::notice::", HFREE, "1 of 2 entries", "hosted 1 of CI_HOSTED_SHARE=10"], ["::warning::"])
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
WIN = pool(h=10)   # nothing waits for the self-hosted units: self-hosted (v1.90.0)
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
MG_NOTE = "a merge_group run; every job of this run takes the GitHub-hosted default"
case("F6 a merge_group event on a ref that is no merge queue ref: hosted, no call",
     WIN, HOSTED, HOSTED, ["::notice::", MG_NOTE], ["::warning::"], calls=0,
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
# under every value; a merge_group run has part H.
V164 = "ci-template v1.64"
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
     WIN, HOSTED, HOSTED, ["::notice::", MG_NOTE], [V164, "::warning::"], calls=0,
     event="merge_group", ref="refs/heads/gh-readonly-queue/main/pr-7-abc")
case("P7 off github.com the forge labels hold whatever POOL is",
     [], HOSTED, HOSTED, ["not github.com"], [V164, "::error::"], calls=0, server="gitea", pool="")
for label, kw in (("push to main", {}), ("same-repository pull_request", dict(event="pull_request", head="o/r", ref="refs/pull/7/merge"))):
    case(f"P8 hosted, {label}, where balanced would pick self-hosted: hosted, a notice, no call",
         WIN, HOSTED, HOSTED, ["::notice::", HOSTED_NOTE, V861], ["::warning::", "::error::"], calls=0, pool="hosted", **kw)
    case(f"P9 self-hosted, {label}, where balanced would pick hosted: self-hosted, a notice, no call",
         pool(s1q=1, s2q=1), SELF, SELF_D, ["::notice::", SELF_NOTE, V861], ["::warning::", "::error::"], calls=0,
         pool="self-hosted", **kw)
case("P10 hosted with the caps and the share unset: hosted, no warning, no error",
     WIN, HOSTED, HOSTED, [HOSTED_NOTE], ["::warning::", "::error::"], calls=0, pool="hosted", c1="", c2="", hs="")
case("P11 self-hosted with the caps and the share unset: self-hosted, the caps are not read",
     WIN, SELF, SELF_D, [SELF_NOTE], ["::warning::", "::error::"], calls=0, pool="self-hosted", c1="", c2="", hs="")
case("P12 self-hosted, a fork's pull request: hosted, no call",
     WIN, HOSTED, HOSTED, ["a fork"], [SELF_NOTE], calls=0, pool="self-hosted", event="pull_request", head="fork/r")
case("P13 self-hosted, a merge_group run without the queue label: hosted",
     WIN, HOSTED, HOSTED, [MG_NOTE], [SELF_NOTE], calls=0, pool="self-hosted",
     event="merge_group", ref="refs/heads/gh-readonly-queue/main/pr-7-abc")
case("P14 self-hosted, push to main with the main-only labels: the main-only lists",
     WIN, '["self-hosted","linux","x64","main-a"]', '["self-hosted","linux","x64","main-b"]',
     [MAIN_ONLY], [SELF_NOTE], calls=0, pool="self-hosted", ml="main-a", mld="main-b")
case("P15 hosted, push to main with the main-only labels: hosted, the labels unread",
     WIN, HOSTED, HOSTED, [HOSTED_NOTE], [MAIN_ONLY], calls=0, pool="hosted", ml="main-a", mld="main-b")

# Q. CI_QUEUE_RUNNER_LABEL (v1.67 to v1.93) is not read any more (v1.94.0,
# #4790): whatever it holds, no notice, no warning, and a push to main and a
# pull request keep their lists. A merge_group run has part H.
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
QUEUE = dict(event="merge_group", ref=QREF)
ONE_WARNING = re.compile(r"\A(?!.*::warning::.*::warning::).*::warning::", re.DOTALL)
case("Q5 same-repository pull request, label set: never taken",
     WIN, SELF, SELF_D, ["run on the Dells"], QNONE, event="pull_request", head="o/r",
     ref="refs/pull/7/merge", ql="merge-queue")
case("Q6 push to main, label set, hosted by the balance: hosted, no label",
     pool(s1q=1), HOSTED, HOSTED, [HFREE], QNONE, ql="merge-queue")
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
for p in ("self-hosted", "balanced"):
    for event in ("workflow_dispatch", "schedule", "pull_request_target"):
        case(f"Q18 {event}, label set, CI_RUNNER_POOL={p}: still hosted, no label, no call",
             WIN, HOSTED, HOSTED, [f"a {event} event", REFUSED], QNONE + ["::warning::"], calls=0, pool=p, event=event,
             head="o/r", ref="refs/heads/main", ql="merge-queue")

# H. v1.94.0 (#4790): every merge_group job is hosted, whatever CI_RUNNER_POOL
# holds; the step answers before it checks the value.
V94 = "ci-template v1.94.0"
MG_NONE = ["::warning::", "::error::", "merge-queue", REFUSED, SELF_NOTE, HOSTED_NOTE]
for vlabel, v in (("hosted", "hosted"), ("self-hosted", "self-hosted"), ("balanced", "balanced"),
                  ("unset", None), ("empty", ""), ("invalid", "Balanced")):
    for qlabel, ql in (("unset", None), ("empty", ""), ("set", "merge-queue"), ("invalid", 'bad"x')):
        case(f"H1 merge_group, CI_RUNNER_POOL {vlabel}, CI_QUEUE_RUNNER_LABEL {qlabel}: hosted, a notice, no call",
             WIN, HOSTED, HOSTED, ["::notice::", MG_NOTE, V94], MG_NONE + ["bad"], calls=0, pool=v, ql=ql, **QUEUE)
case("H2 merge_group, balanced, no queue label, the wait for own runners shorter than the hosted one: hosted",
     pool(extra=[q(SH, 30), q(U, 300)]), HOSTED, HOSTED, [MG_NOTE], MG_NONE + [BOTHW], calls=0, **QUEUE)
case("H3 merge_group, balanced, nothing in flight anywhere: hosted",
     pool(), HOSTED, HOSTED, [MG_NOTE], MG_NONE + [OWN], calls=0, **QUEUE)
for v in ("self-hosted", "balanced"):
    case(f"H4 merge_group, {v}, the main-only, pull request and queue labels all set: hosted, none of them read",
         WIN, HOSTED, HOSTED, [MG_NOTE], MG_NONE + ["main-a", "main-b", "pr-tier"], calls=0, pool=v,
         ml="main-a", mld="main-b", pl="pr-tier", ql="merge-queue", **QUEUE)
case("H5 merge_group, self-hosted, the caps and the share unset: hosted, no error",
     WIN, HOSTED, HOSTED, [MG_NOTE], MG_NONE, calls=0, pool="self-hosted", c1="", c2="", hs="", **QUEUE)
for v in ("self-hosted", "balanced"):
    case(f"H6 merge_group on refs/heads/main, label set, CI_RUNNER_POOL={v}: hosted all the same",
         WIN, HOSTED, HOSTED, [MG_NOTE], MG_NONE, calls=0, pool=v, event="merge_group", ref="refs/heads/main",
         ql="merge-queue")
# The loads of the withdrawn merge queue rule (v1.89.0): none is counted now.
for label, load in (
        ("both self-hosted caps reached and jobs of other events queued there", pool(s1=10, s1q=3, s2=10, s2q=9)),
        ("a pool job without the queue label queued 900 s", pool(extra=[jobj(101, "queued", SH, 900)])),
        ("a queue job queued 900 s", pool(extra=[jobj(101, "queued", QB2, 900)])),
        ("the same on the plain queue list", pool(extra=[jobj(101, "queued", QB1, 900)])),
        ("a queue job queued 30 s", pool(extra=[jobj(101, "queued", QB2, 30)])),
        ("a queue job queued 900 s but a hosted job queued 7200 s",
         pool(extra=[jobj(101, "queued", QB2, 900), jobj(101, "queued", U, 7200)])),
        ("an old queue job in progress", pool(extra=[jobj(101, "in_progress", QB2, 9000)]))):
    case(f"H7 merge_group, label set, {label}: hosted, no call",
         load, HOSTED, HOSTED, [MG_NOTE], MG_NONE + ["(v1.89.0)"], calls=0, ql="merge-queue", **QUEUE)

# R. v1.88.0 (#4279): CI_PR_RUNNER_LABEL is appended beside the pool label on
# a self-hosted list of a pull request or of a push to main, and on nothing
# else.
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
         pool(extra=[q(PRT)]), HOSTED, HOSTED, [HFREE], RNONE + ["::warning::"], pl="pr-tier", **kw)
    case(f"R5 {label}, an invalid label: not used, one warning, both lists unchanged",
         WIN, SELF, SELF_D, [ONE_WARNING, "CI_PR_RUNNER_LABEL='bad?x' is not a runner label", "run on the Dells"],
         ['bad"x', "from CI_PR_RUNNER_LABEL"], pl='bad"x', **kw)
case("R6 a fork's pull request, label set: hosted, no label",
     WIN, HOSTED, HOSTED, ["a fork"], RNONE + ["::warning::"], calls=0, event="pull_request", head="f/r",
     ref="refs/pull/7/merge", pl="pr-tier")
case("R7 off github.com, label set: no selection, no label",
     [], HOSTED, HOSTED, ["not github.com"], RNONE + ["::warning::"], calls=0, server="gitea", pl="pr-tier")
case("R8 merge_group, only the pull request label set: hosted, no label",
     WIN, HOSTED, HOSTED, [MG_NOTE], RNONE + ["::warning::"], calls=0, pl="pr-tier", **QUEUE)
case("R11 merge_group, the queue label set too: hosted, neither label",
     WIN, HOSTED, HOSTED, ["::notice::", MG_NOTE], RNONE + QNONE + ["::warning::"], calls=0, ql="merge-queue", pl="pr-tier", **QUEUE)
case("R9 push to main with the main-only labels, label set: the main-only lists, unchanged",
     WIN, '["self-hosted","linux","x64","main-a"]', '["self-hosted","linux","x64","main-b"]',
     [MAIN_ONLY], RNONE + ["::warning::"], calls=0, ml="main-a", mld="main-b", pl="pr-tier")
case("R10 same-repository pull request, the queue label set too: only the pull request label",
     WIN, PR_SELF, PR_SELF_D, ["::notice::", PR_NOTE], QNONE + ["::warning::"], ql="merge-queue", pl="pr-tier", **SAME_PR)

case("Q12 pull request, the queue label set: the measured choice, never a merge queue rule",
     pool(h=2), SELF, SELF_D, [OWN], ["(v1.89.0)"], event="pull_request", head="o/r", ref="refs/pull/7/merge", ql="merge-queue")
case("Q13 pull request, the queue label set, a job waiting for own runners: hosted by the measured choice",
     pool(s1q=1), HOSTED, HOSTED, [HFREE], ["merge queue"], event="pull_request", head="o/r", ref="refs/pull/7/merge", ql="merge-queue")

print(f"{'ALL PASS' if not FAILS else f'{FAILS} FAILED'}")
sys.exit(1 if FAILS else 0)
