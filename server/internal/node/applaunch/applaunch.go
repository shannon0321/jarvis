// Package applaunch reads the launchers declared by the computer's owner.
package applaunch

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// Filename is the file of declarations in the node's directory, beside launcher-environment.json, which sets a
// declared launcher's variables and proxy as it does any other's.
const Filename = "launchers.json"
const LegacyFilename = "app-server-launchers.json"

// Launcher is one declared launcher.
type Launcher struct {
	Name string `json:"-"`
	// Command is the program (on the PATH or an absolute path) and the arguments it always takes.
	Command        []string                  `json:"command"`
	Model          string                    `json:"model,omitempty"`
	DisplayName    string                    `json:"display_name,omitempty"`
	ProtocolFamily harnesspolicy.Family      `json:"protocol_family,omitempty"`
	Catalog        *modelcatalog.CatalogSpec `json:"catalog,omitempty"`
}

// reserved are the launcher names the agents Persona knows go by.
var reserved = []string{"claude", "claude-desktop", "codex", "codex-app", "agy", "dsh", "omp"}

// Load returns dir's declarations in name order: none without the file, and none with an error when any entry is
// invalid, so that a mistake never runs half of what was meant.
func Load(dir string) ([]Launcher, error) {
	if dir == "" {
		return nil, nil
	}
	legacy, err := load(dir, LegacyFilename)
	if err != nil {
		return nil, err
	}
	current, err := load(dir, Filename)
	if err != nil {
		return nil, err
	}
	if len(legacy) == 0 {
		legacy = current
	} else {
		maps.Copy(legacy, current)
	}
	var out []Launcher
	for _, name := range slices.Sorted(maps.Keys(legacy)) {
		out = append(out, legacy[name])
	}
	return out, nil
}

func load(dir, filename string) (map[string]Launcher, error) {
	data, err := os.ReadFile(filepath.Join(dir, filename))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Launcher{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", filename)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var entries map[string]Launcher
	if decoder.Decode(&entries) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("invalid %s", filename)
	}
	for name, l := range entries {
		l.Name = name
		if err := l.validate(); err != nil {
			return nil, fmt.Errorf("invalid launcher %q in %s: %w", name, filename, err)
		}
		entries[name] = l
	}
	return entries, nil
}

func (l Launcher) Agent() string {
	engines := harnesspolicy.EnginesOf(cmp.Or(l.ProtocolFamily, harnesspolicy.FamilyAppServer))
	if len(engines) > 0 {
		return engines[0].ID
	}
	return ""
}

func (l Launcher) validate() error {
	switch {
	case !shellcmd.NameRe.MatchString(l.Name) || slices.Contains(reserved, l.Name) || proto.IsExternalLauncher(l.Name):
		return errors.New("the name is taken or is not one command word")
	case l.Agent() == "":
		return errors.New("unknown protocol family")
	case len(l.Command) == 0 || strings.TrimSpace(l.Command[0]) == "":
		return errors.New("the command is empty")
	case shellcmd.AssignRe.MatchString(l.Command[0]):
		return errors.New("the command sets a variable: set it in launcher-environment.json")
	case slices.ContainsFunc(l.Command, func(word string) bool { return strings.ContainsRune(word, 0) }):
		return errors.New("the command holds a NUL byte")
	}
	return nil
}

// Merge lists declared launchers after the discovered ones, replacing any with the same name.
func Merge(discovered []proto.Launcher, declared []Launcher) []proto.Launcher {
	names := make(map[string]bool, len(declared))
	for _, d := range declared {
		names[d.Name] = true
	}
	list := slices.DeleteFunc(slices.Clone(discovered), func(l proto.Launcher) bool { return names[l.Name] })
	for _, d := range declared {
		list = append(list, proto.Launcher{Name: d.Name, Agent: d.Agent(), Source: "path", Model: d.Model,
			DisplayName: d.DisplayName, PromptOptional: true})
	}
	return list
}
