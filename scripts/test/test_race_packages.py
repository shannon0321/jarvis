"""Which server packages the race detector runs on (race_packages.py)."""
import contextlib
import io
from pathlib import Path
import tempfile
import unittest

import race_packages as rp

PURE = '''package pure

import (
	"strings"
	"sync"
)

// go func() { ch <- 1 }() is only a comment; so is select {.
var once sync.Once
var mu sync.Mutex
var mux = struct{ handler string }{"http.ServeMux"}

func Words(text string) []string {
	goroutines, cargo := "go run ./x", `go func() { <-done }()`
	_ = '"'
	_, _ = goroutines, cargo
	once.Do(func() {})
	return strings.Fields(text) /* chan in a block comment */
}
'''


class StripTests(unittest.TestCase):
    def test_comments_and_literals_go_and_their_text_is_kept_aside(self):
        code, literals = rp.strip('a := "x // y" // tail\nb := `go\nfunc` /* c\nd */ e := \'"\'\n')
        self.assertEqual(code, 'a := "#0" \nb := "#1" \n e := "#2"\n')
        self.assertEqual(literals, ["x // y", "go\nfunc", '"'])

    def test_escaped_quotes_stay_inside_their_literal(self):
        code, literals = rp.strip(r'''s := "a\"go f()\\" + 'x' + '\''; go f()''')
        self.assertEqual(literals, [r'a\"go f()\\', "x", r"\'"])
        self.assertTrue(code.endswith("; go f()"))

    def test_imports_come_from_single_lines_blocks_and_aliases(self):
        source = 'package x\n\nimport "sync/atomic"\nimport (\n\tre "regexp"\n\t_ "embed"\n)\n\nvar s = "os/signal"\n'
        self.assertEqual(rp.imports(*rp.strip(source)), ["regexp", "embed", "sync/atomic"])


class ReasonTests(unittest.TestCase):
    def test_pure_code_with_a_mutex_a_once_and_lookalike_words_is_exempt(self):
        self.assertEqual(rp.reason(PURE), "")

    def test_each_marker_makes_a_file_concurrent(self):
        for body, why in (("go worker(ctx)", "go statement"), ("go func() {}()", "go statement"),
                          ("t.Parallel()", "parallel test"), ("wg.Go(worker)", "go call"),
                          ("var c chan int", "channel"), ("x := <-c", "receive or send"), ("c <- 1", "receive or send"),
                          ("select {\ncase <-c:\n}", "channel"), ("time.AfterFunc(d, f)", "AfterFunc"),
                          ("context.AfterFunc(ctx, f)", "AfterFunc"), ("signal.Notify(c)", "signal handler"),
                          ("srv := httptest.NewServer(h)", "server"), ("ln, _ := net.Listen(\"tcp\", a)", "server"),
                          ("http.ListenAndServe(a, h)", "server")):
            with self.subTest(body=body):
                self.assertEqual(rp.reason("package x\n\nfunc f() {\n\t%s\n}\n" % body), why)

    def test_concurrency_imports_make_a_file_concurrent_and_sync_alone_does_not(self):
        for path, why in (("sync/atomic", "import sync/atomic"), ("os/signal", "import os/signal"),
                          ("golang.org/x/sync/errgroup", "import golang.org/x/sync/errgroup"), ("sync", "")):
            with self.subTest(path=path):
                self.assertEqual(rp.reason('package x\n\nimport (\n\t"%s"\n)\n' % path), why)


class PackageTests(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory(prefix="race-packages-")
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)

    def write(self, relative, text):
        path = self.root / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)

    def test_a_test_file_or_a_build_tagged_file_with_a_marker_makes_its_package_concurrent(self):
        self.write("internal/pure/pure.go", PURE)
        self.write("internal/viatest/a.go", PURE)
        self.write("internal/viatest/a_test.go", "package pure\n\nfunc TestA(t *testing.T) {\n\tgo Words(\"\")\n}\n")
        self.write("internal/arrow/a_test.go", "package x\n\nfunc TestRead(t *testing.T) { <-ready }\n")
        self.assertEqual(rp.classify(self.root / "internal/arrow"), "a_test.go: receive or send")
        self.write("internal/viatag/a_windows.go", "//go:build windows\n\npackage x\n\nvar c chan int\n")
        self.assertEqual(rp.classify(self.root / "internal/pure"), "")
        self.assertEqual(rp.classify(self.root / "internal/viatest"), "a_test.go: go statement")
        self.assertEqual(rp.classify(self.root / "internal/viatag"), "a_windows.go: channel")

    def test_every_directory_with_go_files_is_a_package_but_testdata_and_hidden_ones(self):
        for relative in ("main.go", "cmd/tool/main.go", "internal/a/a.go", "internal/a/testdata/x/main.go",
                         "internal/.cache/x.go", "internal/_old/x.go", "internal/b/notes.txt"):
            self.write(relative, "package x\n")
        self.assertEqual(rp.packages(self.root), [".", "./cmd/tool", "./internal/a"])

    def test_package_arguments_are_normalized(self):
        for given in ("./internal/db", "internal/db", "server/internal/db", "./internal/db/"):
            self.assertEqual(rp.normalize(given), "./internal/db")
        self.assertEqual(rp.normalize("."), ".")

    def test_main_prints_one_side_and_counts_both(self):
        self.write("internal/pure/pure.go", PURE)
        self.write("internal/busy/busy.go", "package busy\n\nfunc f() { go f() }\n")
        for argv, printed in (([], "./internal/busy\n"), (["--exempt"], "./internal/pure\n"),
                              (["-v"], "./internal/busy\tbusy.go: go statement\n"),
                              (["--exempt", "internal/busy"], "")):
            with self.subTest(argv=argv):
                out, err = io.StringIO(), io.StringIO()
                with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                    self.assertEqual(rp.main(["--server", str(self.root), *argv]), 0)
                self.assertEqual(out.getvalue(), printed)
                self.assertRegex(err.getvalue(), r"^race_packages: \d+ concurrent, \d+ exempt from -race, of \d+ packages\n$")

    def test_the_store_package_of_this_repository_is_raced(self):
        self.assertTrue(rp.classify(rp.SERVER / "internal/db"))


if __name__ == "__main__":
    unittest.main()
