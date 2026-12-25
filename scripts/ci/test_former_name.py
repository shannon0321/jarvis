import unittest

from former_name import NAME, holds, problems, shrunk


class FormerName(unittest.TestCase):
    RECORD = {"server/compat.go": 3, "web/compat.ts": 2}

    def test_only_the_recorded_readers_may_hold_it(self):
        self.assertEqual(list(problems({"server/compat.go": 3, "web/compat.ts": 1}, self.RECORD)), [])
        errors = list(problems({"server/compat.go": 4, "web/locales/en.json": 1}, self.RECORD))
        self.assertEqual(len(errors), 2)
        self.assertIn("server/compat.go: 4 lines", errors[0])
        self.assertIn("web/locales/en.json: holds", errors[1])
        self.assertFalse(any(NAME in error for error in errors))

    def test_the_published_project_name_is_not_the_former_name(self):
        for line in ("module github.com/shannon0321/%s/server", 'return "com.shannon0321.%s." + program',
                     "https://github.com/shannon0321/%s-docs"):
            with self.subTest(line=line):
                self.assertFalse(holds("server/go.mod", line % NAME))
        self.assertFalse(holds("README.md", "# " + NAME.title()))
        for line in ("Welcome to %s", "other-shannon0321/%s", "github.com/someone/%s",
                     "module github.com/shannon0321/%s/server // %s"):
            with self.subTest(line=line):
                self.assertTrue(holds("web/src/app.ts", line.replace("%s", NAME)))

    def test_the_record_only_shrinks(self):
        self.assertEqual(shrunk({"server/compat.go": 1, "new.go": 5}, self.RECORD), {"server/compat.go": 1})
        self.assertEqual(shrunk({"server/compat.go": 9}, self.RECORD), {"server/compat.go": 3})


if __name__ == "__main__":
    unittest.main()
