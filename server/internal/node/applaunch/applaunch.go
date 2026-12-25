// Package applaunch reads the launchers a computer's owner declares for command line agents that speak Codex's
// app-server protocol. Each one is listed as a Codex launcher: the node starts it with "app-server" and drives it the
// way it drives codex.
package applaunch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// Filename is the file of declarations in the node's directory, beside launcher-environment.json, which sets a
// declared launcher's variables and proxy as it does any other's.
const Filename = "app-server-launchers.json"

// Launcher is one declared launcher.
type Launcher struct {
	Name string `json:"-"`
	// Command is the program (on the PATH or an absolute path) and the arguments it always takes.
	Command     []string `json:"command"`
	Model       string   `json:"model,omitempty"`
	DisplayName string   `json:"display_name,omitempty"`
}

// reserved are the launcher names the agents Persona knows go by.
var reserved = []string{"claude", "claude-desktop", "codex", "codex-app", "agy", "dsh", "omp"}

// Load returns dir's declarations in name order: none without the file, and none with an error when any entry is
// invalid, so that a mistake never runs half of what was meant.
func Load(dir string) ([]Launcher, error) {
	if dir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, Filename))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", Filename)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var entries map[string]Launcher
	if decoder.Decode(&entries) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("invalid %s", Filename)
	}
	var out []Launcher
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		l := entries[name]
		l.Name = name
		if err := l.validate(); err != nil {
			return nil, fmt.Errorf("invalid launcher %q in %s: %w", name, Filename, err)
		}
		out = append(out, l)
	}
	return out, nil
}

func (l Launcher) validate() error {
	switch {
	case !shellcmd.NameRe.MatchString(l.Name) || slices.Contains(reserved, l.Name) || proto.IsExternalLauncher(l.Name):
		return errors.New("the name is taken or is not one command word")
	case len(l.Command) == 0 || strings.TrimSpace(l.Command[0]) == "":
		return errors.New("the command is empty")
	case shellcmd.AssignRe.MatchString(l.Command[0]):
		return errors.New("the command sets a variable: set it in launcher-environment.json")
	case slices.ContainsFunc(l.Command, func(word string) bool { return strings.ContainsRune(word, 0) }):
		return errors.New("the command holds a NUL byte")
	}
	return nil
}

// Merge lists the declared launchers after the discovered ones; a declaration replaces a discovered launcher of its
// name. commands are the declared commands by name.
func Merge(discovered []proto.Launcher, declared []Launcher) (list []proto.Launcher, commands map[string][]string) {
	commands = map[string][]string{}
	for _, d := range declared {
		commands[d.Name] = slices.Clone(d.Command)
	}
	list = slices.DeleteFunc(slices.Clone(discovered), func(l proto.Launcher) bool { return commands[l.Name] != nil })
	for _, d := range declared {
		list = append(list, proto.Launcher{Name: d.Name, Agent: "codex", Source: "path", Model: d.Model,
			DisplayName: d.DisplayName, PromptOptional: true})
	}
	return list, commands
}
