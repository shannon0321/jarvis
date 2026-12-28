package assistantrt

import (
	"io"
	"os/exec"
	"time"
)

// ProcessPipes are opened before a headless child starts. Claude keeps its output open independently of cmd.Wait, so
// a failed startup can report even the last diagnostics and a first line printed just before the exit still counts.
type ProcessPipes struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser

	cmd          *exec.Cmd
	closeWriters func() // the child's ends of detached pipes
}

func OpenProcessPipes(cmd *exec.Cmd, detached bool) (ProcessPipes, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return ProcessPipes{}, err
	}
	pipes := ProcessPipes{Stdin: stdin, cmd: cmd}
	closeStdout, closeStderr := func() {}, func() {}
	if detached {
		pipes.Stdout, closeStdout, err = detach(&cmd.Stdout)
	} else {
		pipes.Stdout, err = cmd.StdoutPipe()
	}
	if err != nil {
		_ = stdin.Close()
		return ProcessPipes{}, err
	}
	if detached {
		pipes.Stderr, closeStderr, err = DetachedStderr(cmd)
	} else {
		pipes.Stderr, err = cmd.StderrPipe()
	}
	if err != nil {
		closeStdout()
		_ = stdin.Close()
		_ = pipes.Stdout.Close()
		return ProcessPipes{}, err
	}
	pipes.closeWriters = func() { closeStdout(); closeStderr() }
	return pipes, nil
}

// FinishOutput waits until what the child printed before it exited is read (read closes at the end of the output), then
// closes the pipe: a descendant can hold its other end.
func (p ProcessPipes) FinishOutput(read <-chan struct{}) {
	select {
	case <-read:
	case <-time.After(500 * time.Millisecond):
	}
	_ = p.Stdout.Close()
}

// Start releases the writers of detached pipes once the child inherits them. An adapter may provide its own
// admission-aware start using the same stdin pipe.
func (p ProcessPipes) Start(adapter func(io.WriteCloser) error) error {
	var err error
	if adapter != nil {
		err = adapter(p.Stdin)
	} else {
		err = p.cmd.Start()
	}
	p.closeWriters()
	if err != nil {
		_ = p.Stdin.Close()
		_ = p.Stdout.Close()
		_ = p.Stderr.Close()
	}
	return err
}
