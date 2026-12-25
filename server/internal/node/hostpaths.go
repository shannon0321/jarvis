package node

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Host lookups the native drivers share: the user's home, where Node.js installers put node, directory checks and the
// reader of a child's log.

func userHome() string {
	h, _ := os.UserHomeDir()
	return h
}

// commonNodePaths are where Node.js installers put node, newest nvm version first.
func commonNodePaths() []string {
	home := userHome()
	var out []string
	for _, dir := range agentSystemDirs { // Homebrew, /usr/local
		out = append(out, filepath.Join(dir, "node"))
	}
	out = append(out, filepath.Join(distroNodeDir, "node"), filepath.Join(home, ".volta", "bin", "node"),
		filepath.Join(home, ".local", "bin", "node"))
	nvm, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "node"))
	sort.Sort(sort.Reverse(sort.StringSlice(nvm)))
	return append(out, nvm...)
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// logLines hands each line of r to f (long lines cut), until r ends. A line longer than the buffer is cut too and
// its rest dropped, and the lines after it still come: nothing else reads r, and a program whose log nobody reads
// is stuck on its next write once the pipe is full (#3959).
func logLines(r io.Reader, f func(string)) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		b, err := br.ReadSlice('\n')
		line := strings.TrimRight(string(b), "\r\n") // copied: the next read reuses b
		long := errors.Is(err, bufio.ErrBufferFull)
		for errors.Is(err, bufio.ErrBufferFull) {
			_, err = br.ReadSlice('\n')
		}
		if len(b) > 0 {
			if long || len(line) > 2000 {
				line = line[:min(len(line), 2000)] + "…"
			}
			f(line)
		}
		if err != nil {
			return
		}
	}
}
