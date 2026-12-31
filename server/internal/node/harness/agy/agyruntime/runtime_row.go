package agyruntime

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// sessionRow keeps the Session fields available without inheriting its JSON
// methods. A promoted method would omit the native controller fields.
type sessionRow proto.Session

type nativeRow struct {
	ReleaseMinutes  int           `json:"idle_release_minutes,omitempty"`
	ArchiveOverride bool          `json:"archive_override,omitempty"`
	Conversation    string        `json:"agy_conversation"`
	Window          uint32        `json:"checkpoint_window,omitempty"`
	Main            bool          `json:"is_main,omitempty"`
	InterruptedAt   time.Time     `json:"interrupted_at,omitzero"`
	ActiveApplied   bool          `json:"native_active_applied,omitempty"`
	ActiveTurn      *turnCursor   `json:"active_turn,omitempty"`
	PendingInputs   []*turnCursor `json:"native_pending_inputs,omitempty"`
	// Each earlier prompt that finished before export still owns one native
	// USER_INPUT. Keep its lower bound until the next applied input.
	Unexported  []int64     `json:"unexported_inputs,omitempty"`
	Watermark   *int64      `json:"native_step_watermark,omitempty"`
	ForkHistory forkHistory `json:"fork_history,omitempty"`
	// MediaNotice is the highest media budget notice the conversation was given since its last compaction (media_budget.go).
	MediaNotice int `json:"media_budget_notice,omitempty"`
	// Generation is the runner that wrote the row to State (RuntimeConfig.Generation); no list has it.
	Generation string `json:"runner_generation,omitempty"`
	discovered bool
}

type row struct {
	sessionRow
	nativeRow
}

// agyEngine is agy's declaration (harnesspolicy.Engine): what its rows say of a model change and a busy send.
var agyEngine, _ = harnesspolicy.EngineOf("agy")

func (s *row) Aliases() []string     { return (*proto.Session)(&s.sessionRow).Aliases() }
func (s *row) SetAliases(v []string) { (*proto.Session)(&s.sessionRow).SetAliases(v) }

func (s row) ownsConversation() bool {
	return !s.IsSubagent && s.Conversation != "" && (s.StartedByPersona || s.SessionID != "agy-"+s.Conversation)
}

// setConversation records conv on s and keeps its canonical "agy-<conv>" alias
// synchronized when s uses a distinct Persona session ID.
func (s *row) setConversation(conv string) bool {
	if conv == "" {
		return false
	}
	prev := s.Conversation
	changed := prev != conv
	if changed {
		s.Unexported = nil
	}
	s.Conversation = conv
	canonical := "agy-" + conv
	if s.SessionID == canonical {
		return changed
	}
	oldCanonical := ""
	if prev != "" && prev != conv {
		oldCanonical = "agy-" + prev
	}
	before := s.Aliases()
	aliases := make([]string, 0, len(before)+1)
	aliases = append(aliases, canonical)
	for _, a := range before {
		if a != "" && a != canonical && a != oldCanonical && a != s.SessionID {
			aliases = append(aliases, a)
		}
	}
	if !slices.Equal(before, aliases) {
		s.SetAliases(aliases)
		changed = true
	}
	return changed
}

func (s *row) SetStartedAt(at time.Time) {
	(*proto.Session)(&s.sessionRow).SetStartedAt(at)
}

func (r *Runtime) listRow(s row) row {
	if sample, found := r.catalogFor(s.Launcher); found && s.Effort == "" {
		s.Effort = modelcatalog.VariantEffort(sample.catalog.pickerRows(), s.Model)
	}
	return s.forList()
}

func (s row) forList() row {
	fork := s.forkable() && s.ForkHistory == forkHasReply
	s.ActiveTurn, s.PendingInputs, s.ArchiveOverride, s.InterruptedAt = nil, nil, false, time.Time{}
	s.ForkHistory, s.ActiveApplied, s.Generation = forkUnknown, false, ""
	s.Unexported = nil
	if s.StartedByPersona && !s.IsSubagent {
		caps := proto.SessionCapabilities{}
		if s.Capabilities != nil {
			caps = *s.Capabilities
		}
		// A message sent while a turn runs is another session/prompt, which agy takes into the running turn; an idle one starts it.
		if caps.TurnReceipts == nil {
			caps.TurnReceipts = &proto.TurnReceipts{}
		}
		caps.Harness = &proto.HarnessCapabilities{
			SendWhileBusy: agyEngine.SendWhileBusy, ModelSwitchPolicy: agyEngine.ModelSwitch,
			SupportedPermissionModes: []string{proto.ModeDefault, proto.ModePlan, proto.ModeBypass},
			SupportsNativeArchive:    true, InlineFirstPrompt: true,
			PersonaMcp: true, // its agy server starts with the session's tool ticket (native.go open)
		}
		harnesspolicy.Agy.Describe(caps.Harness)
		s.Capabilities = &caps
	}
	(*proto.Session)(&s.sessionRow).SetForkSupport(fork)
	return s
}

func (s row) forkable() bool {
	return s.StartedByPersona && !s.Main && !s.IsSubagent && !s.Archived && !s.Starting && !running(s) && len(s.PendingInputs) == 0
}

func (s row) firstPending() *turnCursor {
	if len(s.PendingInputs) == 0 {
		return nil
	}
	return s.PendingInputs[0]
}

// nativeFields keeps the first pending input visible to a predecessor after rollback.
type nativeFields struct {
	nativeRow
	Pending *turnCursor `json:"native_pending_input,omitempty"`
}

func (s row) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		proto.SessionFields
		nativeFields
	}{(*proto.Session)(&s.sessionRow).WireFields(), nativeFields{s.nativeRow, s.firstPending()}})
}

func (s *row) UnmarshalJSON(raw []byte) error {
	var next row
	if err := json.Unmarshal(raw, (*proto.Session)(&next.sessionRow)); err != nil {
		return err
	}
	var native nativeFields
	if err := json.Unmarshal(raw, &native); err != nil {
		return err
	}
	next.nativeRow = native.nativeRow
	if len(next.PendingInputs) == 0 && native.Pending != nil {
		next.PendingInputs = []*turnCursor{native.Pending}
	}
	next.Queued = nil // Discard a stale preview from older controllers.
	*s = next
	return nil
}

func (s *row) StartPhase() string { return (*proto.Session)(&s.sessionRow).StartPhase() }

func (s *row) SetStartPhase(phase string) { (*proto.Session)(&s.sessionRow).SetStartPhase(phase) }

func (s *row) SetTurnPhase(phase, thinking string) bool {
	return (*proto.Session)(&s.sessionRow).SetTurnPhase(phase, thinking)
}
