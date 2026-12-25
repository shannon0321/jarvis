//go:build linux || darwin

package interactivetty

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const runnerSupported = true

// Runner is launched by herdr's shell as a fresh process. The control socket supplies the command and owns its
// lifetime. The runner never reads the pane's input.
func Runner(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("interactive terminal runner requires a control socket")
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	dial := net.Dialer{Timeout: startTimeout}
	conn, err := dial.DialContext(ctx, "unix", args[0])
	if err != nil {
		return errors.New("interactive terminal runner could not reach its controller")
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(startTimeout))
	dec := json.NewDecoder(io.LimitReader(conn, 6*requestLimit+4096))
	var req Request
	if dec.Decode(&req) != nil || validate(req) != nil {
		return json.NewEncoder(conn).Encode(runnerReply{Error: "invalid interactive command"})
	}
	_ = conn.SetReadDeadline(time.Time{})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		// A controller never sends a second line. EOF also covers a node crash.
		_, _ = io.Copy(io.Discard, conn)
		cancel()
	}()

	result, err := runOnTerminal(ctx, req)
	if err == nil {
		err = saveResult(filepath.Dir(args[0]), result)
	}
	var reply runnerReply
	if err != nil {
		reply.Error = err.Error()
	}
	return json.NewEncoder(conn).Encode(reply)
}

func runOnTerminal(ctx context.Context, req Request) (Result, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return Result{}, errors.New("the interactive command requires a controlling terminal")
	}
	defer tty.Close()

	cmd := exec.CommandContext(ctx, req.Command, req.Args...)
	cmd.Dir = req.Cwd
	cmd.Env = append(os.Environ(), req.Env...)
	cmd.Stdin = tty
	// Keep stdin and /dev/tty on the real terminal. Capture only stdout and stderr writes, never terminal echo
	// or the screen/scrollback. Prompts written directly to /dev/tty remain visible in the pane.
	output := &terminalOutput{terminal: tty}
	cmd.Stdout, cmd.Stderr = output, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Foreground: true, Ctty: int(tty.Fd())}
	cmd.Cancel = func() error {
		err := osproc.StopGroup(cmd.Process.Pid, true)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, errors.New("could not start the interactive command")
	}
	waitErr := cmd.Wait()
	// A command can leave a background child in its group with one of the output pipes still open.
	_ = osproc.StopGroup(cmd.Process.Pid, true)
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}

	code := cmd.ProcessState.ExitCode()
	if code < 0 {
		code = 128 + int(cmd.ProcessState.Sys().(syscall.WaitStatus).Signal())
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) && !errors.Is(waitErr, exec.ErrWaitDelay) {
		return Result{}, errors.New("could not collect interactive command output")
	}
	return Result{ExitCode: code, Output: output.text()}, nil
}

func saveResult(dir string, result Result) error {
	f, err := os.OpenFile(filepath.Join(dir, resultFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New("could not write the interactive command result")
	}
	writeErr := json.NewEncoder(f).Encode(result)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		return errors.New("could not save the interactive command result")
	}
	return nil
}

type terminalOutput struct {
	terminal io.Writer
	tail     []byte
}

func (o *terminalOutput) Write(p []byte) (int, error) {
	_, _ = o.terminal.Write(p)
	if len(p) >= outputLimit {
		o.tail = append(o.tail[:0], p[len(p)-outputLimit:]...)
	} else {
		if excess := len(o.tail) + len(p) - outputLimit; excess > 0 {
			o.tail = o.tail[:copy(o.tail, o.tail[excess:])]
		}
		o.tail = append(o.tail, p...)
	}
	return len(p), nil
}

// text drops terminal escape sequences before the output is returned to the agent.
func (o *terminalOutput) text() string {
	text := textfmt.StripTerminalEscapes(string(o.tail))
	if len(text) > outputLimit {
		text = text[len(text)-outputLimit:]
		for !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
	}
	return text
}
