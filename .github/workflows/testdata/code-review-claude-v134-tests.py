"""code-review-claude-template v1.3.4 and code-review-on-ci-template v1.1.1
(F4, F5, F7, F8):

  B  F5: the fetch step, run against a stub API: a diff with a
     `Binary files ... differ` or `GIT binary patch` entry ends
     `verdict=unavailable` with the count and writes no prompt; a text
     diff sets no verdict and writes the prompt.
  H  F7: the Claude step, run against a slow stub executor: when the
     pull request's head moves (or it closes) while the executor works,
     the executor call is dropped and the step ends `verdict=reviewed`;
     a head that stays reaches the filed verdict.
  R  F4: the finish job on a Claude approval: a Code Review run still
     running is watched until it ends; red, its failed jobs are re-run;
     green, its hosted gate is re-run (v1.3.12: it may only have waited
     for the review), and nothing when no hosted gate ran in it; the newest
     run counts, whichever ended first; still running after RUN_WAIT, the error
     comment and red.
  T  F8: no run block of either workflow puts the token on a command
     line (`Authorization: Bearer $...` only in a printf to a header
     file), and the on-ci step run against a stub curl passes no token in
     any argument.
  S  the versions: line 1 of each template, the README rows.

Run: python3 -I software/templates/github-actions/testdata/code-review-claude-v134-tests.py
"""
import json
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
GA = os.path.dirname(HERE)
CL = open(os.path.join(GA, "code-review-claude.yml")).read()
OC = open(os.path.join(GA, "code-review-on-ci.yml")).read()
# The template table (README.md) is the template repository's; a project's copy
# (.github/workflows/testdata/) has none, so its row check runs there only.
HANDBOOK = os.path.basename(GA) == "github-actions" and os.path.basename(os.path.dirname(GA)) == "templates"
README = open(os.path.join(GA, "README.md")).read() if HANDBOOK else None
FAILS = []
H = "a" * 40
B = "b" * 40
U = "reviewer-app[bot]"
IMG = "registry.invalid/claude@sha256:" + "0" * 64


def check(cond, msg):
    print(("ok   " if cond else "FAIL ") + msg)
    if not cond:
        FAILS.append(msg)


def once(pattern, text, what):
    m = re.findall(pattern, text, re.S)
    if len(m) != 1:
        print(f"FAIL {what}: {len(m)} matches")
        sys.exit(1)
    return m[0]


def job(src, name):
    return once(r"\n  " + re.escape(name) + r":\n(.*?)(?=\n  [a-z][a-z0-9-]*:\n|\Z)", src, f"the job '{name}'")


def step(text, name):
    return once(r"\n      - name: " + re.escape(name) + r"\n(.*?)(?=\n      - name: |\Z)", text, f"the step '{name}'")


def run_of(stp):
    return once(r"\n        run: \|\n(.*?)(?=\n\S|\n        [a-z-]+:|\Z)", "\n" + stp + "\n", "a run block")


def run_blocks(src):
    return re.findall(r"\n        run: \|\n(.*?)(?=\n\S|\n        [a-z-]+:|\n      - name: |\Z)", src, re.S)


def bash(script, env, path_dir=None, timeout=120):
    e = {"PATH": (f"{path_dir}:" if path_dir else "") + os.environ.get("PATH", "/usr/bin:/bin")}
    e.update(env)
    r = subprocess.run(["bash", "-c", script], capture_output=True, text=True, timeout=timeout, env=e)
    return r.returncode, r.stdout + r.stderr


def stub_dir(d, routes, delay=0):
    """A curl stub on PATH. routes: [[method, url-substring, status, body or [bodies served in turn]]], first match.
    A --unix-socket call sleeps `delay` seconds first. With -w the status follows the body; with -f a non-2xx exits 22.
    Each call is logged to calls.jsonl."""
    sd = pathlib.Path(d, "bin")
    sd.mkdir(exist_ok=True)
    pathlib.Path(d, "routes.json").write_text(json.dumps(routes))
    pathlib.Path(d, "calls.jsonl").write_text("")
    st = sd / "curl"
    st.write_text("#!/usr/bin/env python3\n" + r'''
import json, os, shutil, sys, time
a = sys.argv[1:]
d = os.environ["STUB_DIR"]
m, url, out, data, sock, i = "GET", "", None, None, None, 0
while i < len(a):
    x = a[i]
    if x == "-X": m = a[i + 1]; i += 1
    elif x == "-o": out = a[i + 1]; i += 1
    elif x == "--data-binary": data = a[i + 1][1:]; i += 1
    elif x == "--unix-socket": sock = a[i + 1]; i += 1
    elif x.startswith("http"): url = x
    i += 1
if sock:
    time.sleep(''' + str(delay) + r''')
calls = [json.loads(l) for l in open(f"{d}/calls.jsonl")]
with open(f"{d}/calls.jsonl", "a") as f:
    f.write(json.dumps({"m": m, "url": url, "sock": sock, "args": a}) + "\n")
st, body = 404, "{}"
for k, (rm, sub, s, b) in enumerate(json.load(open(f"{d}/routes.json"))):
    if rm == m and sub in url:
        if isinstance(b, list) and b and isinstance(b[0], dict) and "_seq" in b[0]:
            n = sum(1 for c in calls if c["m"] == m and sub in c["url"])
            b = b[min(n, len(b) - 1)]["_seq"]
        st, body = s, (b if isinstance(b, str) else json.dumps(b)); break
if out: open(out, "w").write(body)
else: sys.stdout.write(body)
if "-w" in a: sys.stdout.write(str(st))
elif "-f" in a or "-fsS" in a:
    sys.exit(0 if 200 <= st < 300 else 22)
''')
    st.chmod(0o755)
    return str(sd)


def calls(d):
    return [json.loads(l) for l in pathlib.Path(d, "calls.jsonl").read_text().splitlines() if l.strip()]


def seq(*bodies):
    return [{"_seq": b} for b in bodies]


rcj = job(CL, "review-claude")

# ---- B: F5, binary entries are not sent to Claude ------------------------
frun = run_of(step(rcj, "Read the change"))
PR = {"state": "open", "draft": False, "head": {"sha": H, "repo": {"full_name": "o/r"}}, "title": "T", "body": "x"}
TEXT = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n"
for label, diff, want in (
        ("a text diff", TEXT, None),
        ("a Binary files entry", TEXT + "diff --git a/l.png b/l.png\nBinary files a/l.png and b/l.png differ\n", "1 binary entries"),
        ("a new binary file", "diff --git a/x.jar b/x.jar\nnew file mode 100644\nBinary files /dev/null and b/x.jar differ\n" + TEXT, "1 binary entries"),
        ("a GIT binary patch", "diff --git a/b b/b\nGIT binary patch\nliteral 3\nKcmZ>\n\ndiff --git a/c b/c\nBinary files a/c and b/c differ\n", "2 binary entries"),
        ("text that names a binary file", TEXT.replace("+y", "+Binary files a/x and b/x differ"), None)):
    with tempfile.TemporaryDirectory() as d:
        pd = stub_dir(d, [["GET", "/pulls/7/reviews", 200, []], ["GET", "/pulls/7", 200, PR], ["GET", "/compare/", 200, diff]])
        pathlib.Path(d, "out").write_text("")
        rc, out = bash(frun, {"RUNNER_TEMP": d, "GITHUB_OUTPUT": f"{d}/out", "GITHUB_REPOSITORY": "o/r", "PR_NUM": "7", "EVENT_SHA": H,
                              "BASE_SHA": B, "REPO_API": "https://api.github.com/repos/o/r", "GH_READ": "tok-read", "REVIEWER": U, "STUB_DIR": d}, pd)
        o = pathlib.Path(d, "out").read_text()
        prompt = pathlib.Path(d, "claude-review/prompt.md").exists()
        if want:
            ok = rc == 0 and "verdict=unavailable\n" in o and want in o and "Claude cannot read" in o and not prompt
        else:
            ok = rc == 0 and "verdict=" not in o and prompt
        ok = ok and all("tok-read" not in " ".join(c["args"]) for c in calls(d))
        check(ok, f"B the fetch step: {label} -> {want or 'reviewed by Claude'} ({rc} {o!r} {out[-200:]!r})")

# ---- H: F7, a review of a head the PR has left is dropped ---------------
crun = run_of(step(rcj, "Review the change with Claude"))
check("HEAD_POLL: 60" in step(rcj, "Review the change with Claude"), "H the head is read every 60 s while the executor works")
NONCE = "0123456789abcdef01234567"
FILED = [{"user": {"login": U}, "commit_id": H, "state": "APPROVED", "submitted_at": "2999-01-01T00:00:00Z",
          "body": f"<!-- claude-review:verdict head={H} model=claude-opus-5-6 -->\nx"}]
EXEC = {"exit": 0, "stdout": json.dumps({"result": "x", "usage": {"input_tokens": 1, "output_tokens": 1}})}
for label, pulls, delay, want in (
        ("the head moves while Claude reviews", seq(PR, {**PR, "head": {"sha": B, "repo": {"full_name": "o/r"}}}), 6, "reviewed"),
        ("the PR closes while Claude reviews", seq({**PR, "state": "closed"}), 6, "reviewed"),
        ("the PR cannot be read: keep waiting", None, 3, "APPROVE"),
        ("the head stays", seq(PR), 3, "APPROVE")):
    with tempfile.TemporaryDirectory() as d:
        sock = os.path.join(d, "x.sock")
        srv = socket.socket(socket.AF_UNIX)
        srv.bind(sock)
        cw = pathlib.Path(d, "claude-review")
        (cw / "data").mkdir(parents=True)
        (cw / "nonce").write_text(NONCE + "\n"); (cw / "prompt.md").write_text("P\n")
        (cw / "data/change.diff").write_text("diff\n"); (cw / "data/pr.md").write_text("Title: T\n")
        routes = [["POST", "http://review-executor/v1/review", 200, EXEC], ["GET", "/pulls/7/reviews", 200, FILED]]
        if pulls is not None:
            routes.append(["GET", "/pulls/7", 200, pulls])
        pd = stub_dir(d, routes, delay=delay)
        for x in ("out", "sum"):
            pathlib.Path(d, x).write_text("")
        rc, out = bash(crun, {"RUNNER_TEMP": d, "GITHUB_OUTPUT": f"{d}/out", "GITHUB_STEP_SUMMARY": f"{d}/sum", "GITHUB_REPOSITORY": "o/r",
                              "PR_NUM": "7", "EVENT_SHA": H, "GITHUB_RUN_ID": "99", "GITHUB_RUN_ATTEMPT": "1", "CLAUDE_MODEL": "claude-opus-5-6",
                              "CLAUDE_REVIEW_SOCKET": sock, "CLAUDE_REVIEW_IMAGE": IMG, "CLAUDE_EXEC_TIMEOUT": "1860", "STUB_DIR": d,
                              "REPO_API": "https://api.github.com/repos/o/r", "GH_READ": "tok-read", "REVIEWER": U, "ROUND": "2",
                              "BASE_REF": "main", "CAUSE": "selected", "RUN_URL": "https://x/run", "HEAD_POLL": "1"}, pd)
        srv.close()
        o = pathlib.Path(d, "out").read_text()
        cs = calls(d)
        ok = rc == 0 and f"verdict={want}\n" in o and all("tok-read" not in " ".join(c["args"]) for c in cs)
        ok = ok and not (cw / "request.tar").exists() and not (cw / "gha.hdr").exists()
        if want == "reviewed":
            ok = ok and not any("/reviews" in c["url"] for c in cs) and "review is dropped" in out
        else:
            ok = ok and any(c["m"] == "GET" and c["url"].endswith("/pulls/7") for c in cs)
        check(ok, f"H the Claude step: {label} -> {want} ({rc} {o!r} {out[-240:]!r})")

# ---- R: F4, the finish job watches a run that is still going -------------
fj = job(CL, "finish")
check("RUN_WAIT: 420" in fj and "timeout-minutes: 10" in fj, "R the finish job waits at most 420 s for the run, inside its 10 minutes")
frunf = run_of(step(fj, "Re-run the required check, or report why Claude gave no verdict"))
GATE = {"id": 77, "name": "Code Review (codex)", "conclusion": "success", "labels": ["ubuntu-latest"]}
CODEX = {"id": 78, "name": "Code Review (codex)", "conclusion": "success", "labels": ["codex"]}
OTHER = {"id": 79, "name": "Code Review status", "conclusion": "success", "labels": ["ubuntu-latest"]}
RUN = {"id": 12, "run_number": 4, "status": "in_progress", "conclusion": None, "display_title": "Code Review: PR #7 into main at x"}
with tempfile.TemporaryDirectory() as d:
    sd = pathlib.Path(d, "sbin"); sd.mkdir()
    (sd / "sleep").write_text("#!/bin/sh\nexit 0\n"); (sd / "sleep").chmod(0o755)
    GREEN = {**RUN, "status": "completed", "conclusion": "success"}
    OLDRED = {**RUN, "id": 11, "run_number": 3, "status": "completed", "conclusion": "failure"}
    OLDLIVE = {**OLDRED, "status": "in_progress", "conclusion": None}
    J = {"jobs": [OTHER, GATE]}
    RED = {**RUN, "status": "completed", "conclusion": "failure"}
    REDJ = {"jobs": [OTHER, {**GATE, "conclusion": "failure"}]}
    CASES = [("APPROVE",) + c for c in (
            ("still going, then red", [RUN], seq({**RUN, "status": "in_progress"}, {**RUN, "status": "completed", "conclusion": "failure"}), J, 200, 201, "420", 0, "rerun"),
            ("still going, then green", [RUN], seq(GREEN), J, 200, 201, "420", 0, "gate"),
            ("green, an older run's review failed before it", [GREEN, OLDRED], seq(GREEN), J, 200, 201, "420", 0, "gate"),
            ("green, an older run's review still going", [OLDLIVE, GREEN], seq(GREEN), J, 200, 201, "420", 0, "gate"),
            ("green, only the codex runner's job has the name", [GREEN], seq(GREEN), {"jobs": [OTHER, CODEX]}, 200, 201, "420", 0, "none"),
            ("green, both jobs", [GREEN], seq(GREEN), {"jobs": [GATE, CODEX]}, 200, 201, "420", 0, "gate"),
            ("green, its jobs unreadable", [GREEN], seq(GREEN), {}, 500, 201, "420", 1, "cannot be read"),
            ("green, the re-run refused", [GREEN], seq(GREEN), J, 200, 403, "420", 1, "failed"),
            ("still going after RUN_WAIT", [RUN], seq({**RUN}), J, 200, 201, "0", 1, "comment"))]
    # v1.3.15: a change request re-runs the hosted gate that ended green while it waited, and nothing else.
    CASES += [("REQUEST_CHANGES",) + c for c in (
            ("green", [GREEN], seq(GREEN), J, 200, 201, "420", 0, "gate"),
            ("still going, then green", [RUN], seq(GREEN), J, 200, 201, "420", 0, "gate"),
            ("red by another job, its gate green", [RED], seq(RED), J, 200, 201, "420", 0, "gate"),
            ("red, its gate red", [RED], seq(RED), REDJ, 200, 201, "420", 0, "nothing"),
            ("green, only the codex runner's job has the name", [GREEN], seq(GREEN), {"jobs": [OTHER, CODEX]}, 200, 201, "420", 0, "nothing"),
            ("missing", [], seq(GREEN), J, 200, 201, "420", 0, "nothing"),
            ("green, its jobs unreadable", [GREEN], seq(GREEN), {}, 500, 201, "420", 1, "cannot be read"),
            ("green, the re-run refused", [GREEN], seq(GREEN), J, 200, 403, "420", 1, "failed"),
            ("still going after RUN_WAIT", [RUN], seq({**RUN}), J, 200, 201, "0", 1, "comment"))]
    CASES += [("REQUEST_CHANGES", "green, REVIEW_GATE=status", [GREEN], seq(GREEN), J, 200, 201, "420", 0, "gate")]
    for verdict, label, runs, later, jobs, jst, pst, wait, rc_want, want in CASES:
        pd = stub_dir(d, [["GET", "/actions/workflows/code-review.yml/runs", 200, {"workflow_runs": runs}],
                          ["GET", "/actions/runs/12/jobs", jst, jobs], ["POST", "/actions/jobs/77/rerun", pst, ""],
                          ["GET", "/actions/runs/12", 200, later], ["POST", "/rerun-failed-jobs", 201, ""],
                          ["GET", "/issues/7/comments", 200, []], ["POST", "/issues/7/comments", 201, {}]])
        env = {"REPO_API": "https://api.github.com/repos/o/r", "PR_NUM": "7", "EVENT_SHA": H, "GH_TOKEN": "<tok-finish>", "RUN_URL": "https://x/run",
               "WAIT_RESULT": "success", "WAIT_STATE": "review", "WAIT_WHY": "", "CLAUDE_RESULT": "success", "CLAUDE_VERDICT": verdict,
               "CLAUDE_WHY": "", "CAUSE": "selected", "STUB_DIR": d, "GITHUB_RUN_ID": "99", "GITHUB_REPOSITORY": "o/r", "DEFAULT_BRANCH": "main",
               "ROUND_RUN": "11", "WAIT_NOTES": "", "RUN_WAIT": wait, "REVIEW_GATE": "status" if "status" in label else ""}
        rc, out = bash(frunf, env, f"{sd}:{pd}")
        cs = [c for c in calls(d) if c["m"] != "GET"]
        if want == "rerun":
            ok = len(cs) == 1 and cs[0]["url"].endswith("/actions/runs/12/rerun-failed-jobs")
        elif want == "gate":
            ok = len(cs) == 1 and cs[0]["url"].endswith("/actions/jobs/77/rerun")
        elif want in ("cannot be read", "failed"):
            ok = cs[-1]["url"].endswith("/issues/7/comments") and len(cs) == (1 if want == "cannot be read" else 2) and want in out
        elif want == "nothing":
            ok = cs == [] and "Claude requested changes" in out
        elif want == "none":
            ok = cs == [] and "is green" in out
        else:
            ok = len(cs) == 1 and cs[0]["m"] == "POST" and cs[0]["url"].endswith("/issues/7/comments") and "still running after 0s" in out
        ok = ok and rc == rc_want and all("<tok-finish>" not in " ".join(c["args"]) for c in calls(d))
        check(ok, f"R the finish job: Claude {verdict}, the run {label} -> {want}, rc {rc_want} ({rc} {out[-240:]!r})")

# ---- T: F8, no token on a command line ----------------------------------
for name, src in (("code-review-claude.yml", CL), ("code-review-on-ci.yml", OC)):
    bad = []
    for blk in run_blocks(src):
        for ln in blk.split("\n"):
            if re.search(r"Bearer \$", ln):
                bad.append(ln.strip())
    check(bad == [], f"T {name}: the token reaches curl from a header file only ({bad[:2]})")
ocj = job(OC, "rerun")
orun = run_of(step(ocj, "Re-run the Code Review runs that waited for CI Gate"))
check(orun.count('-H @"$HDR"') == 3 and "HDR=$(umask 077; mktemp)" in orun and "trap 'rm -f \"$HDR\"' EXIT" in orun,
      "T code-review-on-ci.yml: its three curl calls (v1.1.3 adds the whole-run re-run) read a 0600 header file that is removed on exit")
with tempfile.TemporaryDirectory() as d:
    CI = {"check_runs": [{"name": "CI Gate", "app": {"slug": "github-actions"}, "status": "completed", "conclusion": "success"}]}
    pd = stub_dir(d, [["GET", "/check-runs", 200, CI], ["GET", "/pulls", 200, []]])
    rc, out = bash(orun, {"HEAD_SHA": H, "GH_TOKEN": "<tok-on-ci-run>", "API": "https://api.github.com/repos/o/r", "GUARD_STEP": "g",
                          "RERUN_WAIT": "0", "RERUN_MAX_ATTEMPT": "5", "POLL": "1", "STUB_DIR": d}, pd)
    cs = calls(d)
    check(rc == 0 and len(cs) == 2 and all("<tok-on-ci-run>" not in " ".join(c["args"]) for c in cs) and "No open PR" in out,
          f"T code-review-on-ci.yml, run: no argument carries the token ({rc} {len(cs)} {out[-200:]!r})")

# ---- S: versions -----------------------------------------------------------
CV = r"v1\.(3\.([6-9]|[1-9][0-9])|([4-9]|[1-9][0-9])\.[0-9]+)"  # v1.3.6 or later
check(re.match(r"# code-review-claude-template: " + CV + " ", CL) is not None, "S code-review-claude.yml is v1.3.6 or later")
OC_V = r"v1\.(1\.([3-9]|[1-9][0-9])|([2-9]|[1-9][0-9])\.[0-9]+)"  # v1.1.3 or later
check(re.match(r"# code-review-on-ci-template: " + OC_V + " ", OC) is not None, "S code-review-on-ci.yml is v1.1.3 or later")
if HANDBOOK:
    check(re.search(r"\| `code-review-claude\.yml` \| " + CV + r" \|", README) is not None and re.search(r"\| `code-review-on-ci\.yml` \| " + OC_V + r" \|", README) is not None, "S the README rows are v1.3.6 and v1.1.3, or later")

print()
if FAILS:
    print(f"FAILED: code-review-claude v1.3.4 tests, {len(FAILS)} failures")
    sys.exit(1)
print("PASSED: code-review-claude v1.3.4 tests, 0 failures")
