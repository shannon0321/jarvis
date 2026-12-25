package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/gates"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// larkCLIRisk asks lark-cli for the risk level of each command it is given, once per command.
func (n *Node) larkCLIRisk(cfg proto.AssistantLark) gates.Risk {
	if cfg.CLI == nil {
		cfg.CLI = &proto.LarkCLI{}
	}
	return func(words []string) string {
		key := cfg.CLI.Profile + "\x00" + strings.Join(words, " ")
		n.mu.Lock()
		r, ok := n.larkRisks[key]
		n.mu.Unlock()
		if ok {
			return r
		}
		bin := n.larkCLIBin(cfg.CLI)
		if bin == "" {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append(append(larkCLIProfile(cfg.CLI), words...), "--help")...)
		cmd.Env = larkCLIEnv(bin)
		out, err := cmd.CombinedOutput()
		r = gates.LarkRiskOf(out, words)
		if r == "" || (r == gates.CLIMissing && err != nil) {
			return "" // not cached: lark-cli may be updating, or missing for now; only a clean run says "no such command"
		}
		n.mu.Lock()
		if n.larkRisks == nil {
			n.larkRisks = map[string]string{}
		}
		n.larkRisks[key] = r
		n.mu.Unlock()
		return r
	}
}

func (n *Node) larkCLIBin(c *proto.LarkCLI) string {
	bin := c.Bin
	if bin == "" {
		bin = "lark-cli"
	}
	if filepath.IsAbs(bin) {
		return bin
	}
	n.mu.Lock()
	p, ok := n.larkCLIPaths[bin]
	n.mu.Unlock()
	if ok {
		return p
	}
	if p, _ = exec.LookPath(bin); p == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		out := larkShellOutput(ctx, "command -v "+shellQuote(bin))
		cancel()
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if last := strings.TrimSpace(lines[len(lines)-1]); filepath.IsAbs(last) {
			p = last
		}
	}
	if p != "" {
		n.mu.Lock()
		if n.larkCLIPaths == nil {
			n.larkCLIPaths = map[string]string{}
		}
		n.larkCLIPaths[bin] = p
		n.mu.Unlock()
	}
	return p
}

// larkShellOutput is what a login shell printed for script, for the gate's asks (where lark-cli is, the shell's PATH),
// which run inside a tool call's hook. Output waits for stdout to close, not for the shell to exit, and a background
// job the user's shell startup leaves running (an update check, a daemon started from ~/.zshrc) inherits stdout: without
// WaitDelay that job would decide how long the call waits, past ctx's timeout. What the shell printed is kept either way.
func larkShellOutput(ctx context.Context, script string) []byte {
	cmd := loginShell(ctx, script)
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output()
	return out
}

func larkCLIProfile(c *proto.LarkCLI) []string {
	if c.Profile == "" {
		return nil
	}
	return []string{"--profile", c.Profile}
}

// larkCLIEnv: lark-cli's own directory first on PATH, for an npm shim that runs `env node`.
func larkCLIEnv(bin string) []string {
	return append(os.Environ(), "PATH="+filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// writeLarkCLIWrapper puts `lark-cli` on the assistant's PATH (dir): the configured binary with the configured
// profile. Without lark-cli in the config, or when it cannot be found, there is none.
func (n *Node) writeLarkCLIWrapper(dir string, c *proto.LarkCLI) {
	path := filepath.Join(dir, "lark-cli")
	bin := ""
	if c != nil {
		bin = n.larkCLIBin(c)
	}
	if bin == "" || bin == path {
		_ = os.Remove(path)
		return
	}
	args := ""
	for _, a := range larkCLIProfile(c) {
		args += " " + shellQuote(a)
	}
	wrapper := "#!/bin/sh\n# lark-cli as manager.json lark.cli says (node/larkcligate.go), on the assistant's PATH.\nPATH=" +
		shellQuote(filepath.Dir(bin)) + ":\"$PATH\" exec " + shellQuote(bin) + args + " \"$@\"\n"
	_ = os.WriteFile(path, []byte(wrapper), 0o755)
}
