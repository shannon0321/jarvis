// Package ttyexec implements the client and local node.sock contract for personad tty-exec.
package ttyexec

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

const Method = "tty.exec"

const Usage = `  personad tty-exec [--title <title>] [--hint <hint>] -- <command> [args...]
  personad tty-exec [--title <title>] [--hint <hint>] --shell <script>`

type Request struct {
	SessionID  string   `json:"session_id,omitempty"`
	Cwd        string   `json:"cwd"`
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	Env        []string `json:"env,omitempty"`
	Title      string   `json:"title,omitempty"`
	PromptHint string   `json:"prompt_hint,omitempty"`
}

type Result struct {
	ExitCode int           `json:"exit_code"`
	Output   string        `json:"output"`
	Duration time.Duration `json:"duration"`
}

type Reply struct {
	Result *Result `json:"result,omitempty"`
	Error  string  `json:"error,omitempty"`
}

func Main(ctx context.Context, args []string, out, errOut io.Writer) int {
	return run(ctx, args, nodeclient.DialInterruptible, out, errOut)
}

func run(ctx context.Context, args []string, dial nodeclient.Dialer, out, errOut io.Writer) int {
	req, err := parse(args, errOut)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(errOut, "tty-exec:", err)
		return 2
	}
	req.Cwd, err = os.Getwd()
	if err != nil {
		fmt.Fprintln(errOut, "tty-exec: cannot read the working directory")
		return 125
	}
	in, err := json.Marshal(req)
	if err != nil {
		fmt.Fprintln(errOut, "tty-exec: cannot encode the command")
		return 125
	}
	line, err := dial(ctx, nodeclient.Request{
		Kind: Method, Input: in,
		SessionID:         os.Getenv("PERSONA_SESSION_ID"),
		SessionToolTicket: os.Getenv("PERSONA_SESSION_TOOL_TICKET"),
		CodexThreadID:     os.Getenv("CODEX_THREAD_ID"),
		Pane:              nodeclient.HookPane(os.Getenv),
	})
	if ctx.Err() != nil {
		return 130
	}
	if err != nil {
		fmt.Fprintln(errOut, "tty-exec:", err)
		return 125
	}
	var reply Reply
	if json.Unmarshal(line, &reply) != nil {
		fmt.Fprintln(errOut, "tty-exec: invalid response from the Persona node")
		return 125
	}
	if reply.Error != "" {
		fmt.Fprintln(errOut, "tty-exec:", reply.Error)
		return 125
	}
	if reply.Result == nil || reply.Result.ExitCode < 0 || reply.Result.ExitCode > 255 {
		fmt.Fprintln(errOut, "tty-exec: invalid result from the Persona node")
		return 125
	}
	if _, err := io.WriteString(out, reply.Result.Output); err != nil {
		fmt.Fprintln(errOut, "tty-exec:", err)
		return 125
	}
	return reply.Result.ExitCode
}

func parse(args []string, errOut io.Writer) (Request, error) {
	var req Request
	flags := flag.NewFlagSet("tty-exec", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() { fmt.Fprintln(errOut, Usage) }
	flags.StringVar(&req.Title, "title", "", "")
	flags.StringVar(&req.PromptHint, "hint", "", "")
	var shell string
	flags.StringVar(&shell, "shell", "", "")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return req, err
		}
		return req, errors.New("invalid arguments. Run personad tty-exec --help")
	}
	argv := flags.Args()
	shellSet := false
	flags.Visit(func(f *flag.Flag) { shellSet = shellSet || f.Name == "shell" })
	switch {
	case shellSet && shell != "" && len(argv) == 0:
		req.Command, req.Args = "/bin/sh", []string{"-c", shell}
	case !shellSet && len(argv) != 0 && argv[0] != "":
		req.Command, req.Args = argv[0], argv[1:]
	default:
		return req, errors.New("supply a command after -- or a script with --shell")
	}
	return req, nil
}
