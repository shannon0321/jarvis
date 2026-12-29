package claude

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCommandCatalogUsesInitializedWorkerAndScopedSkills(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(file, []byte("review"), 0600); err != nil {
		t.Fatal(err)
	}
	f := connect(t, func(cfg *Config) {
		cfg.State = filepath.Join(dir, "state", "claude.json")
		cfg.Launchers = func(name, cwd string) []LauncherSpec {
			return []LauncherSpec{{Name: "wrapped", Binary: "launcher", SkillFiles: map[string]string{"design": file}}}
		}
		spawn := cfg.Spawner.(spawnFake)
		spawn.menu = `,"commands":[{"name":"review","description":"Check change","argumentHint":"<diff>"},{"name":"persona-user:design"}],"slash_commands":["status"]`
		cfg.Spawner = spawn
	})
	proc := f.start(t, "first", nil)
	<-proc.received
	index := slices.Index(proc.spec.Args, "--plugin-dir")
	if index < 0 {
		t.Fatal("missing scoped plugin")
	}
	plugin := proc.spec.Args[index+1]
	if b, err := os.ReadFile(filepath.Join(plugin, "design", "SKILL.md")); err != nil || string(b) != "review" {
		t.Fatalf("linked skill %q %v", b, err)
	}
	var inv proto.RuntimeCatalog
	f.call(t, proto.MethodSessionCatalog, map[string]string{"session_id": sid}, &inv)
	if len(inv.Commands) != 2 || inv.Commands[0].ArgumentHint != "<diff>" || inv.Commands[1].Name != "status" {
		t.Fatalf("commands %+v", inv)
	}
	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "review", "client_msg_id": "second", "selected_skills": []proto.RuntimeSkill{{Name: "design", Path: file, Ref: "bound"}}}, nil)
	if raw := take(t, f.ctx, proc.received); !has("Instruction file:", "bound", "review")(raw) {
		t.Fatalf("input %s", raw)
	}
	if len(f.process) != 0 {
		t.Fatal("catalog spawned a second worker")
	}
}

func TestOptionalSkillFailureKeepsWorkerAvailable(t *testing.T) {
	f := connect(t, func(cfg *Config) {
		cfg.Launchers = func(name, cwd string) []LauncherSpec {
			return []LauncherSpec{{Name: "wrapped", Binary: "launcher", SkillFiles: map[string]string{"broken": filepath.Join(t.TempDir(), "other.md")}}}
		}
	})
	proc := f.start(t, "ordinary", nil)
	if raw := take(t, f.ctx, proc.received); !has("ordinary")(raw) {
		t.Fatalf("missing ordinary input: %s", raw)
	}
	if err := f.peer.Call(f.ctx, proto.MethodSessionCatalog, map[string]string{"session_id": sid}, nil); err == nil {
		t.Fatal("failed skill setup was not reported")
	}
}
