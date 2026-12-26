package node

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/node/doctor"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

type generatedFile = doctor.GeneratedFile

const agentPluginGroup = doctor.AgentPluginGroup

// hookSettings registers Claude Code events with Persona's node. The hook names dir itself because Claude Code
// starts it with the pane's environment.
func hookSettings(bin, dir string) map[string]any {
	return hookSettingsForOS(runtime.GOOS, bin, dir)
}

func hookSettingsForOS(goos, bin, dir string) map[string]any {
	hook := func(timeout int) map[string]any { return nativeHookCommand(goos, bin, dir, timeout) }
	blocking := func(matcher string) map[string]any {
		return map[string]any{"matcher": matcher, "hooks": []any{hook(86400)}}
	}
	notify := map[string]any{"hooks": []any{hook(10)}}
	postQuestion := map[string]any{"matcher": "AskUserQuestion", "hooks": notify["hooks"]}
	watch := hook(10) // async: nothing waits on it, a compaction least of all
	watch["async"] = true
	return map[string]any{"hooks": map[string]any{
		// PreToolCall rules apply to all native tools, including those Claude already permits.
		"PreToolUse":        []any{blocking("*")},
		"PostToolUse":       []any{postQuestion},
		"PermissionRequest": []any{blocking("*")},
		"Elicitation":       []any{blocking("*")},
		"Notification":      []any{notify},
		"Stop":              []any{notify},
		"UserPromptSubmit":  []any{notify},
		"SessionStart":      []any{notify},
		"SessionEnd":        []any{notify},
		"PreCompact":        []any{map[string]any{"hooks": []any{watch}}},
	}}
}

func nativeHookCommand(goos, bin, dir string, timeout int) map[string]any {
	cmd := shellQuote(bin) + " hook"
	if dir != "" {
		cmd = rootAssign(dir, shellQuote) + cmd
	}
	h := map[string]any{"type": "command", "command": cmd, "timeout": timeout}
	if goos == "windows" {
		// Native hook argv avoids Git Bash consuming the quotes around Windows paths.
		args := []string{"hook"}
		if dir != "" {
			args = append(args, nodeclient.HomeFlag, dir)
		}
		h["command"], h["args"] = bin, args
	}
	return h
}

// generatedFiles is every file writeGeneratedConfig writes under the node's directory dir (but the skills plugin),
// computed without writing. Each set of hooks is there twice: as a plugin for a claude that loads plugins, in a
// settings file for one that does not (hooksplugin.go). The hooks and the MCP server are told dir, as PERSONA_HOME.
func generatedFiles(bin, dir string) ([]generatedFile, error) {
	settings := hookSettings(bin, dir)
	b, err := marshalJSON(settings)
	if err != nil {
		return nil, err
	}
	files, err := hooksPluginFiles(settings["hooks"])
	if err != nil {
		return nil, err
	}
	// The stream-json driver reports the other events itself. Only this hook can put recovery into the native turn.
	compact, err := pluginFiles("persona-compact-recovery", "Restores Persona context after compaction", map[string]any{
		"SessionStart": []any{map[string]any{"matcher": "compact", "hooks": []any{nativeHookCommand(runtime.GOOS, bin, dir, 10)}}},
	})
	if err != nil {
		return nil, err
	}
	var out []generatedFile
	for _, rel := range slices.Sorted(maps.Keys(compact)) {
		out = append(out, generatedFile{Group: "runtime-hooks", Rel: filepath.Join("runtime-hooks", rel), Content: compact[rel]})
	}
	for _, kind := range []string{"claude", "assistant"} {
		out = append(out, generatedFile{Group: kind + "-settings.json", Rel: kind + "-settings.json", Content: b})
		for _, rel := range slices.Sorted(maps.Keys(files)) {
			out = append(out, generatedFile{Group: kind + "-hooks", Rel: filepath.Join(kind+"-hooks", rel), Content: files[rel]})
		}

	}
	server := map[string]any{"command": bin, "args": []string{"mcp"}}
	if dir != "" {
		server["env"] = map[string]string{"PERSONA_HOME": dir}
	}
	// This shared file also serves automatic Agent resumes, before any hub handshake. It registers Persona's server
	// once, under its own name: the legacy alias doubled every Agent's tool list and its personad mcp processes, and
	// transcripts that name the alias are still read (compat.MCPToolNames). Assistant starts choose their own
	// per-process registration after capability negotiation.
	mcp, err := marshalJSON(map[string]any{"mcpServers": compat.MCPRegistrationServers(map[string]any{"persona": server}, false)})
	if err != nil {
		return nil, err
	}
	return append(out, generatedFile{Group: "mcp.json", Rel: "mcp.json", Content: mcp}), nil
}

// writeGeneratedConfig writes the hooks, MCP config and skills plugin that sessions Persona starts load into dir,
// for a claude whose hook program is bin: what the node does at each start, and what `node doctor --fix` does.
func writeGeneratedConfig(dir, bin string) error {
	files, err := generatedFiles(bin, dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		path := filepath.Join(dir, f.Rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := writeFileAtomic(path, f.Content); err != nil {
			return err
		}
	}
	return assistantskills.WritePlugin(filepath.Join(dir, agentPluginGroup)) // the skills the agents Persona starts load (agentplugin.go)
}
