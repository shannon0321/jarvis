package claude

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CommandMenu accepts the initialize reply and the command names on system.init.
type CommandMenu struct {
	Commands []struct {
		Name         string `json:"name"`
		Description  string `json:"description"`
		ArgumentHint string `json:"argumentHint"`
	} `json:"commands"`
	Names []string `json:"slash_commands"`
}

func (m CommandMenu) Rows() []proto.SlashCommand {
	if m.Commands == nil && m.Names == nil {
		return nil
	}
	rows := make([]proto.SlashCommand, 0, len(m.Commands)+len(m.Names))
	add := func(name, desc, hint string) {
		if strings.HasPrefix(name, "persona-user:") {
			// These aliases correspond only to the bound user skills, never to bare slash text.
			return
		}
		rows = append(rows, proto.SlashCommand{Name: name, Description: desc, ArgumentHint: hint, Source: proto.SlashCustom, Execution: proto.SlashExecutionPrompt})
	}
	for _, c := range m.Commands {
		add(c.Name, c.Description, c.ArgumentHint)
	}
	for _, name := range m.Names {
		add(name, "", "")
	}
	return rows
}

// userSkillPlugin exposes only the approved skill folders to this worker.
// Claude loads a directory of linked skills even with user-only setting sources.
func userSkillPlugin(root string, files map[string]string) (string, error) {
	if len(files) == 0 {
		return "", nil
	}
	dir, err := os.MkdirTemp(root, "user-skills-")
	if err != nil {
		return "", err
	}
	if err := writeSkillPlugin(dir, files); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return dir, nil
}

func writeSkillPlugin(dir string, files map[string]string) error {
	manifest := filepath.Join(dir, ".claude-plugin")
	if err := os.Mkdir(manifest, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(manifest, "plugin.json"), []byte(`{"name":"persona-user","skills":["./"]}`), 0600); err != nil {
		return err
	}
	for name, file := range files {
		if !assistantskills.ValidName(name) || !filepath.IsAbs(file) || filepath.Base(file) != "SKILL.md" {
			return errors.New("invalid skill folder")
		}
		if err := os.Symlink(filepath.Dir(file), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}
