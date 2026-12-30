"""deploy.sh from start to end, on a computer that is the hub and has no config, and for a hub reached over ssh: the script,
its helpers and git are the real ones. The hub is a small HTTP server that answers with the commit its program was last
switched to, and go, npm, ssh and systemctl are stand-ins: go writes a shell script that knows its version and commit in
place of each program, and ssh runs the command here, in another home.
"""
import http.server
import json
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import unittest

ROOT = Path(__file__).resolve().parents[2]
DEPLOY = "scripts/deploy/deploy.sh"
MIGRATIONS = "server/internal/db/migrations/"

# What stands in for every program. `hub switch` is the edge's: it writes down what serves, and refuses a build that a
# file names. Nothing serves while that says "down": the edge then starts the program in place, once it is another one.
PROGRAM = """#!/bin/sh
version={version} commit={commit}
case "$*" in
  version) echo "$version" ;;
  "hub switch --status")
    if [ "$(cat "$PERSONA_HOME/serving")" = down ]; then echo "edge v1 (protocol 2); slot  serving , build 0, pid 0 ()"
    else echo "edge v1 (protocol 2); slot a serving $version, build 1, pid 1 ($PERSONA_HOME/bin/persona-hub)"; fi ;;
  "hub switch --binary "*) [ "$(cat "$PERSONA_HOME/refused" 2>/dev/null)" != "$commit" ] || exit 1; echo "$commit" > "$PERSONA_HOME/serving" ;;
  "hub admin access --get") echo lan ;;
  "backup sqlite --part "*) # keeps which manager was in place at that moment
    [ ! -e "$PERSONA_HOME/no-copy-of-$4" ] || exit 1
    mkdir -p "$PERSONA_HOME/db-backups"
    (cat "$6"; grep -om1 'commit=[0-9a-f]*' "$PERSONA_HOME/bin/persona-manager") > "$8" ;;
esac
"""
GO = """#!/bin/sh
[ "$1" = build ] || exit 2
[ "$GOOS-$GOARCH" != "${FAIL_PLATFORM:-}" ] || exit 23
echo "$*" | sed -n 's/.*-X main.version=\\([^ ]*\\).*-X main.commit=\\([0-9a-f]*\\).*/\\1 \\2/p' > "$TMPDIR/build-$GOOS-$GOARCH"
read -r version commit < "$TMPDIR/build-$GOOS-$GOARCH"
while [ "$1" != -o ]; do shift; done
folder=$2
shift 2
for name in "$@"; do
  sed "s/{version}/$version/; s/{commit}/$commit/" "$TMPDIR/program" > "$folder/${name##*/}" && chmod 755 "$folder/${name##*/}"
done
"""
NPM = """#!/bin/sh
eval "${MEANWHILE:-:}"
mkdir -p dist/assets dist/.vite
name=$(git rev-parse --short=8 HEAD)
echo '<script type="module" src="./assets/main-'"$name"'.js"></script>' > dist/index.html
git rev-parse HEAD > "dist/assets/main-$name.js"
echo '{"index.html": {"isEntry": true, "file": "assets/main-'"$name"'.js"}}' > dist/.vite/manifest.json
"""


SSH = """#!/bin/sh
while [ "$1" = -o ]; do shift 2; done
shift
exec env -i PATH="$PATH" TMPDIR="$TMPDIR" HOME="$REMOTE_HOME" bash -c "$*"
"""


class Hub(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        state = self.server.state
        version, commit = re.search(r"version=(\S+) commit=(\w+)", (state / "bin/persona-hub").read_text()).groups()
        if (state / "serving").read_text() == "down\n":
            (state / "serving").write_text(commit + "\n")
        answers = {"/api/v1/health": {"commit": (state / "serving").read_text().strip(), "version": version},
                   "/api/v1/managers": {"managers": [{"builtin": True, "online": True, "version": version}]},
                   "/api/v1/hub/update": {"release": [{"name": "laptop", "reachable": True, "summary": "controller outdated"}]}}
        body = (state / "web/index.html").read_bytes() if self.path == "/" else json.dumps(answers[self.path]).encode()
        self.send_response(200)
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class DeployReleaseTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory(prefix="deploy-release-test-", dir=Path("/tmp").resolve())
        self.addCleanup(directory.cleanup)
        self.base = Path(directory.name).resolve()
        self.state, self.trunk, self.work = self.base / "hub/.persona", self.base / "trunk", self.base / "work"
        programs = self.base / "programs"
        for folder in (programs, self.base / "home", self.base / "tmp", self.state / "bin/nodes", self.state / "web", self.state / "db"):
            folder.mkdir(parents=True)
        for part in ("hub", "manager"):
            (self.state / f"db/{part}.sqlite").write_text(f"rows of the {part}\n")
        # Keep the fake hub on Linux so macOS never runs codesign on the fixture's shell scripts.
        uname = '#!/bin/sh\ncase "$1" in -m) echo x86_64 ;; *) echo Linux ;; esac\n'
        for name, body in (("uname", uname), ("go", GO), ("npm", NPM), ("ssh", SSH),
                           ("systemctl", '#!/bin/sh\necho "$*" >> "$TMPDIR/systemctl"\n')):
            (programs / name).write_text(body)
            (programs / name).chmod(0o755)
        (self.base / "tmp/program").write_text(PROGRAM)
        self.env = {"PATH": f"{programs}:{os.environ['PATH']}", "HOME": str(self.base / "home"), "TMPDIR": str(self.base / "tmp"),
                    "PERSONA_HOME": str(self.state), "PERSONA_SKIP_HERDR": "1",
                    "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.devnull,
                    "GIT_AUTHOR_NAME": "Test User", "GIT_AUTHOR_EMAIL": "test@example.com",
                    "GIT_COMMITTER_NAME": "Test User", "GIT_COMMITTER_EMAIL": "test@example.com"}

        # The trunk's checkout, its remote, and a task's worktree that is one commit ahead.
        shutil.copytree(ROOT / "scripts", self.trunk / "scripts",
                        ignore=shutil.ignore_patterns("__pycache__", "test_*", "mock", "diag", "gen", "assets", "hooks"))
        for name, body in (("server/build-tags.txt", "tags\n"), ("web/package-lock.json", "{}\n"), ("code.txt", "one\n"),
                           (MIGRATIONS + "hub/0001_baseline.sql", "tables\n"), (MIGRATIONS + "manager/0001_baseline.sql", "tables\n"),
                           (".gitignore", "/server/bin/\n/web/dist/\n/web/node_modules/\n__pycache__/\n")):
            (self.trunk / name).parent.mkdir(parents=True, exist_ok=True)
            (self.trunk / name).write_text(body)
        self.git("init", "-q", "-b", "main", cwd=self.trunk)
        self.old = self.commit(self.trunk, "live")
        self.git("init", "-q", "--bare", "-b", "main", str(self.base / "origin.git"), cwd=self.base)
        self.git("remote", "add", "origin", str(self.base / "origin.git"), cwd=self.trunk)
        self.git("push", "-q", "origin", "main", cwd=self.trunk)
        self.git("worktree", "add", "-q", "-b", "task", str(self.work), cwd=self.trunk)
        (self.work / "code.txt").write_text("two\n")
        self.new = self.commit(self.work, "change")

        # The live hub: the old build's programs and web client, and a resident node's personad.
        for name in ("persona-hub", "persona-manager", "personad"):
            path = self.state / "bin" / name
            path.write_text(PROGRAM.format(version="v-old", commit=self.old).replace("${TMPDIR}", "$TMPDIR"))
            path.chmod(0o755)
        resident = socket.socket(socket.AF_UNIX)
        self.addCleanup(resident.close)
        address = os.fsencode(self.state / "node-attach.sock")
        self.assertLess(len(address), 104)  # macOS sun_path, including its terminating NUL
        resident.bind(address)
        (self.state / "bin/deployed-commits.txt").write_text(f"# persona deployed commits v1\n{self.old} live\n")
        (self.state / "bin/nodes/persona-node-linux-amd64").write_text("old package\n")
        (self.state / "bin/nodes/persona-node-linux-amd64.version").write_text("v-old\n")
        (self.state / "serving").write_text(self.old + "\n")
        # A pre-manifest predecessor still has a loadable hashed entry on rollback.
        entry = f"assets/main-{self.old[:8]}.js"
        (self.state / "web/assets").mkdir()
        (self.state / "web" / entry).write_text(self.old + "\n")
        (self.state / "web/index.html").write_text(f'<script type="module" src="./{entry}"></script>\n')
        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Hub)
        server.state = self.state
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        (self.state / "hub.json").write_text(json.dumps({"listen": f"127.0.0.1:{server.server_address[1]}", "token": "t0ken"}))

    def run_command(self, *args, cwd):
        return subprocess.run(args, cwd=cwd, env=self.env, capture_output=True, text=True, timeout=120)

    def git(self, *args, cwd):
        result = self.run_command("git", *args, cwd=cwd)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        return result.stdout.strip()

    def commit(self, checkout, message):
        self.git("add", "-A", cwd=checkout)
        self.git("commit", "-q", "-m", message, cwd=checkout)
        return self.git("rev-parse", "HEAD", cwd=checkout)

    def passed(self):
        self.git("update-ref", *["refs/release-gate/" + (tree := self.git("rev-parse", "HEAD^{tree}", cwd=self.work)), tree],
                 cwd=self.work)

    def deploy(self, *args, code=0):
        result = self.run_command("bash", DEPLOY, *args, cwd=self.work)
        self.assertEqual(result.returncode, code, result.stdout + result.stderr)
        return result.stdout + result.stderr

    def live(self):
        """The commit that serves, the one each installed program and the page are of, and the node packages' version."""
        programs = {name: self.old if self.old in (self.state / "bin" / name).read_text() else self.new
                    for name in ("persona-hub", "persona-manager")}
        web = self.state / "web"
        entry = re.search(r'src="\./(assets/[^"]+)"', (web / "index.html").read_text()).group(1)
        page = (web / entry).read_text().strip()
        package = (self.state / "bin/nodes/persona-node-linux-amd64.version").read_text().strip()
        return {(self.state / "serving").read_text().strip(), *programs.values(), page,
                self.old if package == "v-old" else self.new}

    def main(self):
        return {self.git("rev-parse", "main", cwd=self.trunk), self.git("rev-parse", "HEAD", cwd=self.trunk),
                self.git("rev-parse", "main", cwd=self.base / "origin.git")}

    def test_one_command_releases_and_another_takes_it_back(self):
        self.passed()
        said = self.deploy()
        self.assertEqual((self.live(), self.main()), ({self.new}, {self.new}), said)
        self.assertEqual((self.trunk / "code.txt").read_text(), "two\n")
        for platform in ("linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"):
            for name in ("personad", "persona-node", "persona-link"):
                self.assertIn(self.new, (self.state / f"bin/nodes/{name}-{platform}").read_text())
        self.assertIn(f"live: {self.new}", said)
        self.assertIn("hub: manager: on ", said)
        self.assertIn("hub: laptop: controller outdated", said)
        self.assertTrue((self.state / "releases/hub" / ("hub-" + self.new) / "verified.json").is_file(), said)

        self.git("commit", "-q", "--allow-empty", "-m", "not tested, not released", cwd=self.work)
        said = self.deploy("rollback")
        self.assertEqual((self.live(), self.main()), ({self.old}, {self.new}), said)
        self.assertIn(f"live: {self.old}", said)
        self.assertTrue((self.state / f"web/assets/main-{self.new[:8]}.js").is_file(), "open pages lost their assets")
        (self.state / "serving").write_text("down\n")  # the build that is live keeps failing
        said = self.deploy("rollback")
        self.assertEqual(self.live(), {self.new}, said)
        self.assertIn("its edge starts the program in place", said)
        # Without a new migration no database is copied. No service was touched, and the resident node's program was left alone.
        self.assertFalse((self.state / "db-backups").exists())
        self.assertFalse((self.base / "tmp/systemctl").exists())
        self.assertIn(self.old, (self.state / "bin/personad").read_text())

        # A release by another route: the build that was kept is no longer the one before.
        path = self.state / "bin/persona-hub"
        path.write_text(path.read_text().replace(f"commit={self.new}", f"commit={self.old}").replace("version=", "version=by-hand-"))
        self.assertIn("which deploy.sh did not put there", self.deploy("rollback", code=2))
        self.assertEqual((self.state / "serving").read_text().strip(), self.new)

    def test_a_hub_on_another_machine_takes_the_same_release_over_ssh(self):
        config = self.base / "config.json"
        config.write_text(json.dumps({"hub": {"machine": "server"}, "machines": [
            {"id": "server", "ssh": "server.example.test", "os": "linux", "arch": "amd64"}]}))
        del self.env["PERSONA_HOME"]
        self.env.update(PERSONA_CONFIG=str(config), REMOTE_HOME=str(self.state.parent))
        (self.state / "node-attach.sock").unlink()  # no resident node: nobody else would replace that program
        self.passed()
        said = self.deploy()
        self.assertIn(self.new, (self.state / "bin/personad").read_text())
        self.assertEqual((self.live(), self.main()), ({self.new}, {self.new}), said)
        self.assertTrue((self.state / "releases/hub" / ("hub-" + self.new) / "verified.json").is_file(), said)
        self.deploy("rollback")
        self.assertEqual(self.live(), {self.old})
        self.assertFalse((self.base / "home/.persona").exists())

    def test_either_worker_or_the_web_build_can_stop_the_release_before_land(self):
        self.passed()
        self.env["GOMAXPROCS"] = "6"
        for platform in ("darwin-amd64", "linux-arm64"):
            self.env["FAIL_PLATFORM"] = platform
            self.deploy(code=23)
            self.assertEqual((self.live(), self.main()), ({self.old}, {self.old}))
        del self.env["FAIL_PLATFORM"]
        self.env["MEANWHILE"] = "exit 31"
        self.assertIn("web: build failed", self.deploy(code=31))
        self.assertEqual((self.live(), self.main()), ({self.old}, {self.old}))

    def test_a_build_the_hub_does_not_take_leaves_everything_as_it_was(self):
        self.passed()
        (self.state / "refused").write_text(self.new + "\n")
        said = self.deploy(code=1)
        self.assertEqual(self.live(), {self.old}, said)
        self.assertIn("the one before is back in place", said)
        self.assertIn("nothing to go back to", self.deploy("rollback", code=2))
        (self.state / "refused").unlink()
        self.assertEqual(self.main(), {self.new})  # it was built and landed: the next try only switches
        self.deploy()
        self.assertEqual(self.live(), {self.new})

    def test_code_that_changes_while_it_is_built_goes_nowhere(self):
        self.passed()
        for meanwhile in ("echo untested > ../code.txt", "echo untested > ../code.txt; git commit -qam untested"):
            with self.subTest(meanwhile=meanwhile):
                self.env["MEANWHILE"] = meanwhile
                self.assertIn("the checkout changed while it was built; nothing was deployed", self.deploy(code=2))
                self.assertEqual((self.live(), self.main()), ({self.old}, {self.old}))
                self.git("reset", "-q", "--hard", self.new, cwd=self.work)

    def test_a_new_migration_has_both_databases_copied_before_anything_is_in_place(self):
        (self.work / (MIGRATIONS + "manager/20270101000000_drop.sql")).write_text("DROP TABLE old;\n")
        self.new = self.commit(self.work, "a migration that deletes data")
        self.passed()
        (self.state / "no-copy-of-manager").touch()
        said = self.deploy(code=1)
        self.assertIn("nothing was put in place, and the live build runs on", said)
        self.assertEqual(self.live(), {self.old}, said)
        self.assertFalse((self.state / "releases/hub/previous").exists())
        shutil.rmtree(self.state / "db-backups")
        (self.state / "no-copy-of-manager").unlink()

        said = self.deploy()
        self.assertEqual(self.live(), {self.new}, said)
        for part in ("hub", "manager"):
            copy, = (self.state / "db-backups").glob(f"{part}-before-{self.new[:10]}-*.sqlite.zst")
            self.assertIn(f"{part} database before the migration: {copy}\n", said)
            self.assertEqual(copy.read_text(), f"rows of the {part}\ncommit={self.old}\n")

    def test_a_release_takes_no_other_one_back(self):
        self.passed()
        other = self.git("commit-tree", self.old + "^{tree}", "-p", self.old, "-m", "other", cwd=self.trunk)
        (self.state / "serving").write_text(other + "\n")
        self.assertIn(f"does not contain the build the hub runs ({other})", self.deploy(code=2))
        self.git("push", "-q", "origin", other + ":refs/heads/main", cwd=self.trunk)
        self.assertIn("does not contain origin's main", self.deploy(code=2))
        self.git("reset", "-q", "--hard", other, cwd=self.trunk)
        self.assertIn("does not contain local refs/heads/main", self.deploy(code=2))
        self.assertFalse((self.work / "server/bin").exists(), "it was built all the same")

    def test_a_failed_rollback_switch_keeps_the_previous_release_intact(self):
        self.passed()
        self.deploy()
        self.assertEqual(self.live(), {self.new})
        (self.state / "refused").write_text(self.old + "\n")
        said = self.deploy("rollback", code=1)
        self.assertEqual(self.live(), {self.new}, said)
        self.assertIn(f"commit={self.old}", (self.state / "releases/hub/previous/bin/persona-hub").read_text())
        self.assertIn(f"commit={self.old}", (self.state / "releases/hub/previous/bin/persona-manager").read_text())
        (self.state / "refused").unlink()
        self.deploy("rollback")
        self.assertEqual(self.live(), {self.old})

    def test_databases_query_succeeds_without_hub_json_on_first_install(self):
        missing = self.base / "no-such-hub.json"
        done = subprocess.run([sys.executable, str(ROOT / "scripts/deploy/release_report.py"), str(missing), "databases"],
                              capture_output=True, text=True, check=False)
        self.assertEqual(done.returncode, 0, done.stderr)
        self.assertEqual(done.stdout, "")

    def test_a_word_that_is_no_target_changes_nothing(self):
        self.passed()
        for words in (("rolback",), ("rollback", "--admin-access", "lan")):
            with self.subTest(words=words):
                self.deploy(*words, code=2)
        self.assertEqual((self.live(), self.main()), ({self.old}, {self.old}))


if __name__ == "__main__":
    unittest.main()
