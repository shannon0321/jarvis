package turnmodel

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// commandKinds are the kinds of work a shell command line does (CommandKind, proto.LifecycleActivityClasses), most
// telling first: a line that does several things is the first of them here (waiting for CI before tests: gh run
// watch; tests before builds: go build && go test; a release before its build).
var commandKinds = []string{"ci", "pr_create", "pr_merge", "release", "deploy", "test", "lint", "build", "install", "push",
	"commit", "sync", "diff", "waiting", "simulator", "search_code", "read_files"}

// CommandKind is the kind of work a shell command line does (commandKinds), read from the programs it runs and their
// arguments as the shell parses them; "" when it runs nothing of a known kind or does not parse.
func CommandKind(cmd string) string {
	return lineKind(strings.ToLower(cmd), 0)
}

func lineKind(cmd string, depth int) string {
	if strings.TrimSpace(cmd) == "" {
		return ""
	}
	file, err := syntax.NewParser().Parse(strings.NewReader(cmd), "")
	if err != nil {
		return ""
	}
	best, first := len(commandKinds), true
	note := func(kind string) {
		if i := slices.Index(commandKinds, kind); i >= 0 && i < best {
			best = i
		}
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.WhileClause:
			note("waiting") // a loop that polls until something holds
		case *syntax.CallExpr:
			note(callKind(callWords(n), first, depth))
			first = false
		}
		return true
	})
	if best == len(commandKinds) {
		return ""
	}
	return commandKinds[best]
}

// callWords are a simple command's words as the shell passes them, "" for a word that is not literal (an expansion,
// a substitution).
func callWords(call *syntax.CallExpr) []string {
	words := make([]string, len(call.Args))
	for i, w := range call.Args {
		var b strings.Builder
		for _, part := range w.Parts {
			switch p := part.(type) {
			case *syntax.Lit:
				b.WriteString(p.Value)
			case *syntax.SglQuoted:
				b.WriteString(p.Value)
			case *syntax.DblQuoted:
				for _, inner := range p.Parts {
					if lit, ok := inner.(*syntax.Lit); ok {
						b.WriteString(lit.Value)
					}
				}
			}
		}
		words[i] = b.String()
	}
	return words
}

// Programs that run the command after them (and their own flags): sudo go test, npx vitest, xcrun simctl; timeout takes
// its duration first.
var commandWrappers = []string{"sudo", "time", "timeout", "nohup", "nice", "command", "exec", "xcrun", "npx", "bunx", "pnpx"}

// Interpreters that run the script or module named after them.
var commandInterpreters = []string{"sh", "bash", "zsh", "dash", "python", "python3", "node", "ruby", "perl"}

// callKind is the kind of work one simple command does (words lower-cased). first: it is the line's first command,
// the only one whose sleeping or reading a file says what the line does.
func callKind(words []string, first bool, depth int) string {
	words, script := unwrapCommand(words)
	if script != "" {
		if depth > 0 {
			return ""
		}
		return lineKind(script, depth+1)
	}
	if len(words) == 0 || words[0] == "" {
		return ""
	}
	prog, args := path.Base(words[0]), words[1:]
	sub := ""
	if i := slices.IndexFunc(args, func(a string) bool { return !strings.HasPrefix(a, "-") }); i >= 0 {
		sub = args[i]
	}
	has := func(want ...string) bool {
		return slices.ContainsFunc(args, func(a string) bool { return slices.Contains(want, a) })
	}
	switch prog {
	case "gh":
		return ghKind(args)
	case "git":
		return gitKind(args)
	case "go":
		return map[string]string{"test": "test", "vet": "lint", "build": "build", "mod": "install", "get": "install"}[sub]
	case "cargo":
		return map[string]string{"test": "test", "clippy": "lint", "vet": "lint", "build": "build", "publish": "release"}[sub]
	case "swift":
		return map[string]string{"test": "test", "build": "build"}[sub]
	case "mvn", "dotnet", "deno":
		return map[string]string{"test": "test"}[sub]
	case "bun":
		return map[string]string{"test": "test", "install": "install", "ci": "install", "add": "install"}[sub]
	case "npm", "pnpm", "yarn":
		return packageScriptKind(prog, args)
	case "pytest", "jest", "vitest", "ctest", "rspec", "phpunit", "unittest":
		return "test"
	case "xcodebuild":
		if has("test", "test-without-building") {
			return "test"
		}
		return "build"
	case "gradlew":
		if slices.ContainsFunc(args, func(a string) bool {
			a = a[strings.LastIndexByte(a, ':')+1:] // a project's task: app:connectedDebugAndroidTest
			return a == "test" || a == "check" || strings.HasPrefix(a, "connected") && strings.HasSuffix(a, "test")
		}) {
			return "test"
		}
		return "build"
	case "make":
		if has("test", "check") {
			return "test"
		}
		return "build"
	case "golangci-lint", "eslint", "swiftlint", "ruff", "flake8", "mypy", "shellcheck":
		return "lint"
	case "prettier":
		if has("--check") {
			return "lint"
		}
	case "tsc", "xcodegen", "cmake":
		return "build"
	case "docker":
		if sub == "build" {
			return "build"
		}
	case "pip", "pip3", "brew", "pod":
		if sub == "install" {
			return "install"
		}
	case "kubectl":
		if sub == "apply" || sub == "rollout" {
			return "deploy"
		}
	case "wrangler":
		if sub == "deploy" {
			return "deploy"
		}
	case "simctl":
		return "simulator"
	case "rg", "grep", "ag", "find":
		return "search_code"
	case "wait":
		return "waiting"
	case "sleep":
		if first {
			return "waiting"
		}
	case "cat", "head", "tail", "less", "bat":
		if first {
			return "read_files"
		}
	case "sed":
		if first && has("-n") {
			return "read_files"
		}
	}
	return scriptKind(words[0])
}

// unwrapCommand is words without the wrappers in front of the command they run (sudo, env and its assignments, an
// interpreter and its flags before the script, python -m before the module, uv run, bundle exec, npm exec), or the
// script a shell's -c runs.
func unwrapCommand(words []string) (rest []string, script string) {
	for len(words) > 0 {
		prog := path.Base(words[0])
		switch {
		case slices.Contains(commandWrappers, prog), prog == "env":
			words = words[1:]
			for len(words) > 0 && (strings.HasPrefix(words[0], "-") || prog == "env" && strings.Contains(words[0], "=")) {
				words = words[1:]
			}
			if prog == "timeout" && len(words) > 0 {
				words = words[1:]
			}
		case slices.Contains(commandInterpreters, prog):
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				flag := words[0]
				switch {
				case flag == "-m" && len(words) > 1: // python -m pytest
					return words[1:], ""
				case !strings.HasPrefix(flag, "--") && strings.HasSuffix(flag, "c") && len(words) > 1 && isShell(prog): // bash -lc '…'
					return nil, words[1]
				}
				words = words[1:]
			}
		case len(words) > 1 && (slices.Contains([]string{"uv", "poetry", "pipenv", "pdm", "hatch"}, prog) && words[1] == "run" ||
			prog == "bundle" && words[1] == "exec" ||
			slices.Contains([]string{"npm", "pnpm", "yarn"}, prog) && (words[1] == "exec" || words[1] == "dlx")):
			words = words[2:]
		default:
			return words, ""
		}
	}
	return words, ""
}

func isShell(prog string) bool {
	return prog == "sh" || prog == "bash" || prog == "zsh" || prog == "dash"
}

// ghKind is the kind of a gh command: waiting on checks, opening or merging a pull request.
func ghKind(args []string) string {
	if slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "statuscheckrollup") }) {
		return "ci"
	}
	if len(args) < 2 {
		return ""
	}
	switch args[0] + " " + args[1] {
	case "pr checks", "run watch", "run view", "run list":
		return "ci"
	case "pr create":
		return "pr_create"
	case "pr merge":
		return "pr_merge"
	case "pr view":
		if slices.ContainsFunc(args[2:], func(a string) bool { return strings.Contains(a, "checks") }) {
			return "ci"
		}
	}
	return ""
}

// gitKind is the kind of a git command by its subcommand, after git's own options (-C dir, -c key=value, --no-pager).
func gitKind(args []string) string {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		if args[0] == "-c" && len(args) > 1 { // -C dir or -c key=value (lower-cased alike)
			args = args[1:]
		}
		args = args[1:]
	}
	if len(args) == 0 {
		return ""
	}
	switch args[0] {
	case "push":
		return "push"
	case "commit":
		return "commit"
	case "rebase", "merge", "pull", "fetch", "cherry-pick":
		return "sync"
	case "diff", "log", "show", "status", "blame":
		return "diff"
	case "grep":
		return "search_code"
	}
	return ""
}

// packageScriptKind is the kind of an npm, pnpm or yarn command: a test, lint or build script (run or not), an
// install, a publish.
func packageScriptKind(prog string, args []string) string {
	if len(args) == 0 {
		return ""
	}
	sub := args[0]
	switch sub {
	case "install", "ci", "add", "i":
		return "install"
	case "publish":
		if prog == "npm" {
			return "release"
		}
		return ""
	case "run", "run-script":
		if len(args) < 2 {
			return ""
		}
		sub = args[1]
	}
	for _, kind := range []string{"test", "lint", "build"} {
		if sub == kind || strings.HasPrefix(sub, kind) && len(sub) > len(kind) && !wordByte(sub[len(kind)]) {
			return kind
		}
	}
	return ""
}

// scriptKind is the kind of a script by its name: a test script (test-*.sh, anything under scripts/test/), a deploy,
// release or publish script.
func scriptKind(word string) string {
	if strings.Contains(word, "scripts/test/") {
		return "test"
	}
	stem, ext := path.Base(word), ""
	if i := strings.LastIndexByte(stem, '.'); i > 0 {
		stem, ext = stem[:i], stem[i+1:]
	}
	named := func(name string) bool {
		return stem == name || strings.HasSuffix(stem, name) && !wordByte(stem[len(stem)-len(name)-1])
	}
	switch {
	case ext != "sh" && ext != "py":
		return ""
	case named("release"), named("publish"):
		return "release"
	case ext == "sh" && named("deploy"):
		return "deploy"
	case ext == "sh" && (strings.HasPrefix(stem, "test-") || strings.HasPrefix(stem, "test_") ||
		strings.Contains(stem, "-test-") || strings.Contains(stem, "-test_")):
		return "test"
	}
	return ""
}

// wordByte: b is a letter, a digit or an underscore (regexp's \w).
func wordByte(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || b == '_'
}
