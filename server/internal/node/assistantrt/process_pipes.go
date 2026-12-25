package assistantrt

import (
	"io"
	"os/exec"
)

// ProcessPipes are opened before a headless child starts. Claude keeps its stderr open independently of
// cmd.Wait so a failed startup can report even the last diagnostics.
type ProcessPipes struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser

	cmd               *exec.Cmd
	closeStderrWriter func()
}

func OpenProcessPipes(cmd *exec.Cmd, separateStderr bool) (ProcessPipes, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return ProcessPipes{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return ProcessPipes{}, err
	}
	pipes := ProcessPipes{Stdin: stdin, Stdout: stdout, cmd: cmd}
	if separateStderr {
		pipes.Stderr, pipes.closeStderrWriter, err = DetachedStderr(cmd)
	} else {
		pipes.Stderr, err = cmd.StderrPipe()
	}
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return ProcessPipes{}, err
	}
	return pipes, nil
}

// Start releases a detached stderr writer once the child inherits it. An adapter may provide its own
// admission-aware start using the same stdin pipe.
func (p ProcessPipes) Start(adapter func(io.WriteCloser) error) error {
	var err error
	if adapter != nil {
		err = adapter(p.Stdin)
	} else {
		err = p.cmd.Start()
	}
	if p.closeStderrWriter != nil {
		p.closeStderrWriter()
	}
	if err != nil {
		_ = p.Stdin.Close()
		_ = p.Stdout.Close()
		_ = p.Stderr.Close()
	}
	return err
}
