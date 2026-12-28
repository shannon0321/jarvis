package assistantrt

import (
	"bufio"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/redact"
)

type StartupOutcome uint8

const (
	Started StartupOutcome = iota
	StillStarting
	ExitedBeforeStart
)

// AwaitStartup gives a child that printed output credit for starting even if it already exited.
func AwaitStartup(ready, exited <-chan struct{}, timeout time.Duration) StartupOutcome {
	if ready == nil {
		return Started
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ready:
		return Started
	case <-timer.C:
		return StillStarting
	case <-exited:
	}
	select {
	case <-ready:
		return Started
	default:
		return ExitedBeforeStart
	}
}

// WaitForFailureOutput lets the wait and stderr goroutines finish before reporting a failed write.
func WaitForFailureOutput(exited, stderrDone <-chan struct{}) {
	select {
	case <-exited:
	case <-time.After(time.Second):
	}
	if stderrDone != nil {
		select {
		case <-stderrDone:
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// CommandMissing checks the child exit or its shell diagnostic after the exit has been observed.
func CommandMissing(state *os.ProcessState, lines []string) bool {
	if state != nil && state.ExitCode() == 127 {
		return true
	}
	return slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(line, "command not found") })
}

// MissingCommandCode distinguishes a missing launcher or CLI from incidental shell initialization errors.
// shellWord recognizes the shell's own diagnostics across the supported login shells.
func MissingCommandCode(launcher string, lines []string, notFound bool, shellWord func(string) string) string {
	for _, line := range lines {
		if strings.Contains(line, "claude not found in PATH") {
			return proto.CodeClaudeMissing
		}
	}
	code, other := "", false
	for _, line := range lines {
		word := shellWord(line)
		switch {
		case word == "":
		case filepath.Base(word) == "claude":
			code = proto.CodeClaudeMissing
		case launcher != "" && word == launcher:
			code = proto.CodeLauncherMissing
		default:
			other = true
		}
	}
	switch {
	case code != "":
		return code
	case !notFound || other:
		return ""
	case launcher == "" || launcher == "claude":
		return proto.CodeClaudeMissing
	default:
		return proto.CodeLauncherMissing
	}
}

// DetachedStderr stays readable after cmd.Wait closes the pipes managed by os/exec.
func DetachedStderr(cmd *exec.Cmd) (io.ReadCloser, func(), error) {
	if cmd.Stderr != nil {
		return nil, nil, errors.New("exec: Stderr already set")
	}
	if cmd.Process != nil {
		return nil, nil, errors.New("exec: StderrPipe after process started")
	}
	return detach(&cmd.Stderr)
}

func detach(stream *io.Writer) (io.ReadCloser, func(), error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	*stream = w
	return r, func() { _ = w.Close() }, nil
}

const stderrTailLines = 5

// terminalStyle matches the control sequences an interactive shell prints on stderr.
var terminalStyle = lazyre.New(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// StartupLog keeps the last usable diagnostics and a locally requested stop reason.
type StartupLog struct {
	mu     sync.Mutex
	tail   []string
	reason string
}

func (s *StartupLog) Tail() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tail)
}

func (s *StartupLog) StopReason(reason string) {
	s.mu.Lock()
	s.reason = reason
	s.mu.Unlock()
}

// Watch logs errors and reports an early exit with its last lines. A normalization function can restrict
// external adapter diagnostics to known safe codes before they enter the log or the failure detail.
func (s *StartupLog) Watch(stderr io.ReadCloser, done chan<- struct{}, logger *log.Logger, label, launcher string, born time.Time, now func() time.Time, normalize func(string) string) {
	if done != nil {
		defer close(done)
	}
	defer stderr.Close()
	var tail []string
	sc := bufio.NewScanner(stderr)
	for sc.Scan() {
		line := sc.Text()
		if normalize != nil {
			line = normalize(line)
			if line == "" {
				continue
			}
		}
		line = redact.Text(line, "***") // a launcher's shell can print its key (set -x); this is logged and shown
		if strings.Contains(line, "rror") {
			logger.Printf("assistant %s: %s", label, line)
		}
		if clean := strings.TrimSpace(terminalStyle.ReplaceAllString(line, "")); clean != "" {
			if tail = append(tail, clean); len(tail) > stderrTailLines {
				tail = tail[1:]
			}
			s.mu.Lock()
			s.tail = append(s.tail[:0], tail...)
			s.mu.Unlock()
		}
	}
	if err := sc.Err(); err != nil {
		logger.Printf("assistant %s: stderr read: %v", label, err)
		_, _ = io.Copy(io.Discard, stderr)
	}
	s.mu.Lock()
	reason := s.reason
	s.mu.Unlock()
	if reason != "" {
		logger.Printf("assistant %s: stopped by node after %s: %s", label, now().Sub(born).Round(time.Millisecond), reason)
		return
	}
	if lived := now().Sub(born); lived < 30*time.Second && len(tail) > 0 {
		logger.Printf("assistant %s: %s exited %s after it started: %s", label, launcher, lived.Round(time.Millisecond),
			strings.Join(tail, " | "))
	}
}
