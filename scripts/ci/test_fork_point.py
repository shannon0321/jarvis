"""Check the fork point of a merge in progress on a history of empty commits."""
from pathlib import Path
import subprocess
import tempfile
import unittest

from fork_point import fork_point

SCRIPTS = Path(__file__).resolve().parents[1]
# (commit, its parent). Each is the tip of a branch of its name, and topic is checked out.
HISTORY = (("base", None), ("older", "base"), ("main", "older"), ("topic", "base"), ("side", "base"), ("stranger", None))


class ForkPointTest(unittest.TestCase):
    def test_a_merge_in_progress_counts_as_made(self):
        with tempfile.TemporaryDirectory() as root:
            def git(*args, **options):
                return subprocess.run(["git", "-C", root, *args], check=True, capture_output=True, text=True,
                                      **options).stdout

            git("init", "-q", "-b", "topic")
            git("fast-import", "--quiet", input="".join(
                f"commit refs/heads/{name}\ncommitter Test <test@example.com> 0 +0000\ndata {len(name)}\n{name}\n"
                + (f"from refs/heads/{parent}\n" if parent else "") for name, parent in HISTORY))
            commits = dict(line.split() for line in
                           git("for-each-ref", "--format=%(refname:short) %(objectname)").splitlines())
            self.assertEqual(commits["base"], fork_point(root, "main"))
            for merging, expected in ((("main",), "main"), (("older",), "older"), (("side",), "base"),
                                      (("side", "main"), "main"), (("main", "side"), "main"), (("stranger",), "base")):
                with self.subTest(merging=merging):
                    Path(root, ".git/MERGE_HEAD").write_text("".join(commits[name] + "\n" for name in merging))
                    self.assertEqual(commits[expected], fork_point(root, "main"))

    def test_the_gates_have_no_fork_point_of_their_own(self):
        gates = [path for path in SCRIPTS.glob("ci/*.py") if "fork_point" not in path.name]
        for path in (*gates, SCRIPTS / "test/tier0.sh", SCRIPTS / "test/check-fast.sh"):
            with self.subTest(path=path.name):
                self.assertNotIn("merge-base", path.read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
