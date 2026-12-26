package wiring

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// HookEvents are the events a hook can be declared on.
var HookEvents = []hookwire.Event{hookwire.SessionStart, hookwire.UserInputSubmit, hookwire.TurnStart,
	hookwire.PreCompact, hookwire.NodeUpgrade,
	hookwire.PreToolCall, hookwire.PostToolCall, hookwire.InteractionRequested, hookwire.TurnEnd, hookwire.SessionIdle,
	hookwire.TaskPlanned, hookwire.TaskSignalRaised, hookwire.TaskReviewed, hookwire.OwnerEscalated,
	hookwire.ChannelReceived, hookwire.ChannelSend}

// maxHookFile is the most the hooks read of one of their files.
const maxHookFile = 256 << 10

// FileRules are the rules of the manager's own hook files, dir/*.json, as the hooks read them; a file they would not
// read is told in the error and left out. Their declarations are what is read: nothing is run or trusted here.
func FileRules(dir string) ([]Rule, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var out []Rule
	var skipped []error
	for _, f := range files {
		if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		rules, err := readHookFile(root, f.Name())
		if err != nil {
			skipped = append(skipped, fmt.Errorf("hooks/%s: %w", f.Name(), err))
			continue
		}
		for _, r := range rules {
			out = append(out, Rule{Config: r, From: FromFile, Origin: "hooks/" + f.Name()})
		}
	}
	return out, errors.Join(skipped...)
}

func readHookFile(root *os.Root, name string) ([]hookwire.RuleConfig, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxHookFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxHookFile {
		return nil, errors.New("too large")
	}
	var c struct {
		Version int                   `json:"version"`
		Hooks   []hookwire.RuleConfig `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if c.Version != 1 {
		return nil, errors.New("unsupported version")
	}
	return c.Hooks, nil
}
