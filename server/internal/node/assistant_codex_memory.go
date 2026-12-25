package node

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// memoryReaders are the commands readsOnlyMemory lets through, with the flags that would make one write or run
// something (sed -i / w, rg --pre…): refused.
var memoryReaders = map[string][]string{"cat": nil, "head": nil, "tail": {"-f", "--follow", "-F"}, "ls": nil, "wc": nil, "nl": nil,
	"grep": nil, "rg": {"--pre", "--pre-glob"}, "sed": {"-i", "--in-place"}}

// patternFlags give the readers that search their pattern, or make them do without one: every operand is then a path.
var patternFlags = map[string][]string{"grep": {"-e", "-f", "--regexp", "--file"},
	"rg": {"-e", "-f", "--regexp", "--file", "--files", "--type-list"}, "sed": {"-e", "-f", "--expression", "--file"}}

// readsOnlyMemory: a command that only reads, and only the memory directory (cat / head / rg … on paths in it, a
// timeout in front, output to /dev/null at most). Every operand is a path and has to be in it, but for a search's
// pattern and a flag's number, and not even those when the shell could make a file of cwd of them.
func readsOnlyMemory(command, cwd, dir string) bool {
	if dir == "" {
		return false
	}
	segs, ok := shellcmd.Split(command)
	if !ok || len(segs) == 0 {
		return false
	}
	touched := false
	for _, sg := range segs {
		w := sg.Words
		if len(w) > 2 && w[0] == "timeout" && timeoutArg.MatchString(w[1]) {
			w = w[2:]
		}
		if len(w) == 0 || sg.Subst || !safeRedirect(sg.Redirect) || strings.Contains(sg.Redirect, "/tmp/") {
			return false
		}
		bad, known := memoryReaders[w[0]]
		if !known {
			return false
		}
		giving, searches := patternFlags[w[0]]
		pattern := searches && !slices.ContainsFunc(w[1:], func(a string) bool {
			return slices.ContainsFunc(giving, func(flag string) bool { return strings.HasPrefix(a, flag) })
		})
		for i, a := range w[1:] {
			for _, b := range bad {
				if a == b || strings.HasPrefix(a, b+"=") || (b == "-i" && strings.HasPrefix(a, "-i")) {
					return false
				}
			}
			if w[0] == "sed" && !strings.HasPrefix(a, "-") && strings.ContainsAny(a, "wWeE") && !strings.Contains(a, "/") {
				return false // a sed script that writes (w file) or runs (e) something
			}
			if strings.HasPrefix(a, "-") {
				if strings.Contains(a, "/") {
					return false // --file=/etc/passwd
				}
				continue
			}
			if !strings.Contains(a, "/") && !namesFile(a, cwd) {
				if _, err := strconv.Atoi(a); err == nil && strings.HasPrefix(w[i], "-") {
					continue // head -n 100
				}
				if pattern {
					pattern = false
					continue
				}
			}
			if !allUnder([]string{a}, cwd, dir) && realPath(filepath.Clean(a)) != realPath(dir) {
				return false
			}
			touched = true
		}
	}
	return touched
}

// namesFile: the shell could read word, which has no slash, as the name of something in cwd.
func namesFile(word, cwd string) bool {
	if strings.Contains(word, "{") {
		return true
	}
	found, err := fs.Glob(os.DirFS(cwd), word)
	return err != nil || len(found) > 0
}

// allUnder: there are paths, and each (relative ones from cwd) is inside dir.
func allUnder(paths []string, cwd, dir string) bool {
	if dir == "" || len(paths) == 0 {
		return false
	}
	dir = realPath(dir)
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		rel, err := filepath.Rel(dir, realPath(filepath.Clean(p)))
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") || rel == "." {
			return false
		}
	}
	return true
}

func realPath(p string) string { return pathutil.Real(p) }
