//go:build linux || darwin

package androidmcp

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

type hostExecutor struct{}

func (hostExecutor) LookPath(name string) (string, error) { return exec.LookPath(name) }

func (hostExecutor) Output(ctx context.Context, in Command) ([]byte, error) {
	cmd := exec.CommandContext(ctx, in.Path, in.Args...)
	cmd.Dir, cmd.Env, cmd.SysProcAttr = in.Dir, in.Env, osproc.SessionGroupAttr()
	cmd.Cancel = func() error { return osproc.StopGroup(cmd.Process.Pid, true) }
	return cmd.Output()
}

func (hostExecutor) Start(ctx context.Context, in Command) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(in.Path, in.Args...)
	cmd.Dir, cmd.Env, cmd.SysProcAttr = in.Dir, in.Env, osproc.SessionGroupAttr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, childOut, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	defer childOut.Close()
	cmd.Stdout = childOut
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	c := &connection{ReadCloser: stdout, WriteCloser: stdin, pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		osproc.SweepSession(c.pid)
		close(c.done)
	}()
	return c, nil
}

type connection struct {
	io.ReadCloser
	io.WriteCloser
	pid  int
	done chan struct{}
	once sync.Once
}

func (c *connection) Close() error {
	c.once.Do(func() {
		select {
		case <-c.done:
		default:
			_ = osproc.StopGroup(c.pid, true)
		}
		_ = c.WriteCloser.Close()
		_ = c.ReadCloser.Close()
		<-c.done
	})
	return nil
}
