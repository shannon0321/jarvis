//go:build linux || darwin

package mcpscript

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"syscall"
	"time"

	"github.com/shannon0321/jarvis/server/internal/osproc"
)

func openScript(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

func (s script) run(ctx context.Context, args []string, in []byte, limit int) ([]byte, []byte, error) {
	// Only the bytes read and hashed from the open script reach the interpreter. A
	// pipe keeps that snapshot immutable even when the original inode is edited.
	fdPath := "/dev/fd/3"
	if runtime.GOOS == "linux" {
		fdPath = "/proc/self/fd/3"
	}
	fd, feed, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	defer fd.Close()
	defer feed.Close()
	stdout := output{limit: limit}
	stderr := output{limit: maxStderr, clip: true}
	cmd := exec.CommandContext(ctx, s.program, slices.Concat(s.option, []string{fdPath}, args)...)
	cmd.ExtraFiles = []*os.File{fd}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(in), &stdout, &stderr
	cmd.Env = childEnv()
	cmd.SysProcAttr = osproc.GroupAttr()
	cmd.Cancel = func() error { return osproc.StopGroup(cmd.Process.Pid, true) }
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	_ = fd.Close()
	fed := make(chan struct{})
	go func() {
		defer close(fed)
		defer feed.Close()
		_, _ = feed.Write(s.bytes)
	}()
	err = cmd.Wait()
	_ = osproc.StopGroup(cmd.Process.Pid, true)
	_ = feed.Close()
	<-fed
	if stdout.exceeded {
		err = errors.New("script stdout exceeds the output limit")
	}
	return stdout.buffer.Bytes(), stderr.buffer.Bytes(), err
}

type output struct {
	buffer         bytes.Buffer
	limit          int
	clip, exceeded bool
}

func (b *output) Write(p []byte) (int, error) {
	room := b.limit - b.buffer.Len()
	if len(p) > room {
		b.exceeded = true
		_, _ = b.buffer.Write(p[:room])
		if b.clip {
			return len(p), nil
		}
		return room, errors.New("script output limit reached")
	}
	return b.buffer.Write(p)
}
