package eval

import (
	"bytes"
	"cmp"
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

// builtinPrefix starts the ids of Persona's own rules.
const builtinPrefix = "builtin/"

// inboxKeys are the Inbox match keys of InboxReceived, as its errors name them.
const inboxKeys = "sources, adapter_ids, channel_kinds, conversations, senders, addressed_to, kinds, tiers, time_windows, title_regex, text_regex"

// Templates are the rules Persona ships, each off: the owner turns one on by keeping it under its id.
func Templates() []hookwire.RuleConfig {
	// The GitHub connector names a sender by its login, a newest move by a bot with " (bot)" after it: a person's move
	// on a Dependabot pull request has the person as its sender, and comes in.
	return []hookwire.RuleConfig{{
		ID: builtinPrefix + "fold-dependabot", Event: hookwire.InboxReceived, Enabled: new(false),
		Match: hookwire.Matcher{Sources: []string{"github"}, Senders: []string{"dependabot[bot]", "dependabot[bot] (bot)"}},
		Handler: hookwire.HandlerConfig{Type: hookwire.Declarative, Decision: hookwire.Decision{Action: hookwire.TransformPayload,
			TransformPayload: json.RawMessage(`{"archive":true,"note":"Dependabot"}`)}},
	}}
}

// shipped says whether rule is the template of its id, whatever its switch.
func shipped(rule hookwire.RuleConfig) bool {
	written := func(r hookwire.RuleConfig) string {
		r.Enabled = nil
		if r.Mode == hookwire.ModeGate {
			r.Mode = ""
		}
		raw, _ := json.Marshal(r)
		var v any
		_ = json.Unmarshal(raw, &v) // its keys in one order, a transform's too
		raw, _ = json.Marshal(v)
		return string(raw)
	}
	return slices.ContainsFunc(Templates(), func(t hookwire.RuleConfig) bool { return written(t) == written(rule) })
}

// CheckEvent refuses a rule that says what its event cannot mean. An Inbox or a channel match key belongs to those
// events alone: an older computer drops a key it does not know, and would then run the rule on every call of another
// event. A channel rule is held to checkChannel. InboxReceived gates are declarative and run on the item's way in;
// observe rules plan work for the Inbox runner.
func CheckEvent(rule hookwire.RuleConfig) error {
	h := rule.Handler
	if rule.Event != hookwire.InboxReceived || !rule.Observes() {
		if rule.Coalesce != nil || rule.Limits != nil || h.Type == hookwire.Agent || h.Target != nil || h.Settle != "" {
			return errors.New("coalesce, limits and agent delivery require InboxReceived observe mode")
		}
	}
	if rule.Event.A2A() {
		return checkA2A(rule)
	}
	if key := a2aKey(rule.Match); key != "" {
		return fmt.Errorf("match.%s is a key of %s and %s alone", key, hookwire.A2ASend, hookwire.A2AReceived)
	}
	if rule.Event.Channel() {
		return checkChannel(rule)
	}
	if rule.Event != hookwire.InboxReceived {
		if key := inboxKey(rule.Match); key != "" {
			return fmt.Errorf("match.%s is not a key of %s", key, rule.Event)
		}
		return checkWatched(rule)
	}
	switch {
	case rule.ID == "":
		return errors.New("an InboxReceived rule has an id: its filings are recorded under it")
	case strings.HasPrefix(rule.ID, builtinPrefix) && !shipped(rule):
		return errors.New("a built-in rule is only turned on or off: copy it under another id to change it")
	}
	if key := toolKey(rule.Match); key != "" {
		return fmt.Errorf("match.%s is not a key of InboxReceived, whose keys are %s and any", key, inboxKeys)
	}
	if rule.Observes() {
		return checkInboxObserve(rule)
	}
	switch {
	case h.Type != hookwire.Declarative || len(h.Command) > 0 || h.URL != "" || h.SecretRef != "" || h.ExtensionID != "" ||
		h.ContributionID != "" || h.Method != "":
		return errors.New("an InboxReceived rule is declarative: it may not run a command or call a URL or an extension")
	case len(h.InjectContext) > 0 || len(h.EmitMessages) > 0:
		return errors.New("an InboxReceived rule adds no text: its action is pass or transform_payload")
	}
	if !narrows(rule.Match) {
		return fmt.Errorf("match needs one of %s leaving something out: a rule may not take every item", inboxKeys)
	}
	switch {
	case h.Action == hookwire.TransformPayload:
		return checkFiling(h.TransformPayload)
	case h.Action != hookwire.Pass:
		return fmt.Errorf("an InboxReceived rule's action is pass or transform_payload, not %q", h.Action)
	case h.TransformPayload != nil:
		return errors.New("a pass changes nothing: transform_payload goes with action transform_payload")
	}
	return nil
}

func checkInboxObserve(rule hookwire.RuleConfig) error {
	m, h := rule.Match, rule.Handler
	switch {
	case len(m.Sources)+len(m.AdapterIds) == 0 || emptyList(m) ||
		slices.ContainsFunc(m.Sources, blank) || slices.ContainsFunc(m.AdapterIds, blank):
		return errors.New("an InboxReceived observe rule needs non-empty match.sources or match.adapter_ids")
	case h.Type == hookwire.Declarative:
		return errors.New("an InboxReceived observe handler is agent, command, http or extension")
	case h.Type == hookwire.Command && (len(h.Command) == 0 || !filepath.IsAbs(h.Command[0])):
		return errors.New("an InboxReceived observe command requires an absolute program path")
	case h.Type != hookwire.Agent && (h.Target != nil || h.Settle != ""):
		return errors.New("target and settle belong to the agent handler")
	case h.Type != hookwire.HTTP && h.SecretRef != "":
		return errors.New("secret_ref belongs to the http handler")
	}
	if c := rule.Coalesce; c != nil {
		if !slices.Contains([]string{"thread", "conversation", "source", "rule"}, c.By) {
			return errors.New("coalesce.by is thread, conversation, source or rule")
		}
		if (c.Cron == "") == (c.WindowMS == 0) || c.WindowMS != 0 && (c.WindowMS < 1000 || c.WindowMS > 3600000) {
			return errors.New("coalesce requires either cron or window_ms from 1000 to 3600000")
		}
		cap := 20
		if c.Cron != "" {
			cap = 50
		}
		if c.MaxBatch < 0 || c.MaxBatch > cap {
			return fmt.Errorf("coalesce.max_batch is at most %d", cap)
		}
	}
	if l := rule.Limits; l != nil && (l.MaxRunsPerHour < 0 || l.MaxConcurrent < 0) {
		return errors.New("limits must be positive when specified")
	}
	return nil
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func checkCoalesceKeys(raw json.RawMessage) error {
	var doc struct {
		Coalesce struct {
			Window json.RawMessage `json:"window_ms"`
			Cron   json.RawMessage `json:"cron"`
		} `json:"coalesce"`
	}
	_ = json.Unmarshal(raw, &doc) // The rule has already been decoded.
	if doc.Coalesce.Window != nil && doc.Coalesce.Cron != nil {
		return errors.New("coalesce.window_ms and coalesce.cron are mutually exclusive")
	}
	return nil
}

// checkChannel: a rule of ChannelReceived or ChannelSend takes messages by channel_ids, channel_kinds, text_regex and
// any. A declarative one passes or denies them: a rewrite is a handler's, which is shown the message, and a channel
// message cannot wait for a card.
func checkChannel(rule hookwire.RuleConfig) error {
	other := bare(rule.Match)
	if key := cmp.Or(inboxKey(other), toolKey(other)); key != "" {
		return fmt.Errorf("match.%s is not a key of %s, whose keys are channel_ids, channel_kinds, text_regex and any", key, rule.Event)
	}
	h := rule.Handler
	switch {
	case h.Type != hookwire.Declarative:
		return nil
	case h.Action != hookwire.Pass && h.Action != hookwire.Deny:
		return fmt.Errorf("a declarative %s rule's action is pass or deny, not %q", rule.Event, h.Action)
	case h.TransformPayload != nil || len(h.InjectContext) > 0 || len(h.EmitMessages) > 0:
		return fmt.Errorf("a declarative %s rule changes and adds nothing: a command, http or extension handler rewrites", rule.Event)
	}
	return nil
}

// bare is m without the keys a channel message is taken by, in every branch: what is left it has nothing for.
func bare(m hookwire.Matcher) hookwire.Matcher {
	m.ChannelIds, m.ChannelKinds, m.TextRegex = nil, nil, ""
	m.Any = slices.Clone(m.Any)
	for i := range m.Any {
		m.Any[i] = bare(m.Any[i])
	}
	return m
}

func inboxTier(tier string) bool { return tier == "action" || tier == "fyi" || tier == "noise" }
func checkFiling(raw json.RawMessage) error {
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil || keys == nil {
		return errors.New("transform_payload is a JSON object")
	}
	for key := range keys {
		if key != "archive" && key != "tier" && key != "note" && key != "cooldown_ms" {
			return fmt.Errorf("transform_payload takes archive, tier, note and cooldown_ms, not %q", key)
		}
	}
	var filing hookwire.InboxFiling
	if err := json.Unmarshal(raw, &filing); err != nil {
		return fmt.Errorf("transform_payload: %w", err)
	}
	if _, named := keys["tier"]; named && !inboxTier(filing.Tier) {
		return errors.New("transform_payload: tier is action, fyi or noise")
	}
	if _, named := keys["cooldown_ms"]; named && (filing.CooldownMS < 1 || filing.CooldownMS > 86400000 || filing.Archive) {
		return errors.New("cooldown_ms is 1 to 86400000 and cannot accompany an unconditional archive")
	}
	return nil
}

// a2aKeys are the match keys of A2ASend and A2AReceived, as their errors name them.
const a2aKeys = "peer_kinds, peer_ids, intents, text_regex, roles, harnesses, cwd_globs"

// checkA2A: a rule of A2ASend or A2AReceived takes an exchange by a2aKeys and any. A gate of A2AReceived names
// peer_kinds ["external"]: what arrives between the owner's own sessions is only observed. A declarative rule passes,
// denies or, on A2ASend, asks: a rewrite is a handler's, which is shown the words.
func checkA2A(rule hookwire.RuleConfig) error {
	other := withoutA2AKeys(rule.Match)
	if key := cmp.Or(inboxKey(other), toolKey(other)); key != "" {
		return fmt.Errorf("match.%s is not a key of %s, whose keys are %s and any", key, rule.Event, a2aKeys)
	}
	if kind, found := unknownPeerKind(rule.Match); found {
		return fmt.Errorf("match.peer_kinds is internal or external, not %q", kind)
	}
	if rule.Observes() {
		return nil
	}
	if rule.Event == hookwire.A2AReceived && !externalOnly(rule.Match) {
		return errors.New(`a gate of A2AReceived names match.peer_kinds ["external"]: what arrives between the owner's ` +
			`own sessions is only observed (mode "observe")`)
	}
	h := rule.Handler
	if h.Type != hookwire.Declarative {
		return nil
	}
	if h.TransformPayload != nil || len(h.InjectContext) > 0 || len(h.EmitMessages) > 0 {
		return fmt.Errorf("a declarative %s rule changes and adds nothing: a command, http or extension handler rewrites the text", rule.Event)
	}
	return validateDecision(rule.Event, h.Decision)
}

// a2aKey names a match key m has, in any branch, that only A2ASend and A2AReceived take, "" for none. text_regex is
// an Inbox key too.
func a2aKey(m hookwire.Matcher) string {
	switch {
	case m.PeerKinds != nil:
		return "peer_kinds"
	case m.PeerIds != nil:
		return "peer_ids"
	case m.Intents != nil:
		return "intents"
	}
	for _, branch := range m.Any {
		if key := a2aKey(branch); key != "" {
			return key
		}
	}
	return ""
}

// withoutA2AKeys is m without the keys an exchange is taken by, in every branch: what is left it has nothing for.
func withoutA2AKeys(m hookwire.Matcher) hookwire.Matcher {
	m.PeerKinds, m.PeerIds, m.Intents, m.TextRegex = nil, nil, nil, ""
	m.Roles, m.Harnesses, m.CwdGlobs = nil, nil, nil
	m.Any = slices.Clone(m.Any)
	for i := range m.Any {
		m.Any[i] = withoutA2AKeys(m.Any[i])
	}
	return m
}

func unknownPeerKind(m hookwire.Matcher) (string, bool) {
	for _, kind := range m.PeerKinds {
		if kind != hookwire.PeerInternal && kind != hookwire.PeerExternal {
			return kind, true
		}
	}
	for _, branch := range m.Any {
		if kind, found := unknownPeerKind(branch); found {
			return kind, true
		}
	}
	return "", false
}

// externalOnly: m takes nothing but an exchange with a registered Agent.
func externalOnly(m hookwire.Matcher) bool {
	if len(m.PeerKinds) > 0 && !slices.ContainsFunc(m.PeerKinds, func(k string) bool { return k != hookwire.PeerExternal }) {
		return true
	}
	return len(m.Any) > 0 && !slices.ContainsFunc(m.Any, func(b hookwire.Matcher) bool { return !externalOnly(b) })
}

// inboxKey names a match key m has, in any branch, that only InboxReceived or the channel events take, "" for none.
func inboxKey(m hookwire.Matcher) string {
	switch {
	case m.ChannelIds != nil:
		return "channel_ids"
	case m.Sources != nil:
		return "sources"
	case m.AdapterIds != nil:
		return "adapter_ids"
	case m.ChannelKinds != nil:
		return "channel_kinds"
	case m.Conversations != nil:
		return "conversations"
	case m.Senders != nil:
		return "senders"
	case m.AddressedTo != nil:
		return "addressed_to"
	case m.Tiers != nil:
		return "tiers"
	case m.TimeWindows != nil:
		return "time_windows"
	case m.Kinds != nil:
		return "kinds"
	case m.TitleRegex != "":
		return "title_regex"
	case m.TextRegex != "":
		return "text_regex"
	}
	for _, branch := range m.Any {
		if key := inboxKey(branch); key != "" {
			return key
		}
	}
	return ""
}

// toolKey names a match key m has, in any branch, that an InboxReceived item has nothing for, "" for none.
func toolKey(m hookwire.Matcher) string {
	switch {
	case m.ChannelIds != nil:
		return "channel_ids"
	case m.Roles != nil:
		return "roles"
	case m.Harnesses != nil:
		return "harnesses"
	case m.ToolKinds != nil:
		return "tool_kinds"
	case m.ToolNames != nil:
		return "tool_names"
	case m.CommandRegex != "":
		return "command_regex"
	case m.CwdGlobs != nil:
		return "cwd_globs"
	case m.PathGlobs != nil:
		return "path_globs"
	case m.SignalKinds != nil:
		return "signal_kinds"
	}
	for _, branch := range m.Any {
		if key := toolKey(branch); key != "" {
			return key
		}
	}
	return ""
}

// Check the whole predicate including any. Even complementary branches must
// leave some tier and minute out when no source, sender or text is needed.
func narrows(m hookwire.Matcher) bool {
	match, err := compileMatcher(m)
	if err != nil {
		return true
	} // the compiler reports the invalid key
	if match == nil {
		return false
	}
	for _, tier := range []string{"action", "fyi", "noise"} {
		for minute := range 24 * 60 {
			if !match(hookwire.SessionContext{}, matchPayload{InboxPayload: InboxPayload{Tier: tier, minute: minute}}) {
				return true
			}
		}
	}
	return false
}

// DecodeRule reads one rule of a hooks file or of the store. A match key, a mode or a value nobody knows is an error:
// read on, the rule would reach further than it says, and so is what its event cannot mean (CheckEvent). Another unknown
// key is returned apart, for the log.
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
	if err := CheckEvent(rule); err != nil {
		return rule, nil, err
	}
	unknown = strictly(raw, &hookwire.RuleConfig{})
	if rule.Event == hookwire.InboxReceived && rule.Observes() {
		if unknown != nil {
			return rule, nil, unknown
		}
		if err := checkHandler(rule); err != nil {
			return rule, nil, err
		}
		if rule.Coalesce != nil {
			return rule, nil, checkCoalesceKeys(raw)
		}
	}
	return rule, unknown, nil
}

func knownMode(mode hookwire.Mode) bool {
	return mode == "" || mode == hookwire.ModeGate || mode == hookwire.ModeObserve
}

// checkWatched: a rule of an event that only watches (hookwire.Event.ObserveOnly) may not say it decides or adds text.
func checkWatched(rule hookwire.RuleConfig) error {
	h := rule.Handler
	switch {
	case !rule.Event.ObserveOnly():
		return nil
	case rule.Mode == hookwire.ModeGate:
		return fmt.Errorf("%s only watches: leave mode out or set it to observe", rule.Event)
	case h.Type == hookwire.Declarative && (h.Action != hookwire.Pass && h.Action != hookwire.EmitMessages ||
		len(h.InjectContext) > 0 || h.TransformPayload != nil):
		return fmt.Errorf("%s only watches: a declarative rule's action is pass or emit_messages", rule.Event)
	}
	return nil
}

// ruleID is the id of a rule kept by the store: extension rules alone have a slash.
var ruleID = lazyre.New(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func validRuleID(rule hookwire.RuleConfig) bool {
	if ruleID.MatchString(rule.ID) {
		return true
	}
	if rule.Event != hookwire.InboxReceived {
		return false
	}
	ns, name, ok := strings.Cut(rule.ID, "/")
	return ok && ruleID.MatchString(ns) && ruleID.MatchString(name) && (ns == "builtin" || rule.Observes())
}

// CheckRule reads a rule the owner is asked to approve: every key is known and the evaluator runs all of it as written.
func CheckRule(raw json.RawMessage) (hookwire.RuleConfig, error) {
	var rule hookwire.RuleConfig
	if err := strictly(raw, &rule); err != nil {
		return rule, err
	}
	switch {
	// A built-in rule's id is InboxReceived's alone, and CheckEvent holds such a rule to its template.
	case !validRuleID(rule):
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
	if err := CheckEvent(rule); err != nil {
		return rule, fmt.Errorf("%s: %w", rule.ID, err)
	}
	if rule.Coalesce != nil {
		if err := checkCoalesceKeys(raw); err != nil {
			return rule, fmt.Errorf("%s: %w", rule.ID, err)
		}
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
	case hookwire.Agent:
		t := h.Target
		switch {
		case t == nil || t.Kind != "main" && t.Kind != "agent":
			return errors.New("an InboxReceived agent target.kind is main or agent")
		case t.Kind == "main":
			if *t != (hookwire.AgentTargetConfig{Kind: "main"}) {
				return errors.New("a main target takes only kind")
			}
		case blank(t.Machine) || !filepath.IsAbs(t.Cwd) || blank(t.Title) || strings.ContainsAny(t.Title, "\r\n"):
			return errors.New("an agent target needs machine, absolute cwd and a single-line title")
		case t.Role != "" && t.Role != "worker" && t.Role != "read_only":
			return errors.New("target.role is worker or read_only")
		case t.ReuseKey != "" && blank(t.ReuseKey):
			return errors.New("target.reuse_key cannot be blank")
		}
		if h.Settle != "" && h.Settle != "handled" {
			return errors.New("agent settle is empty or handled")
		}
		if len(h.Command) > 0 || h.URL != "" || h.ExtensionID != "" || h.ContributionID != "" || h.Method != "" {
			return errors.New("an agent handler takes no other handler settings")
		}
	default:
		return fmt.Errorf("unknown handler type %q", h.Type)
	}
	return nil
}

// emptyList: a list of m or of a branch is there but empty.
func emptyList(m hookwire.Matcher) bool {
	for _, list := range [][]string{m.Roles, m.Harnesses, m.ToolKinds, m.ToolNames, m.SignalKinds, m.CwdGlobs, m.PathGlobs,
		m.Sources, m.AdapterIds, m.ChannelKinds, m.Conversations, m.Senders, m.AddressedTo, m.Kinds, m.Tiers, m.TimeWindows, m.ChannelIds,
		m.PeerKinds, m.PeerIds, m.Intents} {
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
