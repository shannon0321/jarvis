package harness

import (
	"context"
	"io"
	"os/exec"
	"time"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

type ChildProcess struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out io.ReadCloser
}

// StartChild attaches a process group and stdio pipes to the caller's command.
// The caller owns the context, environment, and policy for waiting on exit.
func StartChild(cmd *exec.Cmd, interactiveShell bool) (*ChildProcess, error) {
	if err := CheckWorkdir(cmd.Dir); err != nil {
		return nil, err
	}
	cmd.SysProcAttr = osproc.GroupAttr()
	if interactiveShell {
		cmd.SysProcAttr = osproc.SessionGroupAttr()
		osproc.SetMSYSCommandLine(cmd)
	}
	cmd.Cancel = func() error { return osproc.StopGroup(cmd.Process.Pid, true) }
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, err
	}
	return &ChildProcess{cmd: cmd, in: in, out: out}, nil
}

func (p *ChildProcess) PID() int                    { return p.cmd.Process.Pid }
func (p *ChildProcess) Input() io.Writer            { return p.in }
func (p *ChildProcess) Output() io.Reader           { return p.out }
func (p *ChildProcess) Wait() error                 { return p.cmd.Wait() }
func (p *ChildProcess) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *ChildProcess) Write(b []byte) (int, error) { return p.in.Write(b) }

func (p *ChildProcess) Stop() {
	_ = p.in.Close()
	_ = p.out.Close()
	_ = osproc.StopGroup(p.PID(), true)
}

// CloseInputAndWait gives a CLI time to flush state after it reads EOF.
func CloseInputAndWait(ctx context.Context, in io.Writer, done <-chan struct{}, grace time.Duration) bool {
	closer, ok := in.(io.Closer)
	if !ok {
		return false
	}
	_ = closer.Close()
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}
