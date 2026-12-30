"""Real Git modes, modules and Go selections in a disposable source tree."""
import json
from pathlib import Path
import re
import subprocess
import tempfile
import unittest
from unittest import mock

import layer_inputs as inputs


class LayerInputs(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.repo = Path(tmp.name)
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.name", "Test")
        self.git("config", "user.email", "test@example.com")
        self.write(inputs.POLICY, Path(inputs.__file__).with_name("source-policy.json").read_text())
        self.write("server/go.mod", "module example.com/server\n\ngo 1.22\nrequire example.com/sdk v0.0.0\n"
                   "replace example.com/sdk => ../sdk/go\n")
        self.write("server/go.sum", "")
        self.write("server/build-tags.txt", "public")
        self.write("sdk/go/go.mod", "module example.com/sdk\n\ngo 1.22\n")
        self.write("sdk/go/api.go", "package sdk\n")
        self.write("server/lib/lib.go", "package lib\n")
        self.write("server/lib/opt_linux.go", "//go:build public\n\npackage lib\n")
        self.write("server/cmd/password-wasm/login_js.go", "package main\nfunc main() {}\n")
        self.write("server/cmd/personad/main.go", 'package main\nimport _ "example.com/server/cli"\nfunc main() {}\n')
        self.write("server/cli/cli.go", "package cli\n")
        self.write("web/src/app.ts", "export {}")
        for role, uses in {"node": 'import _ "example.com/server/lib"', "manager": 'import _ "example.com/sdk"',
                           "link": "", "hub": 'import _ "embed"\n//go:embed pages/*\nvar pages string'}.items():
            self.write(f"server/cmd/persona-{role}/main.go", f"package main\n{uses}\nfunc main() {{}}\n")
        self.write("server/cmd/persona-hub/pages/index", "page")
        self.commit("base")

    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.repo, text=True).strip()

    def write(self, name, data):
        file = self.repo / name
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(data)

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-q", "--allow-empty", "-m", message)
        return self.git("rev-parse", "HEAD")

    def keys(self, ref="HEAD", platform="linux-amd64"):
        return inputs.compute_role_keys(self.repo, ref, platform)

    def test_same_tree_skipped_releases_and_a_revert(self):
        first = self.git("rev-parse", "HEAD")
        mirror = self.commit("another history")
        self.assertNotEqual(first, mirror)
        keys = self.keys(first)
        self.assertEqual(keys, self.keys(mirror))
        self.assertEqual(set(keys), {"web", "hub", "manager", "node", "link", "personad"})
        self.assertTrue(all(re.fullmatch("[0-9a-f]{64}", key) for key in keys.values()))
        self.write("server/lib/lib_test.go", "package lib\n")
        self.write("web/src/app.test.ts", "test")
        self.write("README.md", "read me")
        self.assertEqual(keys, self.keys(self.commit("test only")))
        self.write("web/src/app.ts", "export const x = 1")
        self.commit("client")
        self.write("server/cmd/persona-hub/pages/index", "embedded")
        self.commit("hub")
        (self.repo / "server/lib/opt_linux.go").unlink()
        last = self.commit("drop tagged source")
        self.assertEqual(inputs.changed_layers(self.repo, first, last, "linux-amd64"), ["node", "server", "web"])
        self.assertEqual(inputs.changed_layers(self.repo, first, last, "darwin-arm64"), ["server", "web"])
        self.assertEqual(self.keys(last)["web"], self.keys(last, "darwin-arm64")["web"])
        self.git("restore", "--source=" + first, "--", "server", "web")
        self.assertEqual(inputs.changed_layers(self.repo, first, self.commit("undo"), "linux-amd64"), [])

    def test_personad_uses_its_own_command_and_dependency_closure_on_both_histories(self):
        first = self.git("rev-parse", "HEAD")
        self.write("server/cmd/personad/main.go", 'package main\nimport _ "example.com/server/cli"\nfunc main() { println(1) }\n')
        candidate = self.commit("combined command only")
        mirror = self.git("commit-tree", self.git("rev-parse", "HEAD^{tree}"), "-p", first, "-p", candidate, "-m", "mirror")
        report = inputs.input_report(self.repo, candidate, first)
        self.assertEqual(report["changed_layers"], ["server"])
        self.assertEqual(inputs.input_report(self.repo, mirror, candidate),
                         {"targets": report["targets"], "changed_layers": []})
        before = inputs.input_report(self.repo, first)["targets"]
        for platform, keys in report["targets"].items():
            self.assertEqual({role for role in keys if keys[role] != before[platform][role]}, {"personad"})
        self.write("server/cli/cli.go", "package cli\nconst Mode = 2\n")
        changed = self.keys(self.commit("combined dependency"))
        self.assertNotEqual(changed["personad"], report["targets"]["linux-amd64"]["personad"])

    def test_input_report_pins_the_moving_target_once(self):
        base = self.git("rev-parse", "HEAD")
        self.write("web/src/app.ts", "export const value = 1")
        self.commit("web")
        with mock.patch.object(inputs, "tree_id", wraps=inputs.tree_id) as resolve:
            report = inputs.input_report(self.repo, "HEAD", base, ("linux-amd64",))
            self.assertEqual([call.args[1] for call in resolve.call_args_list], ["HEAD", base])
        self.assertEqual(report["changed_layers"], ["web"])
        self.assertEqual(report["targets"]["linux-amd64"], self.keys())

    def test_modes_sdk_and_wasm_are_local_to_their_roles(self):
        before = self.keys()
        (self.repo / "server/cmd/persona-link/main.go").chmod(0o755)
        self.write("sdk/go/api.go", "package sdk\nconst Version = 2\n")
        self.write("server/cmd/password-wasm/login_js.go", "package main\nfunc main() { println(2) }\n")
        after = self.keys(self.commit("role inputs"))
        self.assertEqual({k for k in after if before[k] != after[k]}, {"manager", "link", "web"})
        self.assertEqual(json.loads((self.repo / inputs.POLICY).read_text())["classifier"], 1)
