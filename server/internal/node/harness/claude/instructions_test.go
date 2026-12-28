package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func link(t *testing.T, target, path string) string {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	return path
}

// project is ProjectInstructions as a start in dir takes it: the folders it adds, which Claude Code may not write in.
func project(t *testing.T, state, dir string, excludes bool) (folders []string, err error) {
	t.Helper()
	flags, env, err := ProjectInstructions(state, dir, excludes)
	if flags == nil {
		if env != nil {
			t.Errorf("%s: %q without a folder", dir, env)
		}
		return nil, err
	}
	for len(flags) > 2 && flags[0] == "--add-dir" {
		folders, flags = append(folders, flags[1]), flags[2:]
	}
	own := filepath.Join(realDir(t, state), projectInstructions)
	if !slices.Equal(flags, []string{"--disallowedTools", "Edit(/" + filepath.ToSlash(own) + "/**)"}) ||
		!slices.Equal(env, []string{"CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1"}) {
		t.Errorf("%s: started with %q %q", dir, flags, env)
	}
	for _, folder := range folders {
		if !strings.HasPrefix(folder, own+string(filepath.Separator)) {
			t.Errorf("%s: %s is added", dir, folder)
		}
	}
	return folders, err
}

// handed are the files a start is given with folders, in their order, and how many of them as links.
func handed(t *testing.T, folders []string) (files []string, links int) {
	t.Helper()
	for i, folder := range folders {
		path := filepath.Join(folder, "CLAUDE.md")
		if to, err := os.Readlink(path); err == nil {
			if !strings.HasSuffix(folder, strings.TrimPrefix(filepath.Dir(to), filepath.VolumeName(to))) {
				t.Errorf("%s does not say that %s is from there", folder, to)
			}
			files, links = append(files, to), links+1
			continue
		}
		text, err := os.ReadFile(path)
		if err != nil || i < len(folders)-1 {
			t.Fatalf("folder %d of %d: %q, %v", i+1, len(folders), text, err)
		}
		for line := range strings.Lines(string(text)) {
			file, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "@")
			if !ok {
				t.Fatalf("not an import: %q", line)
			}
			files = append(files, strings.ReplaceAll(file, `\ `, " "))
		}
	}
	return files, links
}

// A start gets the instruction files of its folder's repository, the outermost first, whatever its launcher's setting
// sources, and nothing where there are none. A file above its folder is a link: Claude Code imports none from there. It
// never gets the repository's own folder, whose settings could switch something on, nor a file from outside it.
func TestProjectInstructions(t *testing.T) {
	root := realDir(t, t.TempDir())
	state := filepath.Join(root, "state")
	at := func(path string) string { return filepath.Join(root, filepath.FromSlash(path)) }
	for _, file := range []string{
		"above/AGENTS.md", // above the repository: not its own
		"above/repo/.git/HEAD", "above/repo/AGENTS.md", "above/repo/.claude/settings.json", "above/repo/a/b/AGENTS.md",
		"above/repo/.worktrees/w/.git", "above/repo/.worktrees/w/AGENTS.md", // a worktree in its main checkout
		"both/.git/HEAD", "both/CLAUDE.md", "both/.claude/CLAUDE.md", "both/AGENTS.md", "both/CLAUDE.local.md",
		"deep/.git/HEAD", "deep/AGENTS.md", "deep/a/AGENTS.md", "deep/a/b/CLAUDE.md", "alias/.git/HEAD", "alias/AGENTS.md",
		"bare/.git/HEAD", "bare/x", "leak/.git/HEAD", "leak/.claude/rules/x", "leak/a/.claude/x", "plain/AGENTS.md", "plain/sub/x", "odd/__a b__/AGENTS.md",
		"one/.git/HEAD", "one/AGENTS.md", "one/a/x", "rule/.git/HEAD", "rule/.tool/rules.mdc",
		"rules/.git/HEAD", "rules/AGENTS.md", "rules/.claude/rules/a.md", "rules/.claude/rules/go/b.md", "rules/.claude/rules/c.txt", "rules/docs/d.md", "rules/a/x",
	} {
		write(t, at(file), file)
	}
	write(t, at("one/CLAUDE.md"), "# Rules\n\n@AGENTS.md\n")
	link(t, ".tool/rules.mdc", at("rule/AGENTS.md"))                                               // no kind of file that Claude Code imports
	write(t, at("rules/.claude/rules/web.md"), "---\ntags:\n- some\npaths:\n- web/**\n---\nweb\n") // for some files only
	write(t, at("rules/.claude/rules/z.md"), "---\ndescription: for all\n---\npaths: none\n")
	link(t, "../../docs", at("rules/.claude/rules/shared"))
	link(t, ".", at("rules/docs/round"))
	link(t, os.DevNull, at("leak/.claude/rules/x.md"))
	link(t, at("above"), at("leak/a/.claude/rules"))
	link(t, "AGENTS.md", at("alias/CLAUDE.md"))
	link(t, at("above/repo"), at("linked"))
	link(t, at("above/AGENTS.md"), at("leak/AGENTS.md")) // a repository that would show the model a file of the owner's
	link(t, at("above/AGENTS.md"), at("leak/a/AGENTS.md"))

	for _, tc := range []struct {
		dir   string
		files []string
		links int // at least: a path Markdown would break is one too
	}{
		{"above/repo", []string{"above/repo/AGENTS.md"}, 0},
		{"linked", []string{"above/repo/AGENTS.md"}, 0},
		{"above/repo/.worktrees/w", []string{"above/repo/.worktrees/w/AGENTS.md"}, 0},
		{"above/repo/a/b", []string{"above/repo/AGENTS.md", "above/repo/a/b/AGENTS.md"}, 1},
		{"above/repo/a", []string{"above/repo/AGENTS.md"}, 1},
		{"deep/a/b", []string{"deep/AGENTS.md", "deep/a/AGENTS.md", "deep/a/b/CLAUDE.md"}, 2},
		{"both", []string{"both/CLAUDE.md", "both/.claude/CLAUDE.md", "both/CLAUDE.local.md"}, 0},
		{"alias", []string{"alias/AGENTS.md"}, 0},
		{"plain", []string{"plain/AGENTS.md"}, 0},
		{"odd/__a b__", []string{"odd/__a b__/AGENTS.md"}, 1},
		{"one", []string{"one/CLAUDE.md", "one/AGENTS.md"}, 0},
		{"one/a", []string{"one/CLAUDE.md", "one/AGENTS.md"}, 2}, // it would not follow the first one's import from here
		{"rule", []string{"rule/.tool/rules.mdc"}, 1},
		{"rules", []string{"rules/AGENTS.md", "rules/.claude/rules/a.md", "rules/.claude/rules/go/b.md", "rules/docs/d.md", "rules/.claude/rules/z.md"}, 0},
		{"rules/a", []string{"rules/AGENTS.md", "rules/.claude/rules/a.md", "rules/.claude/rules/go/b.md", "rules/docs/d.md", "rules/.claude/rules/z.md"}, 5},
		{"leak", nil, 0},
		{"leak/a", nil, 0},
		{"bare", nil, 0},
		{"plain/sub", nil, 0},
		{"gone", nil, 0},
	} {
		folders, err := project(t, state, at(tc.dir), false)
		if (err != nil) != strings.HasPrefix(tc.dir, "leak") { // a file that is left out is said
			t.Errorf("%s: %v", tc.dir, err)
		}
		var files []string
		for _, file := range tc.files {
			files = append(files, at(file))
		}
		if got, links := handed(t, folders); !slices.Equal(got, files) || links < tc.links {
			t.Errorf("%s: given %q, %d of them links, want %q and %d", tc.dir, got, links, files, tc.links)
		}
	}
}

// A link has a path of Persona's, which the owner's claudeMdExcludes does not name: with one set, a start goes without
// the files it would link to, and an import, which Claude Code matches itself, stays.
func TestProjectInstructionsLeaveExcludesToTheOwner(t *testing.T) {
	home, repo := t.TempDir(), realDir(t, t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	write(t, filepath.Join(repo, ".git", "HEAD"), "")
	above, dir := write(t, filepath.Join(repo, "AGENTS.md"), "rules"), filepath.Dir(write(t, filepath.Join(repo, "a", "AGENTS.md"), "more"))
	for file, config := range map[string]string{
		"": "",
		filepath.Join(home, ".claude/settings.json"):      "",
		filepath.Join(home, ".work/settings.json"):        filepath.Join(home, ".work"),
		filepath.Join(dir, ".claude/settings.json"):       "",
		filepath.Join(dir, ".claude/settings.local.json"): "",
	} {
		own := filepath.Join(dir, "AGENTS.md")
		want := []string{above, own}
		if file != "" {
			write(t, file, `{"claudeMdExcludes":["**/AGENTS.md"]}`)
			if want = nil; importable(dir, own) {
				want = []string{own}
			}
		}
		folders, err := project(t, filepath.Join(home, "state"), dir, ExcludesInstructions(config, dir))
		if got, _ := handed(t, folders); !slices.Equal(got, want) || (err != nil) != (file != "") {
			t.Errorf("excludes in %q: given %q, %v, want %q", file, got, err, want)
		}
		_ = os.Remove(file)
	}
}

// The folders of a repository or a worktree that is gone go too, some time after its last start.
func TestProjectInstructionsForgetUnusedFolders(t *testing.T) {
	state := realDir(t, t.TempDir())
	start := func() string {
		t.Helper()
		dir := t.TempDir()
		write(t, filepath.Join(dir, "AGENTS.md"), "rules")
		folders, err := project(t, state, dir, false)
		if err != nil || len(folders) != 1 {
			t.Fatalf("%q, %v", folders, err)
		}
		own := filepath.Join(state, projectInstructions)
		key, _, _ := strings.Cut(filepath.ToSlash(strings.TrimPrefix(folders[0], own+string(filepath.Separator))), "/")
		return filepath.Join(own, key)
	}
	gone, kept := start(), start()
	for folder, age := range map[string]time.Duration{gone: unusedFor + time.Hour, kept: unusedFor - time.Hour} {
		if err := os.Chtimes(folder, time.Now(), time.Now().Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	start()
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("a folder no start took for longer than %s is still there: %v", unusedFor, err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Error(err)
	}
}

// A rule is for some files only when its header names paths that leave some out.
func TestScopedRule(t *testing.T) {
	for text, want := range map[string]bool{
		"": false, "text\n": false, "# Title\n\n---\npaths: web/**\n---\n": false, "---\ndescription: x\n---\npaths: web/**\n": false,
		"---\npaths:\n---\n": false, "---\npaths: \"**\"\n---\n": false, "---\npaths: [\"**\"]\n---\n": false, "---\npaths:\n  - '**/**'\n---\n": false,
		"---\npaths: web/**\n---\n": true, "---\ntags:\n- a\npaths:\n- \"**\"\n- '**/*.go'\n---\n": true, "---\r\npaths: web/**\r\n---\r\n": true,
		"\ufeff---\n\"paths\": web/**\n---\n": true, "---\npaths: **/*.go\n---\n": true, // not YAML, which Claude Code reads all the same
		"---\ndescription: Go: all of it\n---\n": false, "---\npaths: []\n---\n": false, "---\nx: &x web/**\npaths: *x\n---\n": true,
	} {
		if got := scopedRule(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

// An import names a Markdown file inside the folder of the start, by a path Markdown leaves whole.
func TestImportPath(t *testing.T) {
	for file, want := range map[string]string{
		"/r/AGENTS.md": "/r/AGENTS.md", "/r/.claude/CLAUDE.md": "/r/.claude/CLAUDE.md", "/r/snake_case/a.b-c/AGENTS.md": "/r/snake_case/a.b-c/AGENTS.md",
		"/r/two words/AGENTS.md": `/r/two\ words/AGENTS.md`, "/r/项目/AGENTS.md": "/r/项目/AGENTS.md",
		"/AGENTS.md": "", "/rest/AGENTS.md": "", "/r/__x__/AGENTS.md": "", "/r/_x/AGENTS.md": "", "/r/c#/AGENTS.md": "", "/r/*x*/AGENTS.md": "",
		"/r/`x`/AGENTS.md": "", "/r/<x>/AGENTS.md": "", "/r/[x](y)/AGENTS.md": "", "/r/a&amp;b/AGENTS.md": "", "/r/a\u3000b/AGENTS.md": "",
		"/r/a\nb/AGENTS.md": "", "/r/a\tb/AGENTS.md": "", "/r/rules.mdc": "",
	} {
		if got, ok := importPath("/r", file); ok != (want != "") || ok && got != want {
			t.Errorf("%q: %q, %v, want %q", file, got, ok, want)
		}
	}
}

// What a start is given changes with the repository's files, and only then.
func TestProjectInstructionsFollowTheFolder(t *testing.T) {
	state, repo := t.TempDir(), t.TempDir()
	write(t, filepath.Join(repo, ".git", "HEAD"), "")
	agents, dir := write(t, filepath.Join(repo, "AGENTS.md"), "rules"), filepath.Dir(write(t, filepath.Join(repo, "a", "AGENTS.md"), "more"))
	start := func() (stamps []os.FileInfo, files []string) {
		t.Helper()
		folders, err := project(t, state, dir, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, folder := range folders {
			st, err := os.Lstat(filepath.Join(folder, "CLAUDE.md"))
			if err != nil {
				t.Fatal(err)
			}
			stamps = append(stamps, st)
		}
		given, _ := handed(t, folders)
		for _, file := range given {
			rel, err := filepath.Rel(realDir(t, repo), file)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return stamps, files
	}
	before, files := start()
	if want := []string{"AGENTS.md", "a/AGENTS.md"}; !slices.Equal(files, want) {
		t.Fatalf("given %q, want %q", files, want)
	}
	write(t, agents, "other rules")
	again, _ := start()
	for i, st := range again {
		if !os.SameFile(before[i], st) {
			t.Errorf("file %d was written again for the same files", i)
		}
	}
	write(t, filepath.Join(repo, "CLAUDE.md"), "its own")
	write(t, filepath.Join(dir, "CLAUDE.md"), "its own")
	if _, files := start(); !slices.Equal(files, []string{"CLAUDE.md", "a/CLAUDE.md"}) {
		t.Errorf("after CLAUDE.md came: given %q", files)
	}
}

// importable: the scratch folder of a run can have a name that Markdown breaks, and then every file is a link.
func importable(dir, file string) bool {
	_, ok := importPath(dir, file)
	return ok
}

func realDir(t *testing.T, dir string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

// What cannot be prepared is said, and the start goes on with the rest: its rules are missing, not the conversation.
func TestProjectInstructionsThatCannotBeMade(t *testing.T) {
	dir, state := t.TempDir(), filepath.Join(t.TempDir(), "state")
	write(t, filepath.Join(dir, "AGENTS.md"), "rules")
	write(t, state, "a file where the folder goes")
	if flags, env, err := ProjectInstructions(state, dir, false); err == nil || flags != nil || env != nil {
		t.Fatalf("%q, %q, %v", flags, env, err)
	}
}

// Persona's record of what a conversation read is Claude Code's own report: its memory and Persona's file of imports are
// not instruction files, any other file is, an empty report says that none were read, and an answer without one says
// nothing.
func TestInstructionFilesAreWhatClaudeReports(t *testing.T) {
	state := realDir(t, t.TempDir())
	report := func(files ...[2]string) json.RawMessage {
		rows := []map[string]string{}
		for _, f := range files {
			rows = append(rows, map[string]string{"path": f[0], "type": f[1]})
		}
		raw, _ := json.Marshal(map[string]any{"memoryFiles": rows})
		return raw
	}
	linked := filepath.Join(state, "project-instructions", "0a", "0", "CLAUDE.md")
	outer := write(t, filepath.Join(state, "r", "AGENTS.md"), "rules")
	write(t, filepath.Join(filepath.Dir(linked), "x"), "")
	link(t, outer, linked)
	foreign := filepath.Join(state, "project-instructions", "0a", "CLAUDE.local.md") // not Persona's
	memory := [2]string{"/home/me/.claude/projects/p/memory/MEMORY.md", "AutoMem"}
	for _, tc := range []struct {
		raw  json.RawMessage
		want []string
	}{
		{report([2]string{linked, "Project"}, [2]string{filepath.Join(state, "project-instructions", "0a", "CLAUDE.md"), "Project"},
			[2]string{"/r/AGENTS.md", "Project"}, [2]string{"/home/me/.claude/CLAUDE.md", "User"}, [2]string{foreign, "Local"}, memory),
			[]string{outer, "/r/AGENTS.md", "/home/me/.claude/CLAUDE.md", foreign}},
		{report(memory), []string{}},
		{json.RawMessage(`{"totalTokens":5}`), nil},
		{json.RawMessage(`null`), nil},
	} {
		usage, _ := DecodeContextUsage(tc.raw)
		if got := usage.InstructionFiles(state); !slices.Equal(got, tc.want) || (got == nil) != (tc.want == nil) {
			t.Errorf("%s: %#v, want %#v", tc.raw, got, tc.want)
		}
	}
}
