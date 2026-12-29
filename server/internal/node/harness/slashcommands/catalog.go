package slashcommands

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Target describes the surface that will receive the input.
type Target struct {
	Agent, Launcher, Cwd, Profile string
	Headless, Assistant           bool
}

// Adapter declares a CLI's command sources and the surface on which each command runs.
type Adapter struct {
	Builtins func(context.Context, bool, Command) ([]proto.SlashCommand, error)
	Terminal func(string) bool
	Local    func(Sources, Target, *assistantskills.Catalog) error
}

type Command func(context.Context, ...string) (*exec.Cmd, error)

type Sources struct {
	Command   Command
	AppServer func() ([]assistantskills.Entry, bool, error)
	Workspace func(string) ([]assistantskills.Entry, error)
	Profile   func(Target) ([]assistantskills.Entry, []proto.SlashCommand, error)
}

// Discover combines only the current owner's inventory and this adapter's local sources.
func (a Adapter) Discover(ctx context.Context, target Target, live proto.RuntimeCatalog, sources Sources) (assistantskills.Catalog, error) {
	out := assistantskills.Catalog{Version: 1, Complete: live.Complete}
	if a.Builtins == nil {
		return out, ErrTarget
	}
	var base []proto.SlashCommand
	if live.Commands == nil {
		var err error
		base, err = a.Builtins(ctx, target.Headless, sources.Command)
		if err != nil {
			return out, err
		}
	}
	out.Skills = Entries(live.Skills)
	if err := a.Local(sources, target, &out); err != nil {
		return out, err
	}
	out.Commands = Merge(out.Skills, live.Commands, base, out.Commands)
	return out, nil
}

func Entries(skills []proto.RuntimeSkill) []assistantskills.Entry {
	entries := make([]assistantskills.Entry, len(skills))
	for i, s := range skills {
		entries[i] = assistantskills.Entry{Name: s.Name, Path: s.Path, Description: s.Description, Source: s.Source}
	}
	return entries
}

// Merge gives typed skills one row, even when a CLI also advertises them as commands.
func Merge(skills []assistantskills.Entry, sets ...[]proto.SlashCommand) []proto.SlashCommand {
	names := map[string]bool{}
	for _, s := range skills {
		names[strings.ToLower(s.Name)] = true
	}
	rows := normalize(sets...)
	return slices.DeleteFunc(rows, func(row proto.SlashCommand) bool {
		name := strings.TrimPrefix(strings.ToLower(row.Name), "/")
		return row.Source != proto.SlashBuiltin && names[name]
	})
}

// Legacy projects a catalog for clients that only know slash text.
func Legacy(c assistantskills.Catalog) []proto.SlashCommand {
	var skills []proto.SlashCommand
	for _, s := range c.Skills {
		skills = append(skills, proto.SlashCommand{Name: s.Name, Description: s.Description, Source: proto.SlashSkill, Execution: proto.SlashExecutionPrompt})
	}
	return normalize(c.Commands, skills)
}

var commandName = lazyre.New(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$`)

func Project(rows []proto.SlashCommand, headless bool, terminal func(string) bool) []proto.SlashCommand {
	rows = slices.Clone(rows)
	if headless {
		rows = slices.DeleteFunc(rows, func(row proto.SlashCommand) bool {
			return row.Execution == proto.SlashExecutionTerminal || row.Execution == "" && terminal(row.Name)
		})
	}
	for i := range rows {
		row := &rows[i]
		switch {
		case row.Execution != "":
		case headless || !terminal(row.Name):
			row.Execution = proto.SlashExecutionPrompt
		default:
			row.Execution = proto.SlashExecutionTerminal
		}
	}
	return rows
}

func normalize(sets ...[]proto.SlashCommand) []proto.SlashCommand {
	rows := []proto.SlashCommand{}
	seen := map[string]bool{}
	for _, set := range sets {
		for _, row := range set {
			name := strings.TrimPrefix(row.Name, "/")
			folded := strings.ToLower(name)
			if !commandName.MatchString(name) || seen[folded] {
				continue
			}
			seen[folded] = true
			row.Name = "/" + name
			row.Description, row.ArgumentHint = catalogText(row.Description), catalogText(row.ArgumentHint)
			rows = append(rows, row)
			if len(rows) == 512 {
				return rows
			}
		}
	}
	return rows
}

func catalogText(text string) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if chars := []rune(text); len(chars) > 220 {
		return string(chars[:219]) + "…"
	}
	return text
}

var ErrTarget = errors.New("native CLI target is unavailable")
