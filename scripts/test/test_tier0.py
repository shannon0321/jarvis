"""Tier 0 runs the contract tests wherever they are, and a suite that ran no test fails it (tier0.sh).

The script runs as it is, in a small tree with stand-ins for python3 and go.
"""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

# "python3 <script>": the environment wrapper runs what follows its --, and the schema test says how many tests it ran.
PYTHON = """#!/bin/sh
case "$*" in
*server_test_env.py*) shift 3; exec "$@" ;;
*machine_limits.py*overlap-workers*) echo "${WORKERS:-0}" ;;
*machine_limits.py*) echo 4 ;;
*gofmt.py*) exit "${FORMAT_STATUS:-0}" ;;
*test_wire_schema.py*) echo "Ran ${SCHEMA_TESTS:-2} tests in 0.1s" ;;
esac
"""
# Every package passes. The one that EMPTY names has no test for the pattern.
GO = """#!/bin/sh
echo "$1 cgo=$CGO_ENABLED $*" >>"$CALLS"
for package; do
    case $package in ./internal/*) ;; *) continue ;; esac
    note=
    [ "$package" != "${EMPTY:-}" ] || note="[no tests to run]"
    printf 'ok  \\texample.com/server/%s\\t0.1s %s\\n' "${package#./}" "$note"
done
"""
FILES = {
    "server/build-tags.txt": ("demo\n", 0o644),
    "server/cmd/ignored.go": ("func TestNotATest() { golden() }", 0o644),
    "server/internal/assistant/plain_test.go": ("func TestPlain(t *testing.T) {\n}\n", 0o644),
    "server/internal/assistant/board/board_test.go": ('func TestTheText(t *testing.T) {\n\tgolden(t, "x", y)\n}\n', 0o644),
    "server/internal/data/decode_test.go": ('func TestDecode(t *testing.T) {\n\t_ = testing.AllocsPerRun(5, decode)\n}\n', 0o644),
    "web/node_modules/.bin/tsc": ("#!/bin/sh\n", 0o755),
    "bin/python3": (PYTHON, 0o755),
    "bin/go": (GO, 0o755),
}


class ContractStep(unittest.TestCase):
    def test_every_suite_runs_and_none_passes_without_a_test(self):
        with tempfile.TemporaryDirectory(prefix="tier0-test-") as directory:
            root = Path(directory)
            for name, (text, mode) in FILES.items():
                (root / name).parent.mkdir(parents=True, exist_ok=True)
                (root / name).write_text(text)
                (root / name).chmod(mode)
            (root / "scripts/test").mkdir(parents=True)
            shutil.copy2(Path(__file__).with_name("tier0.sh"), root / "scripts/test")
            environ = {**os.environ, "PATH": f"{root}/bin:{os.environ['PATH']}", "CALLS": f"{root}/calls", "TMPDIR": directory}

            def tier0(**extra):
                done = subprocess.run(["sh", "scripts/test/tier0.sh", "base"], cwd=root, env={**environ, **extra},
                                      capture_output=True, text=True, timeout=30)
                return done.returncode, done.stdout + done.stderr

            status, output = tier0(CGO_ENABLED="1", WORKERS="2")
            self.assertEqual(status, 0, output)
            calls = (root / "calls").read_text()
            self.assertIn("build cgo=0 build -tags demo ./...", calls)
            self.assertIn("vet cgo=1 vet", calls)
            self.assertIn("test cgo=1 test", calls)
            self.assertIn("./internal/prompts ./internal/mcpserver", calls)
            # a golden in a package of its own counts, a test that names no record does not
            self.assertIn("-run ^(TestDecode|TestTheText)$ ./internal/assistant ./internal/assistant/board "
                          "./internal/data ./internal/hub", calls)
            # A failed policy check must survive successful builds and contracts, and all lanes must finish.
            (root / "calls").write_text("")
            status, output = tier0(WORKERS="2", FORMAT_STATUS="7")
            self.assertEqual(status, 7, output)
            self.assertIn("vet ", (root / "calls").read_text())
            self.assertIn("test_wire_schema.py", output)
            for extra, empty in (({"EMPTY": "./internal/hub"}, "internal/hub"), ({"EMPTY": "./internal/prompts"}, "internal/prompts"),
                                 ({"SCHEMA_TESTS": "0"}, "test_wire_schema.py")):
                with self.subTest(empty=empty):
                    status, output = tier0(**extra)
                    self.assertEqual(status, 1, output)
                    self.assertIn(f"({empty} ran no test)", output.splitlines()[-1])


if __name__ == "__main__":
    unittest.main()
