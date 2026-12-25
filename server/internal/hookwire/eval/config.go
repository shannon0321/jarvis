package eval

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

const maxConfigBytes = 256 << 10

type config struct {
	Version           int               `json:"version"`
	Hooks             []json.RawMessage `json:"hooks"`
	TrustedWorkspaces []string          `json:"trusted_workspaces"`
}

func (e *Engine) logConfig(name string, err error) {
	if !errors.Is(err, fs.ErrNotExist) {
		e.deps.Logf("hooks: %s: %v", name, err)
	}
}

// readConfig reads the hooks file name in root: its rules that can run as written and its trusted workspaces.
func (e *Engine) readConfig(root *os.Root, name string) ([]hookwire.RuleConfig, []string) {
	stat, err := root.Lstat(name)
	if err != nil {
		e.logConfig(name, err)
		return nil, nil
	}
	if !stat.Mode().IsRegular() {
		return nil, nil
	}
	f, err := root.Open(name)
	if err != nil {
		e.logConfig(name, err)
		return nil, nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	var c config
	switch {
	case err != nil:
	case len(raw) > maxConfigBytes:
		err = errors.New("hook configuration is too large")
	default:
		err = json.Unmarshal(raw, &c)
		if err == nil && c.Version != 1 {
			err = errors.New("unsupported hook configuration version")
		}
	}
	if err != nil {
		e.logConfig(name, err)
		return nil, nil
	}
	if unknown := strictly(raw, &config{}); unknown != nil {
		e.logConfig(name, unknown) // most likely a misspelled key: the rest of the file still applies
	}
	var rules []hookwire.RuleConfig
	for _, item := range c.Hooks {
		rule, unknown, err := DecodeRule(item)
		switch {
		case err != nil:
			e.deps.Logf("hooks: %s: rule %q is off: %v", name, rule.ID, err)
			continue
		case unknown != nil:
			e.logConfig(name, unknown)
		}
		rules = append(rules, rule)
	}
	return rules, c.TrustedWorkspaces
}

func strictly(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

// DecodeRule reads one rule of a hooks file or of the store. A match key, a mode or a value nobody knows is an error:
// read on, the rule would reach further than it says. Another unknown key is returned apart, for the log.
func DecodeRule(raw json.RawMessage) (rule hookwire.RuleConfig, unknown, err error) {
	if err := json.Unmarshal(raw, &rule); err != nil {
		return rule, nil, err
	}
	var written struct {
		Match json.RawMessage `json:"match"`
	}
	_ = json.Unmarshal(raw, &written)
	if match := bytes.TrimSpace(written.Match); len(match) > 0 {
		if err := strictly(match, &hookwire.Matcher{}); err != nil {
			return rule, nil, fmt.Errorf("match: %w", err)
		}
	}
	if !knownMode(rule.Mode) {
		return rule, nil, fmt.Errorf("unknown mode %q", rule.Mode)
	}
	return rule, strictly(raw, &hookwire.RuleConfig{}), nil
}

func knownMode(mode hookwire.Mode) bool {
	return mode == "" || mode == hookwire.ModeGate || mode == hookwire.ModeObserve
}

// ruleID is the id of a rule kept by the store: extension rules alone have a slash.
var ruleID = lazyre.New(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// CheckRule reads a rule the owner is asked to approve: every key is known and the evaluator runs all of it as written.
func CheckRule(raw json.RawMessage) (hookwire.RuleConfig, error) {
	var rule hookwire.RuleConfig
	if err := strictly(raw, &rule); err != nil {
		return rule, err
	}
	switch {
	case !ruleID.MatchString(rule.ID):
		return rule, fmt.Errorf("id %q: up to 64 of a-z, 0-9, '.', '_' and '-', a letter or digit first", rule.ID)
	case rule.Event.Plane() == "":
		return rule, fmt.Errorf("%s: unknown event %q", rule.ID, rule.Event)
	case !knownMode(rule.Mode):
		return rule, fmt.Errorf("%s: mode is gate or observe", rule.ID)
	case emptyList(rule.Match):
		return rule, fmt.Errorf("%s: an empty list in match would match everything: leave the key out", rule.ID)
	}
	if _, err := compileMatcher(rule.Match); err != nil {
		return rule, fmt.Errorf("%s: %w", rule.ID, err)
	}
	if err := checkHandler(rule); err != nil {
		return rule, fmt.Errorf("%s: %w", rule.ID, err)
	}
	return rule, nil
}

func checkHandler(rule hookwire.RuleConfig) error {
	h := rule.Handler
	declarative := h.Decision.Action != "" || h.Reason != "" || h.TransformPayload != nil || h.InjectContext != nil || h.EmitMessages != nil
	if h.Type != hookwire.Declarative && declarative {
		return fmt.Errorf("handler %q decides by its answer: action and the other decision keys are for a declarative one", h.Type)
	}
	if h.TimeoutMS < 0 || h.TimeoutMS > int(maxHandlerTimeout.Milliseconds()) {
		return fmt.Errorf("timeout_ms is at most %d", maxHandlerTimeout.Milliseconds())
	}
	if !slices.Contains([]hookwire.FailurePolicy{"", hookwire.FailOpen, hookwire.FailClosed, hookwire.FailAskOwner}, h.FailurePolicy) {
		return errors.New("failure_policy is fail_open, fail_closed or ask_owner")
	}
	switch h.Type {
	case hookwire.Declarative:
		if len(h.Command) > 0 || h.URL != "" || h.ExtensionID != "" || h.ContributionID != "" || h.Method != "" || h.SecretRef != "" {
			return errors.New("a declarative handler runs nothing")
		}
		if err := validateDecision(rule.Event, h.Decision); err != nil {
			return err
		}
		var rewritten map[string]json.RawMessage
		if h.Action == hookwire.TransformPayload && json.Unmarshal(h.TransformPayload, &rewritten) != nil {
			return errors.New("transform_payload is a JSON object")
		}
		if rule.Mode == hookwire.ModeObserve && h.Action != hookwire.Pass && h.Action != hookwire.EmitMessages {
			return errors.New("an observe rule decides nothing: its action is pass or emit_messages")
		}
	case hookwire.Command:
		if len(h.Command) == 0 || strings.TrimSpace(h.Command[0]) == "" || h.URL != "" || h.ExtensionID != "" {
			return errors.New("a command handler takes a command, its program first")
		}
		// Anything else is looked for in the folder a call comes from, where whoever wrote that folder names the program.
		if program := h.Command[0]; !fullPath(program) && (strings.ContainsAny(program, `/\`) || strings.HasPrefix(program, "~")) {
			return fmt.Errorf("command %q: name the program by its full path, or by a name found on PATH", program)
		}
	case hookwire.HTTP:
		at, err := url.Parse(h.URL)
		if err != nil || at.Host == "" || at.User != nil || at.Scheme != "https" && at.Scheme != "http" || len(h.Command) > 0 {
			return errors.New("an http handler takes an http or https url without user info")
		}
		if h.SecretRef != "" {
			return errors.New("secret_ref: the store has no signing secrets yet, so this hook could not sign its requests")
		}
	case hookwire.Extension:
		if h.ExtensionID == "" || len(h.Command) > 0 || h.URL != "" {
			return errors.New("an extension handler names its extension_id")
		}
	default:
		return fmt.Errorf("unknown handler type %q", h.Type)
	}
	return nil
}

// emptyList: a list of m or of a branch is there but empty.
func emptyList(m hookwire.Matcher) bool {
	for _, list := range [][]string{m.Roles, m.Harnesses, m.ToolKinds, m.ToolNames, m.SignalKinds, m.CwdGlobs, m.PathGlobs} {
		if list != nil && len(list) == 0 {
			return true
		}
	}
	return m.Any != nil && len(m.Any) == 0 || slices.ContainsFunc(m.Any, emptyList)
}

// absolute are the physical directories of dirs: a trusted workspace is an exact one, even when it shares the same Git
// common directory.
func absolute(dirs []string) []string {
	var out []string
	for _, dir := range dirs {
		if filepath.IsAbs(dir) {
			if physical, err := filepath.EvalSymlinks(dir); err == nil {
				out = append(out, physical)
			}
		}
	}
	return out
}
