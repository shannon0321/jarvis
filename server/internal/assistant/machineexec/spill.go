package machineexec

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	// DefaultSpillThreshold is the combined stdout+stderr byte threshold above which
	// machine_exec spills complete output to a 0600 temp file and returns a head+tail preview.
	DefaultSpillThreshold = 10 << 10 // 10 KiB

	stdoutPreviewRunes = 1500
	stderrPreviewRunes = 800
	spillMaxAge        = 24 * time.Hour
)

func (x *Domain) formatOutcome(name string, r proto.MachineExecResult) (string, error) {
	threshold := x.d.SpillThreshold
	if threshold == 0 {
		threshold = DefaultSpillThreshold
	}
	if threshold < 0 || len(r.Stdout)+len(r.Stderr) <= threshold {
		return outcome(name, r)
	}
	return spilledOutcome(name, r, x.d.SpillDir, x.d.Now())
}

func spilledOutcome(name string, r proto.MachineExecResult, dir string, now time.Time) (string, error) {
	path, writeErr := writeSpillFile(dir, r, now)
	resp := struct {
		Machine         string `json:"machine"`
		ExitCode        int    `json:"exit_code"`
		TimedOut        bool   `json:"timed_out,omitempty"`
		DurationMS      int64  `json:"duration_ms"`
		Stdout          string `json:"stdout"`
		Stderr          string `json:"stderr,omitempty"`
		StdoutOmitted   int64  `json:"stdout_omitted_bytes,omitempty"`
		StderrOmitted   int64  `json:"stderr_omitted_bytes,omitempty"`
		OutputTruncated bool   `json:"output_truncated"`
		OutputFile      string `json:"output_file,omitempty"`
		OutputFileError string `json:"output_file_error,omitempty"`
		StdoutBytes     int    `json:"stdout_bytes,omitempty"`
		StdoutLines     int    `json:"stdout_lines,omitempty"`
		StderrBytes     int    `json:"stderr_bytes,omitempty"`
		StderrLines     int    `json:"stderr_lines,omitempty"`
	}{
		Machine:         name,
		ExitCode:        r.ExitCode,
		TimedOut:        r.TimedOut,
		DurationMS:      r.DurationMS,
		Stdout:          clipHeadTailRunes(r.Stdout, stdoutPreviewRunes),
		Stderr:          clipHeadTailRunes(r.Stderr, stderrPreviewRunes),
		StdoutOmitted:   r.StdoutOmitted,
		StderrOmitted:   r.StderrOmitted,
		OutputTruncated: true,
		OutputFile:      path,
		StdoutBytes:     len(r.Stdout),
		StdoutLines:     countLines(r.Stdout),
		StderrBytes:     len(r.Stderr),
		StderrLines:     countLines(r.Stderr),
	}
	if writeErr != nil {
		resp.OutputFileError = writeErr.Error()
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(resp)
	return strings.TrimSuffix(b.String(), "\n"), err
}

func defaultSpillDir() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("persona-machine-exec-%d", os.Getuid()))
}

// writeSpillFile atomically persists complete stdout/stderr to a 0600 file inside a 0700 directory.
func writeSpillFile(dir string, r proto.MachineExecResult, now time.Time) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = defaultSpillDir()
	}
	if err := ensurePrivateDir(dir); err != nil {
		return "", err
	}
	payload := formatSpillPayload(r)
	tmp, err := os.CreateTemp(dir, ".exec-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp output file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod output file: %w", err)
	}
	if _, err := tmp.WriteString(payload); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write output file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("sync output file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close output file: %w", err)
	}
	var randBytes [6]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		return "", fmt.Errorf("generate output filename: %w", err)
	}
	finalPath := filepath.Join(dir, fmt.Sprintf("exec-%d-%s.log", now.UTC().UnixMilli(), hex.EncodeToString(randBytes[:])))
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", fmt.Errorf("publish output file: %w", err)
	}
	cleanup = false
	pruneOldSpillFiles(dir, now)
	abs, err := filepath.Abs(finalPath)
	if err != nil {
		return finalPath, nil
	}
	return abs, nil
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("stat output dir: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("output dir must be a real directory, not a symlink")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("chmod output dir: %w", err)
	}
	return nil
}

func formatSpillPayload(r proto.MachineExecResult) string {
	if r.Stderr == "" {
		return r.Stdout
	}
	var b strings.Builder
	if r.Stdout != "" {
		fmt.Fprintf(&b, "=== stdout (%d bytes, %d lines) ===\n", len(r.Stdout), countLines(r.Stdout))
		b.WriteString(r.Stdout)
		if !strings.HasSuffix(r.Stdout, "\n") {
			b.WriteByte('\n')
		}
	}
	fmt.Fprintf(&b, "=== stderr (%d bytes, %d lines) ===\n", len(r.Stderr), countLines(r.Stderr))
	b.WriteString(r.Stderr)
	return b.String()
}

func pruneOldSpillFiles(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := now.Add(-spillMaxAge)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "exec-") || !strings.HasSuffix(name, ".log") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

// clipHeadTailRunes preserves the beginning and end of s on UTF-8 rune boundaries
// with a clear omission marker in the middle when s exceeds maxRunes.
func clipHeadTailRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	total := utf8.RuneCountInString(s)
	if total <= maxRunes {
		return s
	}
	runes := []rune(s)
	head := maxRunes * 60 / 100
	tail := maxRunes - head
	if head == 0 {
		head, tail = 1, maxRunes-1
	}
	omitted := total - head - tail
	if omitted <= 0 {
		return s
	}
	return string(runes[:head]) + fmt.Sprintf("\n… [omitted %d chars] …\n", omitted) + string(runes[total-tail:])
}
