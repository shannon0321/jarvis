package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"

	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

const modelSourceBinEnv = "PERSONA_MODEL_SOURCE_BIN"

func modelSourceEnvironment(source modelhttp.Source, bin string) []string {
	raw, _ := json.Marshal(source.Safe())
	return []string{modelSourceEnv + "=" + string(raw), modelSourceBinEnv + "=" + bin}
}

// ModelSourceLaunch is the final CLI hop, after shell functions set their environment and provider flags.
// Provider credentials remain in memory/environment; only header-to-environment bindings reach argv.
func ModelSourceLaunch(args []string) error {
	if len(args) == 0 || args[0] != "codex" {
		return errors.New("model-source: expected codex arguments")
	}
	exe, err := agentExecutable("codex")
	if err != nil {
		return err
	}
	env := os.Environ()
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	argv, env := codexModelSource(args, env, cwd, home)
	if err := guardCodexWritableSymlinks(context.Background(), argv, env, cwd, home); err != nil {
		return err
	}
	exe, env, err = codexStartProgram(exe, true, env)
	if err != nil {
		return err
	}
	return osproc.Exec(exe, argv, env)
}

func codexModelSource(argv, env []string, cwd, home string) ([]string, []string) {
	var source modelhttp.Source
	if os.Getenv(modelhttp.SourceHostsEnv) == "" || json.Unmarshal([]byte(shellcmd.EnvValue(env, modelSourceEnv)), &source) != nil || source.Role == "" || codexprofile.OnRemote(argv) {
		return argv, env
	}
	return codexprofile.WithSource(argv, env, cwd, home, source)
}
