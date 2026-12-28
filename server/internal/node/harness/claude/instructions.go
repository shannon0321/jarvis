package claude

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
)

// Claude Code finds the instruction files of the folder it works in by itself only with the project setting source. A
// launcher can leave that source out (--setting-sources user), and it is also what switches on a repository's
// settings, hooks, skills and MCP servers. So Persona names the files itself: a start reads them on every launcher, and
// the repository's programs stay as the launcher has them.

// DirectoryInstructions are the flags and the environment that make a start read the CLAUDE.md of each dir and what it
// imports, whatever its setting sources; none for no dir. A dir goes resolved, as Claude Code names its own working
// directory: it reads a path once, so a start that finds the files both ways has them once. Not --append-system-prompt: a
// resumed conversation keeps the text it was first given. And not for a terminal, where Claude Code asks the person about
// each folder from outside the repository, at every start (2.1.358).
func DirectoryInstructions(dirs ...string) (flags, env []string) {
	for _, dir := range dirs {
		flags = append(flags, "--add-dir", pathutil.Real(dir))
		env = []string{"CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD=1"}
	}
	return flags, env
}

// projectInstructions is the folder of the node's directory with the ones that ProjectInstructions makes, each under the
// key of the path it is for, and unusedFor how long one stays after the last start that took it: a worktree leaves its
// own behind.
const (
	projectInstructions = "project-instructions"
	unusedFor           = 30 * 24 * time.Hour
)

// ProjectInstructions are the flags and the environment that make a start in dir, a folder of the owner's, read the
// instruction files of its repository, the outermost first; none when it has none, or without a state. They add folders
// of Persona's own below state, never the repository's: Claude Code reads no AGENTS.md in an added folder, and may take
// plugins from its settings. It may also write in one, which these flags deny. excludes is ExcludesInstructions of the
// start. The error says what it goes without.
func ProjectInstructions(state, dir string, excludes bool) (flags, env []string, err error) {
	if state == "" {
		return nil, nil, nil
	}
	state = filepath.Join(pathutil.Real(state), projectInstructions)
	folders, err := instructionFolders(state, pathutil.Real(dir), excludes)
	forgetUnused(state)
	if flags, env = DirectoryInstructions(folders...); flags != nil {
		rule := filepath.ToSlash(state)
		if rule[0] != '/' {
			rule = "/" + rule // a Windows drive path
		}
		flags = append(flags, "--disallowedTools", "Edit(/"+rule+"/**)")
	}
	return flags, env, err
}

// ExcludesInstructions says that a start in cwd leaves instruction files out (claudeMdExcludes), by the settings in the
// user's configuration folder, config or else the default one, or by the folder's own.
func ExcludesInstructions(config, cwd string) bool {
	home, _ := os.UserHomeDir()
	config = cmp.Or(config, os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude"))
	return slices.ContainsFunc([]string{filepath.Join(config, "settings.json"), filepath.Join(cwd, ".claude", "settings.json"),
		filepath.Join(cwd, ".claude", "settings.local.json")}, func(file string) bool {
		settings, err := harness.ReadSettings(file)
		excludes, _ := settings["claudeMdExcludes"].([]any)
		return err == nil && len(excludes) > 0
	})
}

// instructionFolders are the folders below state whose CLAUDE.md files give the instruction files of dir's repository.
// The last one's imports them, so that each has its own path, to the model and to claudeMdExcludes. A file Claude Code
// does not import (importPath) has a folder to itself, a link that no setting names: with excludes it is left out. So is
// a link out of the repository, which would give the model whatever of the owner's it points to.
func instructionFolders(state, dir string, excludes bool) (folders []string, err error) {
	var imports string
	project := projectFolders(dir)
	for _, folder := range project {
		for _, file := range instructionFiles(project[0], folder) {
			if !pathutil.Within(project[0], file) {
				err = errors.Join(err, fmt.Errorf("%s has a link out of the repository, left out: %s", folder, file))
			} else if path, ok := importPath(dir, file); ok {
				imports += "@" + path + "\n"
			} else if excludes {
				err = errors.Join(err, fmt.Errorf("%s is left out: claudeMdExcludes may name it", file))
			} else if linked, e := linkInstructions(state, file); e != nil {
				err = errors.Join(err, e)
			} else {
				folders = append(folders, linked)
			}
		}
	}
	if imports == "" {
		return folders, err
	}
	own, e := importInstructions(state, dir, imports)
	if e != nil {
		return folders, errors.Join(err, e)
	}
	return append(folders, own), err
}

// instructionFolder makes the folder below state that path has, and marks it used.
func instructionFolder(state, path string) (string, error) {
	sum, now := sha256.Sum256([]byte(path)), time.Now()
	folder := filepath.Join(state, hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	return folder, os.Chtimes(folder, now, now)
}

func forgetUnused(state string) {
	folders, _ := os.ReadDir(state)
	for _, folder := range folders {
		if st, err := folder.Info(); err == nil && time.Since(st.ModTime()) > unusedFor {
			_ = os.RemoveAll(filepath.Join(state, folder.Name()))
		}
	}
}

// importInstructions makes the folder of dir whose CLAUDE.md is imports.
func importInstructions(state, dir, imports string) (string, error) {
	folder, err := instructionFolder(state, dir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(folder, "CLAUDE.md")
	if old, err := os.ReadFile(path); err == nil && string(old) == imports {
		return folder, nil
	}
	return folder, managerconf.WriteFileAtomic(path, []byte(imports), 0o600)
}

// linkInstructions makes the folder of file whose CLAUDE.md is a link to it. It ends in the path of file's own folder,
// which tells the model where the text is from.
func linkInstructions(state, file string) (string, error) {
	folder, err := instructionFolder(state, file)
	if err != nil {
		return "", err
	}
	folder = filepath.Join(folder, strings.TrimPrefix(filepath.Dir(file), filepath.VolumeName(file)))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	if err := os.Symlink(file, filepath.Join(folder, "CLAUDE.md")); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	return folder, nil
}

// projectFolders are the folders of dir's repository from its root down to dir; dir alone outside one.
func projectFolders(dir string) []string {
	var folders []string
	for at := dir; ; at = filepath.Dir(at) {
		folders = append(folders, at)
		if _, err := os.Lstat(filepath.Join(at, ".git")); err == nil {
			slices.Reverse(folders)
			return folders
		}
		if filepath.Dir(at) == at {
			return []string{dir}
		}
	}
}

// agentsImport is a CLAUDE.md's import of the AGENTS.md beside or above it, the usual way to have one text for both.
var agentsImport = lazyre.New(`(?m)(^|\s)@(\.\.?/)?AGENTS\.md(\s|$)`)

// instructionFiles are folder's, resolved, in Claude Code's order: its CLAUDE.md files, else its AGENTS.md ones, its rules
// for every file, and the notes the owner keeps beside them. An AGENTS.md that a CLAUDE.md imports is one of them: Claude
// Code does not follow an import from above the folder it works in, and reads the file once where it does. One that a link
// takes out of root, the repository, is among them, for the caller to leave out.
func instructionFiles(root, folder string) []string {
	present := func(names ...string) (files []string) {
		for _, name := range names {
			path := filepath.Join(folder, name)
			if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
				files = append(files, pathutil.Real(path))
			}
		}
		return files
	}
	files := present("CLAUDE.md", ".claude/CLAUDE.md")
	if len(files) == 0 || slices.ContainsFunc(files, func(file string) bool { return agentsImport.MatchString(head(file)) }) {
		files = append(files, present("AGENTS.md", ".claude/AGENTS.md")...)
	}
	files = append(files, ruleFiles(root, filepath.Join(folder, ".claude", "rules"), map[string]bool{})...)
	return append(files, present("CLAUDE.local.md")...)
}

// ruleFiles are the rules at path, a file or a folder, that hold for every file (scopedRule). Links are followed, not out
// of root.
func ruleFiles(root, path string, seen map[string]bool) (files []string) {
	path = pathutil.Real(path)
	st, err := os.Stat(path)
	if err != nil || seen[path] {
		return nil
	}
	seen[path] = true
	if !pathutil.Within(root, path) {
		return []string{path}
	}
	if st.IsDir() {
		entries, _ := os.ReadDir(path)
		for _, entry := range entries {
			files = append(files, ruleFiles(root, filepath.Join(path, entry.Name()), seen)...)
		}
		return files
	}
	if !st.Mode().IsRegular() || filepath.Ext(path) != ".md" || scopedRule(head(path)) {
		return nil
	}
	return []string{path}
}

// scopedRule says that a rule is for some files only, by the paths of its header: Claude Code gives it with those.
func scopedRule(text string) bool {
	header, _, ok := strings.Cut(strings.TrimPrefix(text, "\ufeff"), "\n---")
	if !ok || !strings.HasPrefix(header, "---") {
		return false
	}
	var rule struct{ Paths yaml.Node }                // as it stands: an alias can stand for a long text many times over
	if yaml.Unmarshal([]byte(header), &rule) != nil { // Claude Code is not as strict
		return strings.Contains(header, "\npaths:")
	}
	paths := []*yaml.Node{&rule.Paths}
	if rule.Paths.Kind == yaml.SequenceNode {
		paths = rule.Paths.Content
	}
	return !rule.Paths.IsZero() && rule.Paths.Tag != "!!null" && slices.ContainsFunc(paths, func(path *yaml.Node) bool {
		return path.Kind != yaml.ScalarNode || strings.Trim(path.Value, "*/ ") != ""
	})
}

// head is the start of a file, which can be as long as a repository likes.
func head(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	text, _ := io.ReadAll(io.LimitReader(f, 64<<10))
	return string(text)
}

var emphasis = lazyre.New(`[^\pL\pN]_|_[^\pL\pN]`)

// importPath is file as Claude Code's @ import names it, when a start in dir takes it: it imports only from inside dir,
// only a path that Markdown leaves whole, and not every kind of file (an AGENTS.md can be a link to a rule of another tool).
func importPath(dir, file string) (string, bool) {
	path := filepath.ToSlash(file)
	cut := strings.IndexFunc(path, func(r rune) bool {
		return strings.ContainsRune("\\#*`<>[]!&", r) || r != ' ' && unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0
	whole := filepath.Ext(path) == ".md" && !cut && !emphasis.MatchString(path)
	return strings.ReplaceAll(path, " ", `\ `), whole && pathutil.Within(dir, file)
}
