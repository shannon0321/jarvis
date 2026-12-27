import unittest

from documentation import problems


class Documentation(unittest.TestCase):
    def test_guides_link_to_sources_and_runtime_markdown_keeps_its_package_paths(self):
        files = {
            "AGENTS.md": "[Protocol](AGENTS/protocol.md#history)",
            "AGENTS/protocol.md": "[Root](../AGENTS.md) [Sample](../spec/items.json) [Example](https://example.com/)",
            "spec/items.json": "{}",
            "server/internal/prompts/assistant/chat.md": "",
            "server/internal/assistant/tooldocs/tool_docs/task_plan/SKILL.md": "",
            "server/internal/assistant/tooldocs/tool_docs/_shared/asking-the-owner.md": "",
            "server/internal/assistantskills/builtin/example/SKILL.md": "",
            "server/internal/assistantskills/builtin/example/references/tools.md": "",
        }
        self.assertEqual(list(problems(set(files), files.__getitem__)), [])

    def test_reports_stray_unlinked_and_dangling_documents(self):
        files = {"AGENTS.md": "[Broken](AGENTS/missing.md)", "AGENTS/extra.md": "", "schema/README.md": ""}
        errors = list(problems(set(files), files.__getitem__))
        self.assertTrue(any("schema/README.md: move" in line for line in errors))
        self.assertTrue(any("AGENTS/extra.md: add a link" in line for line in errors))
        self.assertTrue(any("missing link target AGENTS/missing.md" in line for line in errors))

    def test_root_documents_are_entry_points_whose_links_are_checked(self):
        files = {"AGENTS.md": "[Read me](README.md)", "README.md": "[Guide](AGENTS/guide.md) [License](LICENSE)",
                 "SECURITY.md": "[Missing](AGENTS/gone.md)", "AGENTS/guide.md": "", "LICENSE": "", "docs/README.md": ""}
        errors = list(problems(set(files), files.__getitem__))
        self.assertEqual(errors, ["docs/README.md: move this document under AGENTS/",
                                  "SECURITY.md: missing link target AGENTS/gone.md",
                                  "docs/README.md: add a link from the owning guide or reference index"])

    def test_rejects_even_a_linked_new_task_plan(self):
        files = {"AGENTS.md": "[Plan](AGENTS/plans/new.md)", "AGENTS/plans/new.md": "# A task"}
        self.assertEqual(len(list(problems(set(files), files.__getitem__))), 1)
