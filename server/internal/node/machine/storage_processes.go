package machine

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const storageProcCmdTimeout = 5 * time.Second

type storageProcEntry struct {
	comm         string
	args         []string
	rawCmdline   string // unsplit raw command line for OSes whose ps joins argv with spaces (macOS)
	cmdlineKnown bool
}

type storageProcList struct {
	procs         []storageProcEntry
	cmdlinesKnown bool
}

type storageProcSnapshot struct {
	procs         []storageProcEntry
	known         bool
	cmdlinesKnown bool
	err           error
}

func readStorageProcs(ctx context.Context, deps storageDeps) storageProcSnapshot {
	if deps.runningProcs == nil {
		return storageProcSnapshot{err: errors.New("process enumeration unavailable")}
	}
	list, err := deps.runningProcs(ctx)
	if err != nil || list.procs == nil {
		return storageProcSnapshot{err: cmp.Or(err, errors.New("process enumeration unavailable"))}
	}
	return storageProcSnapshot{
		procs:         list.procs,
		known:         true,
		cmdlinesKnown: list.cmdlinesKnown,
	}
}

// readRunningProcsForOS enumerates running processes with full command lines where supported:
// Linux (/proc/<pid>/cmdline + comm), macOS (/bin/ps -axo args=), and Windows
// (PowerShell Win32_Process Name+CommandLine CSV, falling back to image-name-only tasklist).
// It returns an error whenever process enumeration is unavailable or unsupported so callers fail closed.
func readRunningProcsForOS(ctx context.Context, goos string, runCmd func(context.Context, string, ...string) ([]byte, error)) (storageProcList, error) {
	switch goos {
	case "linux":
		return readLinuxProcs("/proc")
	case "darwin":
		if runCmd == nil {
			return storageProcList{}, errors.New("ps command runner unavailable")
		}
		cmdCtx, cancel := context.WithTimeout(ctx, storageProcCmdTimeout)
		defer cancel()
		out, err := runCmd(cmdCtx, "/bin/ps", "-axo", "args=")
		if err != nil {
			return storageProcList{}, fmt.Errorf("ps: %w", err)
		}
		procs, parseErr := parsePSArgsLines(bytes.NewReader(out))
		if parseErr != nil {
			return storageProcList{}, fmt.Errorf("parse ps output: %w", parseErr)
		}
		if len(procs) == 0 {
			return storageProcList{}, errors.New("ps returned no processes")
		}
		return storageProcList{procs: procs, cmdlinesKnown: true}, nil
	case "windows":
		if runCmd == nil {
			return storageProcList{}, errors.New("windows process command runner unavailable")
		}
		cmdCtx, cancel := context.WithTimeout(ctx, storageProcCmdTimeout)
		out, psErr := runCmd(cmdCtx, "powershell", "-NoProfile", "-NonInteractive", "-Command",
			"Get-CimInstance Win32_Process | Select-Object Name,CommandLine | ConvertTo-Csv -NoTypeInformation")
		cancel()
		if psErr == nil {
			if procs, cmdlinesKnown := parseWindowsCIMCSV(out); len(procs) > 0 {
				return storageProcList{procs: procs, cmdlinesKnown: cmdlinesKnown}, nil
			}
		}
		tlCtx, tlCancel := context.WithTimeout(ctx, storageProcCmdTimeout)
		defer tlCancel()
		tlOut, tlErr := runCmd(tlCtx, "tasklist", "/FO", "CSV", "/NH")
		if tlErr != nil {
			if psErr != nil {
				return storageProcList{}, fmt.Errorf("powershell: %w; tasklist: %v", psErr, tlErr)
			}
			return storageProcList{}, fmt.Errorf("tasklist: %w", tlErr)
		}
		procs := parseTasklistCSV(tlOut)
		if len(procs) == 0 {
			return storageProcList{}, errors.New("tasklist returned no processes")
		}
		// tasklist only exposes image names (no command lines), so cmdlinesKnown stays false
		// and cmdline-dependent targets (npm/npx) fail closed.
		return storageProcList{procs: procs, cmdlinesKnown: false}, nil
	default:
		return storageProcList{}, fmt.Errorf("process enumeration unsupported on %s", goos)
	}
}

func readLinuxProcs(procRoot string) (storageProcList, error) {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return storageProcList{}, fmt.Errorf("read %s: %w", procRoot, err)
	}
	var out []storageProcEntry
	anyCmdline := false
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) == 0 || name[0] < '0' || name[0] > '9' {
			continue
		}
		pidDir := filepath.Join(procRoot, name)
		var entry storageProcEntry
		if b, err := os.ReadFile(filepath.Join(pidDir, "comm")); err == nil {
			entry.comm = strings.TrimSpace(string(b))
		}
		if b, err := os.ReadFile(filepath.Join(pidDir, "cmdline")); err == nil && len(b) > 0 {
			entry.args = parseLinuxCmdline(b)
			if len(entry.args) > 0 {
				entry.cmdlineKnown = true
				anyCmdline = true
			}
		}
		if entry.comm != "" || len(entry.args) > 0 {
			out = append(out, entry)
		}
	}
	if len(out) == 0 {
		return storageProcList{}, fmt.Errorf("no readable processes in %s", procRoot)
	}
	return storageProcList{procs: out, cmdlinesKnown: anyCmdline}, nil
}

func parseLinuxCmdline(raw []byte) []string {
	parts := bytes.Split(raw, []byte{0})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(string(p)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// parsePSArgsLines parses `ps -axo args=` output (macOS/BSD) into full command-line entries.
// It uses an unbounded bufio.Reader (no 64 KiB Scanner cap) and propagates read errors
// so callers never accept a truncated process list.
func parsePSArgsLines(r io.Reader) ([]storageProcEntry, error) {
	br := bufio.NewReader(r)
	var out []storageProcEntry
	for {
		line, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			args := splitStorageCmdline(trimmed, "\"'")
			if len(args) > 0 {
				out = append(out, storageProcEntry{
					comm:         storageCmdTokenExe(args[0]),
					args:         args,
					rawCmdline:   trimmed,
					cmdlineKnown: true,
				})
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	return out, nil
}

// splitStorageCmdline splits on whitespace outside the supplied quote characters.
func splitStorageCmdline(s, quotes string) []string {
	var args []string
	var cur strings.Builder
	var quote byte
	hasToken := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			hasToken = true
			continue
		}
		if strings.IndexByte(quotes, c) >= 0 {
			quote = c
			hasToken = true
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
			continue
		}
		cur.WriteByte(c)
		hasToken = true
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args
}

// collectActiveStorageLogFiles resolves log files currently held open by this node's logger,
// stdout/stderr redirects, or readable local process file descriptors under dirs.
func (s *Service) collectActiveStorageLogFiles(ctx context.Context, goos string, dirs []string) map[string]bool {
	active := map[string]bool{}
	addPath := func(p string) {
		p = strings.TrimSuffix(strings.TrimSpace(p), " (deleted)")
		if p == "" || !filepath.IsAbs(p) {
			return
		}
		resolved := filepath.Clean(p)
		if realPath, err := filepath.EvalSymlinks(resolved); err == nil {
			resolved = realPath
		}
		for _, d := range dirs {
			if _, ok := storageInsideRoot(d, resolved); ok {
				active[resolved] = true
				return
			}
		}
	}
	if s.logFile != nil {
		addPath(s.logFile())
	}
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		if f != nil {
			addPath(f.Name())
		}
	}
	if goos == "linux" {
		collectLinuxOpenFilesUnder(ctx, "/proc", dirs, addPath)
	}
	return active
}

func collectLinuxOpenFilesUnder(ctx context.Context, procRoot string, dirs []string, addPath func(string)) {
	if len(dirs) == 0 {
		return
	}
	scanFDDir := func(fdDir string) {
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			return
		}
		for _, fd := range fds {
			if ctx.Err() != nil {
				return
			}
			if target, err := os.Readlink(filepath.Join(fdDir, fd.Name())); err == nil {
				addPath(target)
			}
		}
	}
	scanFDDir(filepath.Join(procRoot, "self", "fd"))
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) == 0 || name[0] < '0' || name[0] > '9' {
			continue
		}
		scanFDDir(filepath.Join(procRoot, name, "fd"))
	}
}
