#!/usr/bin/env python3
"""Tests of scripts/ci-integration-shards.py (#3518): the integration shards a diff selects.

Run from anywhere: python3 -I scripts/ci-integration-shards_test.py. The selection runs
against this checkout (its go.mod, test/integration/shard_packages.sh and the
integration packages' own files) and a fixture `go list` graph, so it needs
no Go toolchain:

  cmd/quicbaasd           imports pkg/server-like packages only (pkg/config)
  cmd/quicbaas            imports sdk/go and pkg/cli-like packages (pkg/cli)
  test/integration/cli    drives the CLI binary (its own files say so)
  test/integration/cluster, test/integration/raft  import sdk/go
  test/integration/iam, test/integration/secrets, test/integration/kms
                          import nothing of the module; one package for each
                          shard that has no other (iam's and kms's own files
                          drive the CLI binary)
  test/integration/certfixture/cmd
                          the certificate fixture generator every stack's
                          certs-init runs; imports test/integration/certfixture
                          and pkg/testutil/xkmsca
"""

import importlib.util
import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(HERE)
SCRIPT = os.path.join(HERE, "ci-integration-shards.py")

spec = importlib.util.spec_from_file_location("ci_integration_shards", SCRIPT)
ca = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ca)

M = "github.com/jeremyhahn/go-quicbaas"
CLI = ["cli-1", "cli-2", "cli-3", "cli-4", "cli-5", "cli-6", "cli-7"]
EVERY = CLI + ["iam-1", "iam-2", "core-1", "core-2", "secrets-1", "secrets-2",
               "rest1-1", "rest1-2", "rest2-1", "rest2-2", "rest2-3"]


def entry(path, *deps, incomplete="false"):
    return "%s\t%s\t%s" % (path, incomplete, " ".join(deps))


def graph(*extra):
    lines = [
        entry(M + "/cmd/quicbaasd", M + "/pkg/config", "fmt"),
        entry(M + "/cmd/quicbaas", M + "/sdk/go", M + "/pkg/cli", "fmt"),
        entry(M + "/test/integration/cli", "os"),
        entry(M + "/test/integration/cli [" + M + "/test/integration/cli.test]", M + "/sdk/go"),
        entry(M + "/test/integration/cli.test", M + "/test/integration/cli [" + M + "/test/integration/cli.test]", M + "/sdk/go", "testing"),
        entry(M + "/test/integration/cluster_test [" + M + "/test/integration/cluster.test]", M + "/sdk/go"),
        entry(M + "/test/integration/cluster.test", M + "/sdk/go", "testing"),
        entry(M + "/test/integration/raft.test", M + "/sdk/go", "testing"),
        entry(M + "/test/integration/iam.test", "testing"),
        entry(M + "/test/integration/secrets.test", "testing"),
        entry(M + "/test/integration/kms.test", "testing"),
        entry(M + "/test/integration/api/rest.test", "testing"),
        entry(M + "/test/integration/scheduler.test", "testing"),
        entry(M + "/test/integration/certfixture/cmd", M + "/test/integration/certfixture", M + "/pkg/testutil/xkmsca", "fmt"),
    ]
    return "\n".join(lines + list(extra)) + "\n"


def pick(files, g=None):
    why = []
    got = ca.select(REPO, files, graph() if g is None else g, why.append)
    return got, why


class Selection(unittest.TestCase):
    def assertPick(self, files, want, g=None):
        got, why = pick(files, g)
        self.assertEqual(got, want, "files %s: got %s; why:\n%s" % (files, got, "\n".join(why)))

    # The issue's acceptance diffs.
    def test_cli_source_selects_the_cli_shards(self):
        self.assertPick(["cmd/quicbaas/rebalance.go"], CLI + ["iam-1", "iam-2", "rest2-2"])

    def test_cluster_tests_select_core(self):
        self.assertPick(["test/integration/cluster/rebalance_test.go"], ["core-1"])

    def test_raft_tests_select_rest1(self):
        self.assertPick(["test/integration/raft/leader_election_test.go"], ["rest1-1"])

    def test_a_package_no_integration_package_imports_selects_none(self):
        self.assertPick(["pkg/labstrings/allowlist.go"], [])

    def test_the_3494_file_set_selects_cli3_core_and_rest1(self):
        got, _ = pick([
            "cmd/quicbaas/rebalance.go",
            "sdk/go/qrdb.go",
            "test/integration/cluster/rebalance_test.go",
            "test/integration/raft/leader_election_test.go",
        ])
        for s in ("cli-3", "core-1", "rest1-1"):
            self.assertIn(s, got)

    # The cli shards split one package by file, but share its TestMain and
    # helpers: TestMain reaches every cli shard (CliTestFile narrows).
    def test_the_cli_test_main_selects_every_cli_shard(self):
        self.assertPick(["test/integration/cli/main_test.go"], CLI)

    def test_a_cli_non_test_file_selects_every_cli_shard(self):
        self.assertPick(["test/integration/cli/runner.go"], CLI)

    # A package an integration package imports selects its shards.
    def test_a_transitive_import_selects_its_importers(self):
        self.assertPick(["sdk/go/qrdb.go"], CLI + ["iam-1", "iam-2", "core-1", "rest1-1", "rest2-2"])

    def test_testdata_belongs_to_its_package(self):
        self.assertPick(["sdk/go/testdata/x.json"], CLI + ["iam-1", "iam-2", "core-1", "rest1-1", "rest2-2"])

    def test_a_test_file_of_a_package_no_shard_runs_selects_none(self):
        self.assertPick(["sdk/go/qrdb_test.go"], [])

    # The daemon runs in every shard's stack.
    def test_a_daemon_import_selects_every_shard(self):
        self.assertPick(["pkg/config/config.go"], EVERY)

    # Every stack's certs-init runs the certificate fixture generator.
    def test_the_certificate_fixture_generator_selects_every_shard(self):
        for f in ["test/integration/certfixture/authority.go", "test/integration/certfixture/topology.json",
                  "test/integration/certfixture/cmd/main.go", "pkg/testutil/xkmsca/builder.go"]:
            self.assertPick([f], EVERY)
        g = "\n".join(l for l in graph().splitlines() if not l.startswith(M + "/test/integration/certfixture/cmd\t"))
        self.assertPick(["pkg/labstrings/allowlist.go"], EVERY, g=g)

    # What selects everything today still does.
    def test_build_and_ci_inputs_select_every_shard(self):
        for f in ["go.mod", "go.sum", "sdk/go/go.sum", "Makefile", "build/x.mk",
                  "test/integration/docker-compose.integration.yml", "docker-compose.yml",
                  "test/integration/Dockerfile", ".github/workflows/ci.yml",
                  "scripts/ci-integration-shards.py", "test/integration/run_packages.sh"]:
            self.assertPick([f], EVERY)

    def test_a_file_outside_any_go_package_selects_every_shard(self):
        self.assertPick(["deployments/nowhere/config.yaml"], EVERY)

    def test_a_root_level_input_selects_every_shard(self):
        for f in ["VERSION", ".golangci.yml", "buf.gen.yaml", "testdata/x.json"]:
            self.assertPick([f], EVERY)
        # The module root is no Go package, so a Go file there is in none.
        self.assertPick(["root_test.go"], EVERY)

    def test_a_unit_test_file_selects_nothing(self):
        self.assertPick(["pkg/server/secret_registry_autowire_test.go"], [])

    def test_docs_select_nothing(self):
        self.assertPick(["docs/x.md", "changelog.d/x.md", "README.md", "pkg/labstrings/README.md"], [])

    # Any doubt selects every shard.
    def test_an_empty_diff_selects_every_shard(self):
        self.assertPick([], EVERY)

    def test_an_empty_graph_selects_every_shard(self):
        self.assertPick(["pkg/labstrings/allowlist.go"], EVERY, g="")

    def test_an_incomplete_package_selects_every_shard(self):
        g = graph(entry(M + "/test/integration/x", "", incomplete="true"))
        self.assertPick(["pkg/labstrings/allowlist.go"], EVERY, g=g)

    def test_a_malformed_graph_selects_every_shard(self):
        self.assertPick(["pkg/labstrings/allowlist.go"], EVERY, g="no tabs here\n")

    def test_a_graph_without_a_binary_selects_every_shard(self):
        g = "\n".join(l for l in graph().splitlines() if not l.startswith(M + "/cmd/quicbaas\t"))
        self.assertPick(["pkg/labstrings/allowlist.go"], EVERY, g=g)

    def test_a_shard_without_a_graph_package_selects_every_shard(self):
        g = "\n".join(l for l in graph().splitlines() if not l.startswith(M + "/test/integration/iam.test\t"))
        self.assertPick(["pkg/labstrings/allowlist.go"], EVERY, g=g)

    def test_two_graphs_union(self):
        second = graph().replace(
            entry(M + "/test/integration/cli.test", M + "/test/integration/cli [" + M + "/test/integration/cli.test]", M + "/sdk/go", "testing"),
            entry(M + "/test/integration/cli.test", M + "/test/integration/cli [" + M + "/test/integration/cli.test]", M + "/sdk/go", "testing", M + "/pkg/labstrings"),
        )
        self.assertNotEqual(second, graph())
        self.assertPick(["pkg/labstrings/allowlist.go"], [])
        self.assertPick(["pkg/labstrings/allowlist.go"], CLI, g=graph() + second)

    def test_an_unreadable_integration_package_selects_every_shard(self):
        g = graph(entry(M + "/test/integration/nosuchpackage.test", "testing"))
        self.assertPick(["pkg/labstrings/allowlist.go"], EVERY, g=g)

    def test_no_cli_driver_selects_every_shard(self):
        drivers = ("/test/integration/cli", "/test/integration/iam", "/test/integration/kms")
        g = "\n".join(l for l in graph().splitlines() if not any(d in l.split("\t")[0] for d in drivers))
        self.assertPick(["pkg/labstrings/allowlist.go"], EVERY, g=g)


class CliTestFile(unittest.TestCase):
    """#3499: a changed cli test file selects the cli shard whose cli_files
    lists it, in a fixture checkout whose cli files are named after real
    cli_files entries."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        root = cls.root = cls.tmp.name

        def write(path, text):
            full = os.path.join(root, path)
            os.makedirs(os.path.dirname(full), exist_ok=True)
            with open(full, "w", encoding="utf-8") as f:
                f.write(text)

        write("go.mod", "module %s\n" % M)
        with open(os.path.join(REPO, "test", "integration", "shard_packages.sh"), encoding="utf-8") as f:
            write("test/integration/shard_packages.sh", f.read())
        drive = 'package x\n\nconst cli = "QUICBAAS_CLI_PATH"\n'
        for d in ("iam", "kms"):
            write("test/integration/%s/x_test.go" % d, drive)
        for d in ("api/rest", "cluster", "raft", "scheduler", "secrets", "certfixture/cmd"):
            write("test/integration/%s/x.go" % d, "package x\n")
        cli = 'package cli\n\nimport "testing"\n\n'
        write("test/integration/cli/runner.go", cli + 'const binary = "QUICBAAS_CLI_PATH"\n')
        write("test/integration/cli/cache_test.go", cli + "func TestCacheFixture(t *testing.T) {}\n\nfunc cacheShared() {}\n")

        # The fixture is a git checkout: a cli file narrows to its shard only
        # against the base revision SHARD_SELECT_BASE names. The first commit
        # (cls.old) has a backup_test.go that declares TestMain and no
        # barrier_test.go; the second (cls.base) has the files as tested.
        def git(*args):
            p = subprocess.run(
                ["git", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid",
                 "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"] + list(args),
                cwd=root, capture_output=True, text=True, check=False,
            )
            if p.returncode != 0:
                raise RuntimeError("git %s: %s" % (" ".join(args), p.stderr.strip()))
            return p.stdout.strip()

        git("init", "-q")
        write("test/integration/cli/backup_test.go", cli + "func TestMain(m *testing.M) {}\n")
        git("add", "-A")
        git("commit", "-q", "-m", "old")
        cls.old = git("rev-parse", "HEAD")
        write("test/integration/cli/backup_test.go", cli + "func TestBackupFixture(t *testing.T) { backupLocal() }\n\nfunc backupLocal() {}\n")
        write("test/integration/cli/barrier_test.go", cli + "func TestBarrierFixture(t *testing.T) { cacheShared() }\n")
        git("add", "-A")
        git("commit", "-q", "-m", "base")
        cls.base = git("rev-parse", "HEAD")

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def assertPick(self, files, want, base=None):
        """Selects files with SHARD_SELECT_BASE set to base (cls.base when
        None, unset when "")."""
        base = self.base if base is None else base
        saved = os.environ.pop("SHARD_SELECT_BASE", None)
        if base:
            os.environ["SHARD_SELECT_BASE"] = base
        try:
            why = []
            got = ca.select(self.root, files, graph(), why.append)
        finally:
            os.environ.pop("SHARD_SELECT_BASE", None)
            if saved is not None:
                os.environ["SHARD_SELECT_BASE"] = saved
        self.assertEqual(got, want, "files %s base %r: got %s; why:\n%s" % (files, base, got, "\n".join(why)))

    def test_a_cli_test_file_selects_the_cli_shard_that_lists_it(self):
        self.assertPick(["test/integration/cli/backup_test.go"], ["cli-1"])
        self.assertPick(["test/integration/cli/barrier_test.go"], ["cli-6"])
        self.assertPick(["test/integration/cli/backup_test.go", "test/integration/cluster/a_test.go"], ["cli-1", "core-1"])

    def test_a_cli_test_file_another_file_calls_selects_every_cli_shard(self):
        self.assertPick(["test/integration/cli/cache_test.go"], CLI)

    def test_a_deleted_cli_test_file_selects_every_cli_shard(self):
        self.assertPick(["test/integration/cli/account_test.go"], CLI)

    def test_a_cli_test_file_with_no_readable_base_selects_every_cli_shard(self):
        self.assertPick(["test/integration/cli/backup_test.go"], CLI, base="")
        self.assertPick(["test/integration/cli/backup_test.go"], CLI, base="0" * 40)

    def test_a_cli_test_file_whose_base_declares_testmain_selects_every_cli_shard(self):
        self.assertPick(["test/integration/cli/backup_test.go"], CLI, base=self.old)
        # A file the base lacks (added since) narrows on its head content.
        self.assertPick(["test/integration/cli/barrier_test.go"], ["cli-6"], base=self.old)


class CommandLine(unittest.TestCase):
    def run_script(self, *args, env=None):
        e = {k: v for k, v in os.environ.items() if k != "IT_BUILD_TAGS"}
        e.update(env or {})
        return subprocess.run([sys.executable, "-I", SCRIPT] + list(args), capture_output=True, text=True, check=False, env=e)

    def test_tags_prints_the_suites_two_tag_sets(self):
        p = self.run_script("tags", env={"IT_BUILD_TAGS": "local raft rag vector gpu"})
        self.assertEqual((p.returncode, p.stdout), (0, "integration,local,raft,rag,vector,gpu\nintegration,local,raft,vector\n"), p.stderr)
        self.assertEqual(self.run_script("tags").returncode, 1)

    def test_integration_prints_one_shard_per_line(self):
        with tempfile.TemporaryDirectory() as d:
            files, g = os.path.join(d, "files"), os.path.join(d, "graph")
            with open(files, "w") as f:
                f.write("test/integration/cluster/a_test.go\ntest/integration/raft/b_test.go\n")
            with open(g, "w") as f:
                f.write(graph())
            p = self.run_script("integration", "--files", files, "--graph", g)
        self.assertEqual((p.returncode, p.stdout), (0, "core-1\nrest1-1\n"), p.stderr)

    def test_an_unreadable_diff_selects_every_shard(self):
        p = self.run_script("integration", "--files", "/nonexistent/files", "--graph", "/nonexistent/graph")
        self.assertEqual((p.returncode, p.stdout.split()), (0, EVERY), p.stderr)

    def test_a_bad_command_line_exits_2(self):
        self.assertEqual(self.run_script("integration").returncode, 2)


if __name__ == "__main__":
    unittest.main()
