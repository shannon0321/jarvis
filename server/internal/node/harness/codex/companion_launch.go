package codex

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Profile describes one installed launcher. Command is an executable or, when
// Shell is set, the invocation script for that interactive shell.
type Profile struct {
	Catalog                 modelcatalog.Policy
	CatalogHome             string
	Gateway                 bool
	Name                    string
	DisplayName             string
	Model                   string
	Models                  []proto.ProviderModel
	Shell                   string
	Command                 string
	Args                    []string
	Env                     []string
	RestrictedAssetRecovery *launchpolicy.RestrictedAssetRecovery `json:"restricted_asset_recovery,omitempty"`
}

// Launch is the process specification handed to the node's process supervisor.
type Launch struct {
	Profile     string
	CatalogHome string
	Program     string
	Args        []string
	Env         []string
	Cwd         string
}

type Spawner interface {
	Spawn(context.Context, Launch) (io.ReadWriteCloser, error)
}

type TicketIssuer interface {
	Issue(context.Context, string) (string, error)
}

func (r *Runtime) launch(profile Profile, cwd string, session *proto.Session, ticket string) Launch {
	var overrides []string
	env := append([]string(nil), profile.Env...)
	instruction := r.cfg.Instructions
	if ticket != "" {
		instruction = strings.TrimSpace(instruction + "\n\n" + prompts.RenderInteractiveA2A())
		if r.engine.AppServer.WorkerQuestions {
			instruction += "\n\n" + prompts.RenderCodexWorkerQuestions()
		}
	}
	if instruction != "" {
		instructions, _ := json.Marshal(instruction)
		overrides = append(overrides, "-c", "developer_instructions="+string(instructions))
	}
	if ticket != "" {
		env = append(env, "PERSONA_SESSION_TOOL_TICKET="+ticket, "PERSONA_SESSION_ID="+session.SessionID)
		executable, _ := json.Marshal(r.cfg.PersonaExecutable)
		overrides = append(overrides,
			"-c", "mcp_servers.persona.command="+string(executable),
			"-c", `mcp_servers.persona.args=["mcp"]`,
			"-c", `mcp_servers.persona.env_vars=["PERSONA_HOME","PERSONA_SESSION_TOOL_TICKET","PERSONA_SESSION_ID"]`,
			"-c", "mcp_servers.persona.tool_timeout_sec=600",
			"-c", `shell_environment_policy.exclude=["PERSONA_SESSION_TOOL_TICKET"]`,
		)
		// Without this server-specific grant, Codex's never policy rejects calls
		// before the Manager can check the session's role and input trust.
		if session.PermissionMode == harnesspolicy.ModeReadOnly {
			overrides = append(overrides, "-c", `mcp_servers.persona.default_tools_approval_mode="approve"`)
		}
	}
	// The ChatGPT connectors of the sign-in stay out of a worker as they stay out of the assistant (codexArgsForHome): with
	// 334 of them in every request a worker opened with 119,000 tokens instead of 28,000, and in 15,362 tool calls none was used.
	overrides = append(overrides, "-c", `shell_environment_policy.inherit="all"`, "-c", "features.default_mode_request_user_input=true",
		"-c", "features.apps=false")
	// Keep all configuration before the subcommand so a wrapper's configured provider survives startup.
	argv := append(slices.Clone(profile.Args), overrides...)
	argv = append(argv, "app-server", "--stdio")
	if profile.Shell != "" {
		return Launch{Profile: profile.Name, CatalogHome: profile.CatalogHome, Program: profile.Shell, Args: append([]string{"-ic", profile.Command, "persona"}, argv...), Env: env, Cwd: cwd}
	}
	cli := profile.Command
	if cli == "" {
		cli = r.executable()
	}
	return Launch{Profile: profile.Name, CatalogHome: profile.CatalogHome, Program: cli, Args: argv, Env: env, Cwd: cwd}
}

// ExecSpawner runs the companion in its own process group. The node calls
// osproc.ReapInherited at startup before invoking any spawner.
type ExecSpawner struct{}

func (ExecSpawner) Spawn(ctx context.Context, launch Launch) (io.ReadWriteCloser, error) {
	cmd := exec.CommandContext(ctx, launch.Program, launch.Args...)
	cmd.Dir, cmd.Env = launch.Cwd, append(os.Environ(), launch.Env...)
	child, err := harness.StartChild(cmd, len(launch.Args) > 0 && launch.Args[0] == "-ic")
	if err != nil {
		return nil, err
	}
	return &stdioProcess{ChildProcess: child, stop: sync.OnceValue(func() error {
		child.Stop()
		_ = child.Wait()
		return nil
	})}, nil
}

type stdioProcess struct {
	*harness.ChildProcess
	stop func() error
}

func (p *stdioProcess) Close() error { return p.stop() }

// Idle shutdown gives the CLI a chance to finish writing its thread and
// shut down MCP over stdio. Close still stops the entire owned group and
// waits for the child if a server or descendant keeps the pipes open.
func (p *stdioProcess) graceful(done <-chan struct{}) {
	if harness.CloseInputAndWait(context.Background(), p.Input(), done, 2*time.Second) {
		return
	}
	_ = osproc.StopGroup(p.PID(), false)
	select {
	case <-done:
	case <-time.After(time.Second):
	}
}
