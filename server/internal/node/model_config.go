package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// modelExecution is non-secret per-turn execution metadata supplied by the hub.
type modelExecution struct {
	ContextBinding *proto.LaunchBinding `json:",omitempty"`
	Source         modelhttp.Source     `json:"ModelSource,omitzero"`

	Strict bool `json:",omitempty"` // scheduled execution never substitutes another model or agent
	Model  string
	Effort string
	// Speed is a one-shot Agent start choice, resolved only against the actual terminal dispatch. FastMode is the
	// Claude Code form. Neither is kept as process state or included in the execution fingerprint.
	Speed    string `json:"-"`
	FastMode bool   `json:"-"`
	// ServiceTier is a one-shot native speed request for a new Codex conversation or Agent start. It is consumed before
	// the first turn, never kept as process state or included in the execution fingerprint.
	ServiceTier        string `json:"-"`
	UseEffort          bool
	Fingerprint        string
	ResumeChoice       bool  `json:"-"` // An explicit Agent send selection, unlike an ordinary resume's inherited settings.
	CreateDir          bool  `json:"-"` // Explicit single-level directory creation for a new session; never persisted.
	FirstInputDeferred bool  `json:"-"`
	Ultracode          *bool `json:"-"` // explicit TUI start request; never a default or execution fingerprint
	// PlanThen: the permission mode a start in plan mode goes on in once its plan is approved (planthen.go); never
	// part of a fingerprint.
	PlanThen string `json:"-"`
	// Runtime preserves an external request's raw value for admission only. Ordinary conversations always use the CLI.
	Runtime string `json:"-"`
	// StartupContext belongs to the current external send only and is cleared before recording a process model.
	StartupContext context.Context `json:"-"`
	IsMain         bool            `json:",omitempty"`
	// FollowsSetting: a leader conversation the manager sends with the main chat's model
	// setting (#7824). With IsMain it identifies conversations that must keep their configured model;
	// worker Agent conversations have neither flag.
	FollowsSetting bool   `json:",omitempty"`
	ConfigDir      string `json:"-"` // a conversation's directory, not its model; retained across process restarts
	// MainCompactWindow: the compaction window the manager holds the main conversation to (assistant.main_compact_window,
	// #7314), sent with is_main; 0 (another conversation, a launcher Persona does not manage, an older manager, the
	// setting at 0) leaves the launcher's (assistantCompactionPolicy). Omitted when 0, so a fingerprint from before it
	// stays the same.
	MainCompactWindow  int `json:",omitempty"`
	idleReleaseMinutes int // delivery policy, independent of the launch fingerprint
	// Origin records the source of a conversation.
	Origin string `json:",omitempty"`
	// OriginKnown distinguishes a manager's explicit ordinary (empty-origin) decision from a pre-upgrade record whose
	// origin is unknown. It is likewise authorization metadata and never changes the execution fingerprint.
	OriginKnown bool `json:"-"`
	// OriginDecisionRequired marks the RPC and autonomous-resume entries that must fail closed on a legacy unknown
	// origin. Trusted in-process model plumbing may carry an existing execution without setting this per-entry gate.
	OriginDecisionRequired bool `json:"-"`
	// Public: this message answers in someone else's chat. Per message, never persisted or included in the execution
	// fingerprint; assistantSend leaves owner notices and recovery out of this input.
	Public bool `json:"-"`
	// Interject: a message this one carries, sent while the conversation answers, moves its foreground work to the
	// background (assistant_interject.go). Per message, never part of the fingerprint.
	Interject bool `json:"-"`
	// NewModelChoice classifies this request against the previous recovery chain. It is per-turn provenance, never
	// persisted or included in the execution fingerprint, and is committed only when the input is delivered.
	NewModelChoice bool `json:"-"`
	// External is a manager-resolved, explicit main-chat pick. Nil preserves older fingerprints.
	External *proto.ExternalExecution `json:",omitempty"`
	// Goal: a /goal typed after the first message of a new Claude Code or Codex start is in (startgoal.go,
	// codex_start_goal.go). Per start, never part of a fingerprint, never kept for a resume.
	Goal string `json:"-"`
	// InPane is session.start's in_pane: a failed start's kept tab to start in (startremedy.go).
	InPane string `json:"-"`
	// taskSpace carries task placement into an asynchronous start; it is not execution or model state.
	taskSpace *taskSpace `json:"-"`
}

// checkExecution is what every start checks of m before anything runs: its model, and its effort by what launcher takes
// as a launcher of kind. A start dispatched to one CLI never gets another's level by the launcher's name.
func (n *Node) checkExecution(ctx context.Context, launcher, kind string, m modelExecution) error {
	if err := m.checkModel(); err != nil {
		return err
	}
	return n.validLauncherModes(ctx, launcher, kind, "", m.Effort)
}

// checkModel refuses a model that is not a model id (proto.ValidModelID, #1644); the error's text is what the manager
// reads as a refused request (assistant startRequestErr), so it stays "invalid model".
func (m modelExecution) checkModel() error {
	if m.Model != "" && !proto.ValidModelID(m.Model) {
		return errors.New("invalid model")
	}
	return nil
}

// executionFingerprint also detects a managed provider changed before the next turn (any of its fields, the #2455 ones
// included): another process, resumed on the same conversation.
func (n *Node) executionFingerprint(launcher string, m modelExecution) string {
	m.Origin = ""
	m.Source.Session = "" // assigned once by the runtime; it cannot change the process role
	raw, _ := json.Marshal(m)
	if hosts := os.Getenv(modelhttp.SourceHostsEnv); hosts != "" {
		raw = append(raw, []byte(hosts)...)
	}
	if l, ok := n.managedCatalog(launcher); ok { // as named: the same before and after a withheld one's pull (its Rev)
		v, _ := json.Marshal(l)
		raw = append(raw, v...)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// codexProcessFingerprint hashes only the process-level execution parameters for a Codex app-server.
// Per-turn model and effort selections travel on turn/start and do not require killing and respawning.
func (n *Node) codexProcessFingerprint(launcher string, m modelExecution) string {
	m.Model = ""
	m.Effort = ""
	m.UseEffort = false
	m.Fingerprint = ""
	m.FollowsSetting = false
	return n.executionFingerprint(launcher, m)
}

// codexCanUpdateInPlace reports whether a live app-server assistant process can adopt execution's per-turn model
// and effort on the next turn/start without restarting the process.
func (n *Node) codexCanUpdateInPlace(p *assistantProc, launcher string, execution modelExecution) bool {
	if p == nil || !p.alive() || p.cx == nil || p.launcher != launcher || proto.IsExternalLauncher(launcher) {
		return false
	}
	p.mu.Lock()
	prev := p.model
	procFP := p.processFingerprint
	cwd := p.cwd
	p.mu.Unlock()
	// Compare against the immutable spawn-time process fingerprint so composer effort updates
	// (modes.go) never drift it while provider/env/binding changes still force a restart.
	if procFP == "" || procFP != n.codexProcessFingerprint(launcher, execution) {
		return false
	}
	// Clearing an explicit model back to the launcher default restarts so the thread does not keep the old model.
	if execution.Model == "" && prev.Model != "" {
		return false
	}
	// Clearing an explicit effort back to ""/"auto" restarts because turn/start omits effort on auto,
	// which would otherwise leave the previous explicit effort sticky on the Codex thread.
	p.cx.mu.Lock()
	appliedEffort := p.cx.appliedEffort
	p.cx.mu.Unlock()
	isExplicitEffort := func(e string) bool { return e != "" && e != effortAuto }
	nextEffort := execution.Effort
	if !execution.UseEffort && nextEffort == "" {
		_, nextEffort = n.modesOf(p.id)
	}
	if (isExplicitEffort(prev.Effort) || isExplicitEffort(appliedEffort)) && !isExplicitEffort(nextEffort) {
		return false
	}
	if prev.Model != execution.Model {
		prevLimit := n.assistantCompactionPolicy(launcher, cwd, "", prev).codexLimit()
		nextLimit := n.assistantCompactionPolicy(launcher, cwd, "", execution).codexLimit()
		if prevLimit != nextLimit {
			return false
		}
	}
	return true
}

func executionOption(options []modelExecution) modelExecution {
	if len(options) > 0 {
		return options[0]
	}
	return modelExecution{}
}

// assistantModel is the launcher and model the hub runs conversation id's next message on (as a message from the phone
// would be), for a message the node sends it by itself. Started on the model it last ran, the conversation's next message
// from the phone would need another process (#1554). Nothing when the hub can't say (an older hub): the conversation's own.
func (n *Node) assistantModel(ctx context.Context, id string) (string, modelExecution) {
	launcher, execution, _ := n.assistantModelDecision(ctx, id)
	return launcher, execution
}

// assistantModelDecision also re-attests origin for background-task recovery. Its boolean says whether the hub answered
// at all. Only the manager's explicit origin_known attests an ordinary empty origin: a successful empty response, an older
// hub and an unavailable answer all leave a pre-upgrade record unknown and must not start it with ordinary tools.
func (n *Node) assistantModelDecision(ctx context.Context, id string) (string, modelExecution, bool) {
	var res struct {
		Source           modelhttp.Source         `json:"model_source"`
		Launcher         string                   `json:"launcher"`
		Model            string                   `json:"model"`
		Effort           string                   `json:"effort"`
		ModelFingerprint string                   `json:"model_fingerprint"`
		Runtime          string                   `json:"runtime"`
		IsMain           bool                     `json:"is_main"`
		MainCompact      int                      `json:"main_compact_window"`
		External         *proto.ExternalExecution `json:"external"`
		Origin           string                   `json:"origin"`
		OriginKnown      bool                     `json:"origin_known"`
	}
	if n.peer == nil || n.peer.Call(ctx, "assistant.model", map[string]any{"session_id": id}, &res) != nil {
		return "", modelExecution{}, false
	}
	return res.Launcher, modelExecution{Source: res.Source, Model: res.Model, Effort: res.Effort, UseEffort: res.ModelFingerprint != "", Fingerprint: res.ModelFingerprint, Runtime: n.externalRuntime(id, res.Launcher, res.Runtime), IsMain: res.IsMain, MainCompactWindow: res.MainCompact, External: res.External, Origin: res.Origin, OriginKnown: res.OriginKnown}, true
}

// strictProtectedExecution identifies owner-facing conversations without changing worker/task retry policy.
func strictProtectedExecution(m modelExecution) bool {
	return m.IsMain || m.FollowsSetting
}

// checkContextBinding verifies a Manager binding against the current Node catalog.
func (n *Node) checkContextBinding(ctx context.Context, launcher, kind, model, effort string, b *proto.LaunchBinding) error {
	if b == nil {
		return nil
	}
	catalog, err := n.launcherModelChannel(ctx, launcher, kind, false)
	if err != nil {
		return contextpolicy.Refuse(contextpolicy.Unverified)
	}
	for _, row := range catalog.Models {
		if contextpolicy.MatchesModel(row, model) {
			managed, _ := n.managedCatalog(launcher)
			if err := contextpolicy.Verify(b, launcher, model, effort, catalog.CatalogFingerprint, row.ContextCapability, contextpolicy.LegacyContext(managed)); err != nil {
				return err
			}
			_, err := n.nativeHarness(catalog.Agent).Bridge().BindContext(b)
			return err
		}
	}
	return contextpolicy.Refuse(contextpolicy.StaleBinding)
}
