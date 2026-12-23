#!/usr/bin/env python3
"""ci-integration-shards.py: the integration shards a pull request's diff needs (#3518).

    IT_BUILD_TAGS="$(make -s print-INTEGRATION_BUILD_TAGS)" ci-integration-shards.py tags
        print the two build tag sets the integration suite compiles with,
        comma separated, one per line: `integration` and every tag of
        IT_BUILD_TAGS (the Makefile's INTEGRATION_BUILD_TAGS, which builds
        the quicbaasd nodes and the Ollama phases), then the same without
        rag and gpu (the phase-1 test binaries). An empty IT_BUILD_TAGS
        exits 1.

    ci-integration-shards.py integration --files CHANGED --graph GRAPH
        print, one per line in `shard_packages.sh --list` order, the
        integration shards the changed files (CHANGED: one repository-relative
        path per line, `git diff --name-only --no-renames BASE...HEAD`) need.
        GRAPH is the output, in the toolchain image, of one run of

          go list -e -test -tags "$TAGS" \\
            -f '{{.ImportPath}}{{"\\t"}}{{.Incomplete}}{{"\\t"}}{{join .Deps " "}}' \\
            ./test/integration/... ./cmd/quicbaasd ./cmd/quicbaas

        for each line TAGS of `ci-integration-shards.py tags`, concatenated: a
        package listed twice imports what either run lists.

        Why each shard was chosen goes to stderr.

The rule, in order, for each changed file:

  - Documentation (docs/, changelog.d/, a top-level *.md file, any README.md)
    selects nothing.
  - go.mod, go.sum, go.work, Makefiles, *.mk, compose files, Dockerfiles,
    .github/, scripts/, a file directly in test/integration/, a file
    directly in the repository root (or its testdata/) that is not a .go
    file, and any file outside a Go package directory select every shard.
  - A file under test/integration/<dir>/ selects the shard that runs its
    package (`shard_packages.sh --select`). A test file of
    test/integration/cli selects the one cli shard whose cli_files lists it
    when no other file of the package names what it declares, at head or in
    the base revision $SHARD_SELECT_BASE names (#3499; with no readable
    base, every cli shard); every
    other file of test/integration/cli selects every cli shard, which share
    one package, its TestMain and its helpers.
  - A file of a package cmd/quicbaasd or test/integration/certfixture/cmd
    (the certificate generator every stack's certs-init runs) imports
    selects every shard: every shard's compose stack runs quicbaasd nodes
    and that generator.
  - A file of a package an integration package imports, directly or
    transitively (its test files included), selects that package's shard.
  - A file of a package cmd/quicbaas imports selects every shard whose
    packages drive the quicbaas CLI binary (CLI_DRIVER_RE in their own files).
  - A _test.go file reaches only its own package's test binary: one under
    test/integration/ selects what `--select` says (a cli one the cli shard
    that lists it, or every cli shard); cmd/quicbaasd's select
    its shard; any other selects nothing.

Any doubt selects every shard: a CHANGED or GRAPH file that cannot be read,
an empty diff, a graph that is empty, names an incomplete package or lacks a
binary or the certificate generator, a shard script that fails, a shard that runs no package of the graph,
an integration package whose files cannot be read, or no package that
drives the CLI.
"""

import os
import re
import subprocess
import sys

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SHARD_SCRIPT = os.path.join("test", "integration", "shard_packages.sh")

DOCS_RE = re.compile(r"^(docs/|changelog\.d/|[^/]+\.md$)|(^|/)README\.md$")
ALL_RE = re.compile(
    r"(^|/)go\.(mod|sum|work|work\.sum)$"
    r"|(^|/)(GNU)?[Mm]akefile[^/]*$|\.mk$"
    r"|(^|/)[^/]*compose[^/]*\.ya?ml$"
    r"|(^|/)Dockerfile[^/]*$|(^|/)\.dockerignore$"
    r"|^\.github/|^scripts/|^test/integration/[^/]+$"
)
# A package's own Go files run the quicbaas CLI binary when they name its
# path, its build, its location variables or the helpers that run it.
CLI_DRIVER_RE = re.compile(
    r"bin/quicbaas\"|cmd/quicbaas/|QUICBAAS_CLI_PATH|QUICBAAS_BINARY"
    r"|NewCLIExecutor\(|RunMultiProtocolTest\("
)


class Doubt(Exception):
    """Raised when the selection cannot be trusted: every shard runs."""


def module_path(root):
    with open(os.path.join(root, "go.mod"), encoding="utf-8") as f:
        for line in f:
            words = line.split()
            if len(words) >= 2 and words[0] == "module":
                return words[1]
    raise Doubt("go.mod declares no module")


def shard_list(root):
    out = run_shard_script(root, ["--list"], "")
    shards = out.split()
    if not shards:
        raise Doubt("shard_packages.sh --list printed no shard")
    return shards


def run_shard_script(root, args, stdin):
    p = subprocess.run(
        ["sh", os.path.join(root, SHARD_SCRIPT)] + args,
        input=stdin, capture_output=True, text=True, cwd=root, check=False,
    )
    if p.returncode != 0:
        raise Doubt("shard_packages.sh %s exited %d: %s" % (" ".join(args), p.returncode, p.stderr.strip()))
    return p.stdout


def normalize(path):
    """The package a go list -test entry belongs to: `p [p.test]`, `p_test`
    and `p.test` are all package p."""
    path = path.split(" [", 1)[0]
    for suffix in (".test", "_test"):
        if path.endswith(suffix):
            return path[: -len(suffix)]
    return path


def read_graph(text):
    """Map each listed package to itself and everything it (or its test
    binary) imports."""
    deps = {}
    for line in text.splitlines():
        if not line.strip():
            continue
        fields = line.split("\t")
        if len(fields) != 3:
            raise Doubt("graph line is not path<TAB>incomplete<TAB>deps: %r" % line[:120])
        path, incomplete, imports = fields
        if incomplete != "false":
            raise Doubt("go list could not load %s" % path)
        key = normalize(path)
        deps.setdefault(key, {key}).update(normalize(d) for d in imports.split())
    if not deps:
        raise Doubt("the graph is empty")
    return deps


def suite_tags(value):
    """The two tag sets the integration suite compiles with, from the
    Makefile's INTEGRATION_BUILD_TAGS (space separated): every tag, for the
    quicbaasd nodes and the Ollama phases, then every tag but rag and gpu,
    for the phase-1 test binaries (docker-compose.integration.yml
    BASE_TAGS)."""
    tags = []
    for t in ["integration"] + value.split():
        if t not in tags:
            tags.append(t)
    if len(tags) == 1:
        raise Doubt("IT_BUILD_TAGS is empty")
    return [",".join(tags), ",".join(t for t in tags if t not in ("rag", "gpu"))]


def package_dir(path):
    """The package directory a file belongs to, or None when it is in no Go
    package directory (Go ignores testdata, _ and . directories)."""
    parts = path.split("/")[:-1]
    if "testdata" in parts:
        parts = parts[: parts.index("testdata")]
    if any(p.startswith((".", "_")) for p in parts):
        return None
    return "/".join(parts)


def is_go_package(root, d):
    full = os.path.join(root, d) if d else root
    try:
        return any(n.endswith(".go") for n in os.listdir(full))
    except OSError:
        return False


def drives_cli(root, mod, pkg):
    d = os.path.join(root, pkg[len(mod) + 1:])
    try:
        names = sorted(n for n in os.listdir(d) if n.endswith(".go"))
    except OSError as e:
        raise Doubt("the files of %s cannot be read: %s" % (pkg, e))
    for n in names:
        with open(os.path.join(d, n), encoding="utf-8", errors="replace") as f:
            if CLI_DRIVER_RE.search(f.read()):
                return True
    return False


def select(root, files, graph_text, log):
    """Return the shards the changed files need, in --list order."""
    shards = shard_list(root)
    try:
        if not files:
            raise Doubt("the diff names no file")
        mod = module_path(root)
        deps = read_graph(graph_text)
        daemon, cli = mod + "/cmd/quicbaasd", mod + "/cmd/quicbaas"
        certs = mod + "/test/integration/certfixture/cmd"
        for b in (daemon, cli, certs):
            if b not in deps:
                raise Doubt("the graph lacks %s" % b)
        roots = sorted(p for p in deps if p == daemon or p.startswith(mod + "/test/integration/"))
        owners = {}
        for s in shards:
            p = subprocess.run(
                ["sh", os.path.join(root, SHARD_SCRIPT), s], input="\n".join(roots) + "\n",
                capture_output=True, text=True, cwd=root, check=False,
            )
            if p.returncode != 0:
                raise Doubt("shard_packages.sh %s exited %d: shard %s runs no package of the graph" % (s, p.returncode, s))
            for pkg in p.stdout.split():
                owners.setdefault(pkg, []).append(s)
        cli_shards = sorted({s for r in roots if r != daemon and drives_cli(root, mod, r) for s in owners.get(r, [])})
        if not cli_shards:
            raise Doubt("no integration package drives the quicbaas CLI")

        picked = set()

        def add(new, why):
            for s in new:
                if s not in picked:
                    picked.add(s)
                    log("%s: %s" % (s, why))

        for line in run_shard_script(root, ["--select"], "\n".join(files) + "\n").split():
            add([line], "a changed test/integration file is in its package")

        for f in files:
            if DOCS_RE.search(f):
                continue
            if ALL_RE.search(f):
                raise Doubt("%s selects every shard" % f)
            d = package_dir(f)
            if d == "" and not f.endswith(".go"):
                raise Doubt("%s is a repository-root input" % f)
            if d is None or not is_go_package(root, d):
                raise Doubt("%s is in no Go package directory" % f)
            pkg = mod + "/" + d if d else mod
            if f.endswith("_test.go"):
                # Test files reach only their own package's test binary:
                # --select placed a test/integration one (a cli file in
                # the cli shard that lists it, or in every cli shard); elsewhere only a shard's own package
                # (cmd/quicbaasd) runs them.
                if not f.startswith("test/integration/"):
                    add(owners.get(pkg, []), "it runs the tests of %s" % pkg)
                continue
            if pkg in deps[daemon]:
                raise Doubt("%s is in %s, which every shard's quicbaasd nodes run" % (f, pkg))
            if pkg in deps[certs]:
                raise Doubt("%s is in %s, which every stack's certs-init runs (%s)" % (f, pkg, certs))
            for r in roots:
                if pkg in deps[r]:
                    add(owners.get(r, []), "%s imports %s" % (r, pkg))
            if pkg in deps[cli]:
                add(cli_shards, "the quicbaas CLI imports %s" % pkg)
        return [s for s in shards if s in picked]
    except (Doubt, OSError, UnicodeDecodeError) as e:
        log("every shard: %s" % e)
        return shards


def main(argv):
    root = os.environ.get("CI_AFFECTED_ROOT", REPO)
    if argv[1:2] == ["tags"] and len(argv) == 2:
        try:
            for line in suite_tags(os.environ.get("IT_BUILD_TAGS", "")):
                print(line)
        except Doubt as e:
            print("ci-integration-shards.py: %s" % e, file=sys.stderr)
            return 1
        return 0
    if len(argv) != 6 or argv[1] != "integration" or argv[2] != "--files" or argv[4] != "--graph":
        print(__doc__.split("\n\n")[1], file=sys.stderr)
        return 2
    files, graph = None, ""
    try:
        with open(argv[3], encoding="utf-8") as f:
            files = [l.strip() for l in f if l.strip()]
        with open(argv[5], encoding="utf-8") as f:
            graph = f.read()
    except (OSError, UnicodeDecodeError) as e:
        print("ci-integration-shards.py: every shard: %s" % e, file=sys.stderr)
        files, graph = [], ""
    log = lambda m: print("ci-integration-shards.py: " + m, file=sys.stderr)
    try:
        picked = select(root, files, graph, log)
    except (Doubt, OSError) as e:
        # No shard list to fall back on: the caller runs every shard.
        log("the shard list could not be read: %s" % e)
        return 1
    for s in picked:
        print(s)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
