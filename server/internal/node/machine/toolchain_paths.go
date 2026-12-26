package machine

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

func buildToolchainSearchDirs(deps toolchainDeps) (dirs []string, managers []string) {
	seen := map[string]bool{}
	addDir := func(d string, mustExist bool) {
		d = strings.TrimSpace(d)
		if d == "" || !filepath.IsAbs(d) {
			return
		}
		d = filepath.Clean(d)
		if seen[d] {
			return
		}
		if mustExist {
			st, err := deps.stat(d)
			if err != nil || !st.IsDir() {
				return
			}
		}
		seen[d] = true
		dirs = append(dirs, d)
	}

	for _, d := range filepath.SplitList(deps.getenv("PATH")) {
		addDir(d, false)
	}

	home := deps.home
	if home != "" {
		// Common user-local and language tool directories.
		for _, d := range []string{
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "bin"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".local", "share", "pnpm"),
		} {
			addDir(d, true)
		}

		// NVM (active NVM_BIN or newest installed node version).
		nvmFound := false
		if nvmBin := strings.TrimSpace(deps.getenv("NVM_BIN")); nvmBin != "" {
			addDir(nvmBin, true)
			nvmFound = true
		}
		nvmDir := strings.TrimSpace(deps.getenv("NVM_DIR"))
		if nvmDir == "" {
			nvmDir = filepath.Join(home, ".nvm")
		}
		if newest := newestSubdirBin(deps, filepath.Join(nvmDir, "versions", "node"), ""); newest != "" {
			addDir(newest, true)
			nvmFound = true
		}
		if nvmFound {
			managers = appendUnique(managers, "nvm")
		}

		// Custom Go installations under ~/.local/go*/bin or ~/sdk/go*/bin.
		if customGo := newestSubdirBin(deps, filepath.Join(home, ".local"), "go"); customGo != "" {
			addDir(customGo, true)
		}
		if sdkGo := newestSubdirBin(deps, filepath.Join(home, "sdk"), "go"); sdkGo != "" {
			addDir(sdkGo, true)
		}

		// Volta
		voltaBin := filepath.Join(home, ".volta", "bin")
		if toolchainDirExists(deps, voltaBin) {
			addDir(voltaBin, true)
			managers = appendUnique(managers, "volta")
		}

		// fnm
		fnmBin := filepath.Join(home, ".fnm", "current", "bin")
		if toolchainDirExists(deps, fnmBin) {
			addDir(fnmBin, true)
			managers = appendUnique(managers, "fnm")
		}

		// mise
		miseDir := strings.TrimSpace(deps.getenv("MISE_DATA_DIR"))
		if miseDir == "" {
			if xdg := strings.TrimSpace(deps.getenv("XDG_DATA_HOME")); xdg != "" {
				miseDir = filepath.Join(xdg, "mise")
			} else {
				miseDir = filepath.Join(home, ".local", "share", "mise")
			}
		}
		if miseShims := filepath.Join(miseDir, "shims"); toolchainDirExists(deps, miseShims) {
			addDir(miseShims, true)
			managers = appendUnique(managers, "mise")
		}

		// asdf
		asdfDir := strings.TrimSpace(deps.getenv("ASDF_DATA_DIR"))
		if asdfDir == "" {
			asdfDir = filepath.Join(home, ".asdf")
		}
		if asdfShims := filepath.Join(asdfDir, "shims"); toolchainDirExists(deps, asdfShims) {
			addDir(asdfShims, true)
			managers = appendUnique(managers, "asdf")
		}

		// pyenv
		pyenvDir := strings.TrimSpace(deps.getenv("PYENV_ROOT"))
		if pyenvDir == "" {
			pyenvDir = filepath.Join(home, ".pyenv")
		}
		if pyenvShims := filepath.Join(pyenvDir, "shims"); toolchainDirExists(deps, pyenvShims) {
			addDir(pyenvShims, true)
			managers = appendUnique(managers, "pyenv")
		}
	}

	if deps.goos != "windows" {
		if toolchainDirExists(deps, "/opt/homebrew/bin") {
			managers = appendUnique(managers, "homebrew")
		}
		for _, d := range []string{
			"/opt/homebrew/bin",
			"/opt/homebrew/opt/libpq/bin",
			"/usr/local/opt/libpq/bin",
			"/usr/local/go/bin",
			"/usr/local/bin",
			"/usr/bin",
			"/bin",
		} {
			addDir(d, true)
		}
		if pgBin := newestSubdirBin(deps, "/usr/lib/postgresql", ""); pgBin != "" {
			addDir(pgBin, true)
		}
	}

	return dirs, managers
}

func toolchainDirExists(deps toolchainDeps, p string) bool {
	st, err := deps.stat(p)
	return err == nil && st.IsDir()
}

func newestSubdirBin(deps toolchainDeps, parent, prefix string) string {
	entries, err := deps.readDir(parent)
	if err != nil || len(entries) == 0 {
		return ""
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Slice(names, func(i, j int) bool {
		return compareVersionNames(strings.TrimPrefix(names[i], prefix), strings.TrimPrefix(names[j], prefix)) > 0
	})
	for _, name := range names {
		cand := filepath.Join(parent, name, "bin")
		if toolchainDirExists(deps, cand) {
			return cand
		}
	}
	return ""
}

func compareVersionNames(a, b string) int {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	n := max(len(pa), len(pb))
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va != vb {
			if va > vb {
				return 1
			}
			return -1
		}
	}
	return strings.Compare(a, b)
}

func buildProbeEnv(deps toolchainDeps, searchDirs []string) []string {
	env := []string{
		"PATH=" + strings.Join(searchDirs, string(os.PathListSeparator)),
	}
	if deps.home != "" {
		env = append(env, "HOME="+deps.home)
	}
	for _, k := range []string{"USER", "LOGNAME", "TMPDIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_RUNTIME_DIR", "GH_CONFIG_DIR", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "SYSTEMROOT", "USERPROFILE", "APPDATA", "LOCALAPPDATA"} {
		if v := deps.getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func lookupInDirs(name string, dirs []string) string {
	if name == "" {
		return ""
	}
	if filepath.IsAbs(name) {
		if toolchainIsExecutable(name) {
			return name
		}
		return ""
	}
	exts := []string{""}
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, name+ext)
			if toolchainIsExecutable(cand) {
				return cand
			}
		}
	}
	return ""
}

func toolchainIsExecutable(p string) bool {
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return st.Mode().Perm()&0o111 != 0
}
