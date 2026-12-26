package machine

import (
	"path"
	"strings"
)

// storageToolchainInUse reports whether any toolchain executable in users is running.
// It inspects full process command lines (not just truncated comm names) so npm/npx
// launched via node are detected accurately without unrelated node servers blocking cleanup.
// When users is non-empty and process enumeration is unavailable (procs.known == false),
// or when npm/npx is checked without full command-line visibility (e.g. image-name-only
// fallback or a node process with an unreadable command line), it fails closed
// (inUse=true, unknown=true) so destructive cleanup never proceeds blindly.
func storageToolchainInUse(users []string, procs storageProcSnapshot) (inUse bool, unknown bool) {
	if len(users) == 0 {
		return false, false
	}
	if !procs.known {
		return true, true
	}
	for _, proc := range procs.procs {
		if storageProcMatchesAnyUser(proc, users) {
			return true, false
		}
	}
	if storageUsersNeedCmdline(users) {
		if !procs.cmdlinesKnown {
			return true, true
		}
		for _, proc := range procs.procs {
			if proc.cmdlineKnown || len(proc.args) > 0 {
				continue
			}
			commExe := storageCmdTokenExe(proc.comm)
			if storageExeMatchesTool(commExe, "node") || storageExeMatchesTool(commExe, "nodejs") {
				return true, true
			}
		}
	}
	return false, false
}

func storageUsersNeedCmdline(users []string) bool {
	for _, u := range users {
		lu := strings.ToLower(strings.TrimSpace(u))
		if lu == "npm" || lu == "npx" {
			return true
		}
	}
	return false
}

func storageProcMatchesAnyUser(proc storageProcEntry, users []string) bool {
	if len(proc.args) > 0 {
		exe, rest := unwrapStorageProcCmd(proc.args)
		for _, u := range users {
			if storageExeMatchesTool(exe, u) {
				return true
			}
			lu := strings.ToLower(u)
			if (lu == "npm" || lu == "npx") && (storageExeMatchesTool(exe, "node") || storageExeMatchesTool(exe, "nodejs")) {
				if storageNodeArgsInvokeNpmTool(rest, lu) {
					return true
				}
			}
			if lu == "pip" && storageExeMatchesTool(exe, "python") {
				if storagePythonArgsInvokePip(rest) {
					return true
				}
			}
		}
	}
	if proc.rawCmdline != "" {
		if storageRawCmdlineMatchesAnyUser(proc.rawCmdline, users) {
			return true
		}
	}
	if proc.comm != "" {
		commExe := storageCmdTokenExe(proc.comm)
		for _, u := range users {
			if storageExeMatchesTool(commExe, u) {
				return true
			}
		}
	}
	return false
}

// storageRawCmdlineMatchesAnyUser handles space-joined command lines (macOS `ps -axo args=`)
// where executable or script paths may contain unquoted spaces (e.g. `/Users/a/My Tools/bin/node`).
func storageRawCmdlineMatchesAnyUser(raw string, users []string) bool {
	pieces := strings.Fields(raw)
	if len(pieces) == 0 {
		return false
	}
	if storageCmdTokenExe(pieces[0]) == "env" {
		i := 1
		for i < len(pieces) {
			tok := strings.Trim(pieces[i], `"'`)
			if tok == "--" {
				i++
				break
			}
			if tok == "-u" || tok == "--unset" || tok == "-C" || tok == "--chdir" {
				i += 2
				continue
			}
			if strings.HasPrefix(tok, "-") {
				i++
				continue
			}
			if strings.Contains(tok, "=") && !strings.ContainsAny(tok, `/\`) {
				i++
				continue
			}
			break
		}
		if i >= len(pieces) {
			return false
		}
		pieces = pieces[i:]
	}

	type exeCandidate struct {
		exe  string
		rest []string
	}
	var cands []exeCandidate
	firstClean := strings.Trim(pieces[0], `"'`)
	if exe := storageCmdTokenExe(firstClean); exe != "" {
		cands = append(cands, exeCandidate{exe: exe, rest: pieces[1:]})
	}
	// If the command starts with a path (e.g. `/Users/a/My Tools/bin/node ...`), also consider
	// space-separated continuations of that first path up to the next `-` flag or `/`-rooted arg.
	if strings.HasPrefix(firstClean, "/") || strings.HasPrefix(firstClean, "~") {
		for k := 1; k < len(pieces); k++ {
			tok := strings.Trim(pieces[k], `"'`)
			if tok == "" || strings.HasPrefix(tok, "/") || strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "~") {
				break
			}
			if strings.Contains(tok, "/") {
				if exe := storageCmdTokenExe(tok); exe != "" {
					cands = append(cands, exeCandidate{exe: exe, rest: pieces[k+1:]})
				}
			}
		}
	}

	for _, c := range cands {
		for _, u := range users {
			if storageExeMatchesTool(c.exe, u) {
				return true
			}
			lu := strings.ToLower(u)
			if (lu == "npm" || lu == "npx") && (storageExeMatchesTool(c.exe, "node") || storageExeMatchesTool(c.exe, "nodejs")) {
				if storageRawNodeRestInvokesNpmTool(c.rest, lu) {
					return true
				}
			}
			if lu == "pip" && storageExeMatchesTool(c.exe, "python") {
				if storagePythonArgsInvokePip(c.rest) {
					return true
				}
			}
		}
	}
	return false
}

func storageRawNodeRestInvokesNpmTool(rest []string, tool string) bool {
	for i := 0; i < len(rest); i++ {
		tok := strings.Trim(rest[i], `"'`)
		if tok == "" {
			continue
		}
		if tok == "-e" || tok == "--eval" || tok == "-p" || tok == "--print" {
			return false
		}
		if tok == "--" {
			continue
		}
		if strings.HasPrefix(tok, "-") {
			if !strings.Contains(tok, "=") && storageNodeFlagTakesArg(tok) {
				i++
			}
			continue
		}
		norm := strings.ToLower(strings.ReplaceAll(tok, "\\", "/"))
		base := path.Base(norm)
		switch tool {
		case "npm":
			if base == "npm.js" || base == "npm-cli.js" || base == "npm-cli.cjs" || base == "npm-cli.mjs" ||
				strings.Contains(norm, "/node_modules/npm/bin/npm") ||
				(strings.Contains(norm, "/") && base == "npm") {
				return true
			}
		case "npx":
			if base == "npx.js" || base == "npx-cli.js" || base == "npx-cli.cjs" || base == "npx-cli.mjs" ||
				strings.Contains(norm, "/node_modules/npm/bin/npx") ||
				(strings.Contains(norm, "/") && base == "npx") {
				return true
			}
		}
	}
	return false
}

func unwrapStorageProcCmd(args []string) (string, []string) {
	if len(args) == 0 {
		return "", nil
	}
	// Handle processes that overwrite argv[0] via process.title (e.g. "npm install").
	if len(args) == 1 && !strings.ContainsAny(args[0], `/\`) {
		if fields := strings.Fields(args[0]); len(fields) > 0 {
			args = fields
		}
	}
	i := 0
	exe := storageCmdTokenExe(args[0])
	if exe == "env" {
		i = 1
		for i < len(args) {
			tok := args[i]
			if tok == "--" {
				i++
				break
			}
			if tok == "-u" || tok == "--unset" || tok == "-C" || tok == "--chdir" {
				i += 2
				continue
			}
			if strings.HasPrefix(tok, "-") {
				i++
				continue
			}
			if strings.Contains(tok, "=") && !strings.ContainsAny(tok, `/\`) {
				i++
				continue
			}
			break
		}
		if i < len(args) {
			return storageCmdTokenExe(args[i]), args[i+1:]
		}
		return "", nil
	}
	return exe, args[1:]
}

func storageCmdTokenExe(tok string) string {
	tok = strings.Trim(strings.TrimSpace(tok), `"'`)
	if tok == "" {
		return ""
	}
	// If there is no path separator, a space-separated token (e.g. comm/process.title "npm install")
	// starts with the executable name.
	if !strings.ContainsAny(tok, `/\`) {
		if fields := strings.Fields(tok); len(fields) > 0 {
			tok = fields[0]
		}
	}
	tok = strings.TrimPrefix(tok, "-")
	norm := strings.ReplaceAll(tok, "\\", "/")
	base := path.Base(norm)
	base = strings.TrimPrefix(base, "-")
	base = strings.ToLower(strings.TrimSpace(base))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	base = strings.TrimSuffix(base, ".bat")
	if base == "." || base == "/" {
		return ""
	}
	return base
}

func storageExeMatchesTool(exe, tool string) bool {
	exe = strings.ToLower(strings.TrimSpace(exe))
	tool = strings.ToLower(strings.TrimSpace(tool))
	if exe == "" || tool == "" {
		return false
	}
	rest, ok := strings.CutPrefix(exe, tool)
	return ok && strings.Trim(rest, "0123456789.") == ""
}

func storageNodeFlagTakesArg(flag string) bool {
	switch flag {
	case "-r", "--require", "--import", "--loader", "--experimental-loader",
		"-C", "--conditions", "--env-file", "--env-file-if-exists",
		"--diagnostic-dir", "--redirect-warnings", "--title",
		"--cpu-prof-dir", "--cpu-prof-name", "--heap-prof-dir", "--heap-prof-name",
		"--inspect-port", "--heapsnapshot-signal", "--input-type",
		"--test-name-pattern", "--test-reporter", "--test-reporter-destination",
		"--watch-path":
		return true
	default:
		return false
	}
}

func storageNodeArgsInvokeNpmTool(args []string, tool string) bool {
	var script string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "" {
			continue
		}
		if tok == "--" {
			if i+1 < len(args) {
				script = args[i+1]
			}
			break
		}
		if tok == "-e" || tok == "--eval" || tok == "-p" || tok == "--print" {
			return false
		}
		if strings.HasPrefix(tok, "-") {
			if !strings.Contains(tok, "=") && storageNodeFlagTakesArg(tok) {
				i++
			}
			continue
		}
		script = tok
		break
	}
	if script == "" {
		return false
	}
	norm := strings.ToLower(strings.ReplaceAll(script, "\\", "/"))
	base := path.Base(norm)
	switch tool {
	case "npm":
		return base == "npm" || base == "npm.js" || base == "npm-cli.js" || base == "npm-cli.cjs" || base == "npm-cli.mjs" ||
			strings.Contains(norm, "/node_modules/npm/bin/npm")
	case "npx":
		return base == "npx" || base == "npx.js" || base == "npx-cli.js" || base == "npx-cli.cjs" || base == "npx-cli.mjs" ||
			strings.Contains(norm, "/node_modules/npm/bin/npx")
	default:
		return false
	}
}

func storagePythonArgsInvokePip(args []string) bool {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "-m" && i+1 < len(args) {
			return storageExeMatchesTool(args[i+1], "pip")
		}
		if tok == "-c" {
			return false
		}
		if strings.HasPrefix(tok, "-") {
			continue
		}
		return storageExeMatchesTool(storageCmdTokenExe(tok), "pip")
	}
	return false
}
