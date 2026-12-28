from contextlib import redirect_stderr
import io
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import cli_channels
from cli_channels import agent_launch_findings, changed_lines, choices, findings, grown, only_removes, production


def git(root, *args):
    subprocess.run(["git", "-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.com",
                    "-c", "commit.gpgsign=false", *args], check=True, capture_output=True)


class CLIChannelsTest(unittest.TestCase):
    def test_supervisor_paths_use_role_capabilities(self):
        path = "server/internal/assistant/tasks_placement.go"
        invalid = (
            'func start(role string) {\n if role == roleLeader && fit.agent == "codex" { launch() }\n}',
            'func startSupervisorAgent() {\n switch launcher {\n case "agy": launch()\n }\n}',
        )
        for code in invalid:
            self.assertTrue(list(findings(path, code, set(range(1, 6)))))
        valid = 'func startSupervisorAgent() {\n if caps.SupportsManagedRole(roleLeader) { launch() }\n}'
        self.assertEqual(list(findings(path, valid, {2})), [])

    def test_new_identity_branch_in_shared_consumers_is_rejected(self):
        cases = {
            "web/src/views/chat/Composer.tsx": 'if (row.agent === "claude") stop()',
            "web/src/views/Chat.tsx": 'if (["claude",\n"codex"].includes(agent)) stop()',
            "server/internal/node/sessions.go": 'if row.Agent == "agy" { stop() }',
            "server/internal/hub/send.go": 'case "agy": send()',
        }
        for path, source in cases.items():
            with self.subTest(path=path):
                self.assertTrue(list(findings(path, source, set(range(1, 4)))))

    def test_branding_metadata_and_adapters_can_name_clis(self):
        for path, code in (
            ("web/src/ui/AgentMark.tsx", 'case "codex": return mark'),
            ("web/src/lib/usage.ts", 'if (caps.harness?.slash_commands) show()'),
            ("server/internal/node/harness/claude/actions.go", 'case "claude": send()'),
            ("web/src/lib/usage.ts", 'const row = { id: "claude" }'),
        ):
            self.assertEqual(list(findings(path, code, {1})), [])

    def test_a_dot_directory_is_not_a_model(self):
        path = "server/internal/node/harness/agy/agyhost/host.go"
        self.assertEqual(list(findings(path, 'return filepath.Join(home, ".gemini")', {1})), [])
        self.assertTrue(list(findings(path, 'if id == "gemini-4-example" {', {1})))

    def test_cli_name_in_a_driver_case_is_not_a_model(self):
        case = 'case "claude", "grok", "agy":'
        self.assertEqual(list(findings("server/internal/node/sessiontools/ready.go", case, {1})), [])

    def test_model_dispatch_in_adapters_and_shared_code_is_rejected(self):
        for path in ("web/src/lib/models.ts", "server/internal/node/harness/agy/models.go"):
            self.assertTrue(list(findings(path, 'if model == "gemini-4-example" {', {1})))
        self.assertTrue(list(findings("web/src/lib/models.ts", 'if (/^gpt-5/.test(model)) expand()', {1})))
        self.assertTrue(list(findings("web/src/lib/models.ts", 'const fallbackFamily = "gpt-5"', {1})))
        self.assertFalse(production("web/src/lib/models.test.ts"))


class ChoicesTest(unittest.TestCase):
    def test_every_choice_by_a_name_counts_once(self):
        path = "server/internal/assistant/start.go"
        for source in (
            'if kind == "codex" { stop() }',
            'if "claude" != row.Kind { stop() }',
            'case "claude", "codex":',
            "case codexAgent, agyAgent:",
            "if l.Source == node.codexAppSource { stop() }",
            'if slices.Contains([]string{"claude", "agy"}, kind) { stop() }',
            'if (["claude",\n"codex"].includes(kind)) stop()',
        ):
            with self.subTest(source=source):
                self.assertEqual(choices(path, source), 1)

    def test_data_comments_marks_and_adapters_do_not_count(self):
        for path, source in (
            ("server/internal/assistant/start.go", 'row := Row{Agent: "codex"}'),
            ("server/internal/assistant/start.go", '\t// kind == "codex": stops'),
            ("web/src/ui/AgentMark.tsx", 'case "codex": return mark'),
            ("server/internal/harnesspolicy/policy.go", 'if id == "codex" { return codex }'),
            ("server/internal/node/harness/codex/start.go", 'if kind == "codex" { stop() }'),
        ):
            with self.subTest(source=source):
                self.assertEqual(choices(path, source), 0)

    def test_the_sum_may_move_and_fall_but_not_rise(self):
        self.assertIsNone(grown({"a.go": 2, "b.go": 1}, {"a.go": 0, "b.go": 3}))
        self.assertIsNone(grown({"a.go": 2}, {}))
        self.assertIn("1 more places", grown({"a.go": 2}, {"a.go": 1, "b.go": 2}))
        self.assertIn("(b.go +2)", grown({"a.go": 2}, {"a.go": 1, "b.go": 2}))


class RemovalTest(unittest.TestCase):
    def test_taking_a_name_out_of_a_line_is_no_new_line(self):
        self.assertTrue(only_removes('case "claude", "codex":', ['case "claude", "codex", "grok":']))
        self.assertTrue(only_removes('if agent != "claude" {', ['if agent != "claude" && agent != "grok" {']))

    def test_anything_added_is_still_judged(self):
        for added, removed in (('case "claude", "agy":', ['case "claude", "codex":']),
                               ('if agent == "codex" {', ['if agent == kind {']),
                               ('case "codex", "claude":', ['case "claude", "codex":']),
                               ('if agent == "codex" {', [])):
            with self.subTest(added=added):
                self.assertFalse(only_removes(added, removed))

    def test_changed_lines_skips_removals_and_keeps_what_is_new(self):
        with tempfile.TemporaryDirectory() as root:
            git(root, "init", "-q")
            source = Path(root) / "server/internal/x/x.go"
            source.parent.mkdir(parents=True)
            source.write_text('case "claude", "codex", "grok":\nfirst()\n')
            git(root, "add", "-A")
            git(root, "commit", "-qm", "base")
            source.write_text('case "claude", "codex":\nfirst()\nif agent == "codex" {\n')
            with patch.object(cli_channels, "ROOT", Path(root)):
                self.assertEqual(changed_lines("HEAD"), {"server/internal/x/x.go": {3}})


class MergeTest(unittest.TestCase):
    def test_a_merge_of_main_is_charged_with_the_branchs_choices_only(self):
        with tempfile.TemporaryDirectory() as root:
            node = Path(root) / "server/internal/node"
            node.mkdir(parents=True)
            git(root, "init", "-q", "-b", "main")
            for name, source in (("base.go", "package node\n"), ("main.go", 'if agent == "codex" {\n')):
                (node / name).write_text(source)
                git(root, "add", "-A")
                git(root, "commit", "-qm", name)
            git(root, "checkout", "-q", "-b", "topic", "main~1")
            git(root, "merge", "--no-ff", "--no-commit", "main")
            (node / "topic.go").write_text('if agent == "agy" {\n')
            errors = io.StringIO()
            with redirect_stderr(errors), patch.object(cli_channels, "ROOT", Path(root)), \
                    patch.object(sys, "argv", ["cli_channels.py", "--base", "main"]):
                self.assertEqual(1, cli_channels.main())
            self.assertIn("1 more places choose by a CLI's name than at the fork point "
                          "(server/internal/node/topic.go +1)", errors.getvalue())
            self.assertNotIn("main.go", errors.getvalue())


class AgentLaunchTest(unittest.TestCase):
    def test_rejects_agent_exec_outside_the_launcher(self):
        for source in (
            'exec.Command("claude", "--print")',
            'exec.CommandContext(ctx, "/opt/bin/codex", "app-server")',
            'exec.CommandContext(\n  ctx,\n  "codex", "app-server")',
            'osproc.CommandContext(ctx, "agy", "models")',
            'spawn("agy", ["models"])',
            'loginShell(ctx, `command claude "$@"`)',
        ):
            with self.subTest(source=source):
                self.assertTrue(list(agent_launch_findings("server/internal/node/start.go", source)))

    def test_checks_background_paths_independent_of_diff(self):
        source = 'func start() {\n go n.modelRecoveryLoop(ctx)\n}'
        self.assertEqual(
            list(agent_launch_findings("server/internal/node/start.go", source)),
            [(2, "unattended agent activity is forbidden")],
        )

    def test_allows_launcher_and_local_service_helpers(self):
        for source in (
            'exec.CommandContext(ctx, resolved.Program, resolved.Args...)',
            'exec.Command(n.bin, "node-agy-mcp")',
            'exec.Command("sqlite3", "-readonly")',
            'loginShell(ctx, `command -v codex`)',
            '// command claude would skip a user shell function',
        ):
            with self.subTest(source=source):
                self.assertEqual(list(agent_launch_findings("server/internal/node/start.go", source)), [])
