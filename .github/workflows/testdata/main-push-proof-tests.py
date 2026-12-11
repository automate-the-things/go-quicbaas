"""Behavioural tests of the schedule guard's main-push proof on github.com
(ci-template v1.72, #3212): preflight's `Is a main push run of this
workflow in flight?` step, run under bash with a fake curl on PATH that
answers from canned replies.

  S0      shape: the guard's env names GH_RUNS_API and GH_REPO_API from
          github.api_url, preflight has actions: read, and every test job
          runs only on verdict `run`.
  P1      a push to main whose commit has a successful merge_group run
          with a green CI Gate and Integration job is `proven`, with that
          run as the proof.
  P2-P5   no proof: an Integration job that failed, no CI Gate job, no
          Integration job, a run on another commit: verdict `run`.
  R1-R3   a failed read (the run list not 200, a reply with no run list,
          the job list not 200): verdict `run`, proof empty, a warning.
  N1-N4   never proven, and no API call: a schedule run (the nightly), a
          pull_request, a push to another branch, no job token.
  F1      off github.com the forge's tree proof is still the one read.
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
GUARD = "Is a main push run of this workflow in flight?"
SHA = "a" * 40
FAILS = []

FAKE_CURL = r"""#!/bin/bash
out= url=
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift 2;;
    -w|-H|--max-time) shift 2;;
    -*) shift;;
    *) url=$1; shift;;
  esac
done
echo "$url" >> "$FAKE_DIR/urls"
case "$url" in
  *event=merge_group*) k=runs;;
  */jobs*) k=jobs;;
  *) k=other;;
esac
f="$FAKE_DIR/$k"
if [ ! -f "$f" ]; then printf 404; exit 0; fi
head -n 1 "$f" | tr -d '\n'
tail -n +2 "$f" > "$out"
"""


def check(cond, msg):
    print(("ok   " if cond else "FAIL ") + msg)
    if not cond:
        FAILS.append(msg)


def step_script(text, name):
    m = re.search(r"\n      - name: " + re.escape(name) + r"\n(?:        [^\n]*\n|          [^\n]*\n)*?        run: \|\n((?:          [^\n]*\n|\n)*)", text)
    if not m:
        sys.exit("FAIL: no step " + name)
    return "\n".join(line[10:] for line in m.group(1).splitlines()) + "\n"


def job_block(name):
    i = TEXT.find("\n  " + name + ":\n")
    if i < 0:
        sys.exit("FAIL: no job " + name)
    m = re.compile(r"\n  [a-z][\w-]*:\n").search(TEXT, i + 1)
    return TEXT[i:m.start() if m else len(TEXT)]


def mg_runs(*runs):
    return {"total_count": len(runs), "workflow_runs": [
        {"id": i, "event": "merge_group", "head_sha": sha, "conclusion": "success"} for i, sha in runs]}


def jobs(*named):
    return {"total_count": len(named), "jobs": [{"name": n, "conclusion": c} for n, c in named]}


GREEN = jobs(("Preflight [changed files, schedule guard, architecture gates]", "success"),
             ("CI Gate", "success"), ("Integration (1/2)", "success"), ("Integration (2/2)", "success"))


def run_guard(script, event="push", ref="refs/heads/main", server="https://github.com",
              token="placeholder", runs=None, job_list=None):
    with tempfile.TemporaryDirectory() as d:
        bindir = os.path.join(d, "bin")
        os.mkdir(bindir)
        curl = os.path.join(bindir, "curl")
        with open(curl, "w") as f:
            f.write(FAKE_CURL)
        os.chmod(curl, stat.S_IRWXU)
        for key, reply in (("runs", runs), ("jobs", job_list)):
            if reply is not None:
                code, body = reply
                with open(os.path.join(d, key), "w") as f:
                    f.write(f"{code}\n{body if isinstance(body, str) else json.dumps(body)}\n")
        out = os.path.join(d, "output")
        open(out, "w").close()
        env = {"PATH": bindir + ":" + os.environ.get("PATH", "/usr/bin:/bin"),
               "FAKE_DIR": d, "RUNNER_TEMP": d, "GITHUB_OUTPUT": out, "HOLD": "",
               "EVENT": event, "SERVER": server, "REF": ref, "HEAD_REF": "", "SHA": SHA,
               "RUNS_API": "https://forge.example/api/v1/repos/o/r/actions/workflows/ci.yml/runs",
               "REPO_API": "https://forge.example/api/v1/repos/o/r",
               "GH_RUNS_API": "https://api.github.com/repos/o/r/actions/workflows/ci.yml/runs",
               "GH_REPO_API": "https://api.github.com/repos/o/r",
               "JOB_TOKEN": token, "BOT": ""}
        r = subprocess.run(["bash", "-c", script], env=env, capture_output=True, text=True)
        o = open(out).read()
        p = os.path.join(d, "urls")
        urls = open(p).read().split() if os.path.exists(p) else []
    v = re.search(r"^verdict=(.*)$", o, re.M)
    pf = re.search(r"^proof=(.*)$", o, re.M)
    return (v.group(1) if v else None), (pf.group(1) if pf else None), r.stdout + r.stderr, urls


def main():
    guard = step_script(TEXT, GUARD)
    check("${{" not in guard, "S0 the guard step's script reads only env")
    pre = job_block("preflight")
    check("      actions: read\n" in pre, "S0 preflight has actions: read")
    check("          GH_RUNS_API: ${{ github.api_url }}/repos/${{ github.repository }}/actions/workflows/ci.yml/runs\n" in pre,
          "S0 the guard's env has GH_RUNS_API")
    check("          GH_REPO_API: ${{ github.api_url }}/repos/${{ github.repository }}\n" in pre,
          "S0 the guard's env has GH_REPO_API")
    check("      verdict: ${{ steps.guard.outputs.verdict }}\n" in pre and "      proof: ${{ steps.guard.outputs.proof }}" in pre,
          "S0 preflight exports verdict and proof")
    for job in ("lint", "image", "unit", "coverage", "unit-pass", "unit-passes", "lint-gates", "integration"):
        iff = re.search(r"\n    if: \$\{\{(.*)\}\}", job_block(job))
        check(iff is not None and "needs.preflight.outputs.verdict == 'run'" in iff.group(1),
              f"S0 {job} runs only on verdict run, so a proven push skips it")

    v, p, out, urls = run_guard(guard, runs=(200, mg_runs((5, SHA), (7, SHA))), job_list=(200, GREEN))
    check(v == "proven" and p == "7", f"P1 a green merge_group run on the commit proves it: {v!r} {p!r} {out[-300:]}")
    check(any("event=merge_group" in u and f"head_sha={SHA}" in u and u.startswith("https://api.github.com/") for u in urls)
          and any(u == "https://api.github.com/repos/o/r/actions/runs/7/jobs?per_page=100" for u in urls),
          f"P1 the proof reads github.com's REST API, newest run first: {urls}")

    red = jobs(("CI Gate", "success"), ("Integration (1/2)", "success"), ("Integration (2/2)", "failure"))
    v, p, out, _ = run_guard(guard, runs=(200, mg_runs((7, SHA))), job_list=(200, red))
    check(v == "run" and p == "", f"P2 a failed Integration job proves nothing: {v!r} {p!r}")
    v, p, out, _ = run_guard(guard, runs=(200, mg_runs((7, SHA))), job_list=(200, jobs(("Integration (1/2)", "success"))))
    check(v == "run" and p == "", f"P3 a run with no CI Gate job proves nothing: {v!r} {p!r}")
    v, p, out, _ = run_guard(guard, runs=(200, mg_runs((7, SHA))), job_list=(200, jobs(("CI Gate", "success"))))
    check(v == "run" and p == "", f"P4 a run with no Integration job proves nothing: {v!r} {p!r}")
    v, p, out, _ = run_guard(guard, runs=(200, mg_runs((7, "b" * 40))), job_list=(200, GREEN))
    check(v == "run" and p == "", f"P5 a merge_group run on another commit proves nothing: {v!r} {p!r}")

    v, p, out, _ = run_guard(guard, runs=(500, {}), job_list=(200, GREEN))
    check(v == "run" and p == "" and "could not be read" in out, f"R1 a run list that is not 200 runs the full tier: {v!r} {p!r}")
    v, p, out, _ = run_guard(guard, runs=(200, {"message": "x"}), job_list=(200, GREEN))
    check(v == "run" and p == "" and "could not be read" in out, f"R2 a reply with no run list runs the full tier: {v!r} {p!r}")
    v, p, out, _ = run_guard(guard, runs=(200, mg_runs((7, SHA))), job_list=(502, {}))
    check(v == "run" and p == "" and "could not be read" in out, f"R3 a job list that is not 200 runs the full tier: {v!r} {p!r}")

    for n, kw, what in (("N1", {"event": "schedule"}, "a schedule run (the nightly)"),
                        ("N2", {"event": "pull_request", "ref": "refs/pull/1/merge"}, "a pull_request run"),
                        ("N3", {"ref": "refs/heads/feature"}, "a push to another branch"),
                        ("N4", {"token": ""}, "a push to main with no job token")):
        v, p, out, urls = run_guard(guard, runs=(200, mg_runs((7, SHA))), job_list=(200, GREEN), **kw)
        check(v == "run" and p == "" and urls == [], f"{n} {what} is never proven and reads no API: {v!r} {p!r} {urls}")

    v, p, out, urls = run_guard(guard, server="https://forge.example", runs=(200, mg_runs((7, SHA))), job_list=(200, GREEN))
    check(v == "run" and urls and all(u.startswith("https://forge.example/") for u in urls)
          and not any("event=merge_group" in u for u in urls),
          f"F1 off github.com the forge's tree proof is read, not mgproof: {v!r} {urls}")

    if FAILS:
        print(f"\n{len(FAILS)} check(s) failed")
        sys.exit(1)
    print("\nall checks passed")


if __name__ == "__main__":
    main()
