package agents

// Agent-to-agent (A2A) messaging between peer sessions. A session sends another one a message (a2a_send) or starts a
// new Agent with its first message (a2a_create); either is one stored message that the delivery worker
// (a2a_delivery.go) brings to its target whatever the target is doing, and nothing waits for an answer. The
// recipient sees who sent it and answers, when it decides to, with a2a_send of its own.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The delivery states of a message, stored as its row's state.
const (
	a2aQueued    = "queued"    // waits for its turn with the delivery worker: now, or once its target can take it
	a2aSending   = "sending"   // handed to the target's computer; its answer is outstanding
	a2aUncertain = "uncertain" // the computer may have taken it: its echo in the conversation decides
	a2aDelivered = "delivered"
	a2aObserved  = "observed"
	a2aFailed    = "failed" // will not be delivered; why says why, and its sender is told (bounce)
)

const (
	a2aMaxText = 12000
	// a2aRetryWindow: the same text to the same session from the same sender within it is one message (a retry).
	a2aRetryWindow = 10 * time.Minute
)

const (
	errA2AUnavailable a2aError = "A2A is unavailable for this session"
	errA2ANotFound    a2aError = "A2A session not found: use the session_id from a2a_sessions, from a2a_create, or from the message the session sent you"
	errA2ANoCaller    a2aError = "Persona cannot identify your session for A2A delivery"
	errA2AUnlisted    a2aError = "that computer connected to Persona a moment ago and has not listed its sessions yet; nothing was sent or started. Make the same call again in a minute"
	errA2AConflict    a2aError = "the A2A message changed meanwhile"
	errA2AInvalid     a2aError = "invalid A2A request"
	errA2AOwnStop     a2aError = "the user stopped that session: it takes no messages until the user starts it again. Start a new Agent with a2a_create, or ask the user"
	errA2ANoResume    a2aError = "that session ended and its computer cannot resume it for another Agent: ask the user to resume it, or start a new Agent with a2a_create"
	errA2AReadOnly    a2aError = "that session does not take messages from Agents"
	errA2AAssistant   a2aError = "A2A sends to peer Agents only. Use report_to_supervisor, task_review, or ask_escalate for supervision."
)

type Store interface {
	A2ACreate(context.Context, managerstore.A2ARow) (*managerstore.A2ARow, error)
	A2ARequest(context.Context, string, string) (*managerstore.A2ARow, error)
	A2AGet(context.Context, string) (*managerstore.A2ARow, error)
	HeldDeliveryStatus(context.Context, string) (managerstore.HeldDelivery, error)
	A2AUpdate(context.Context, managerstore.A2ARow, *time.Time) (bool, error)
	A2ANextCheck(context.Context) (time.Time, error)
	A2AClaim(context.Context, int) ([]managerstore.A2ARow, error)
	CausalState(context.Context, string, string) (managerstore.CausalState, error)
	A2AStarts(context.Context, string, time.Time) ([]managerstore.A2ARow, error)
	A2ATaskStarts(context.Context, string, string, time.Time) ([]managerstore.A2ARow, error)
	A2ASpawn(context.Context, string, string) (managerstore.A2ASpawn, error)
	A2ALaunchOrigins(context.Context, string, []string) ([]managerstore.A2ALaunchOrigin, error)
	A2AEarlier(context.Context, string, string, string, time.Time) (bool, error)
}

type Ref struct {
	Machine string `json:"machine_id"`
	Session string `json:"session_id"`
}

type Caller struct {
	Ref   Ref
	Owner string
	title string
}

// SessionCaller is the caller a session's A2A tool call acts as.
func SessionCaller(ref Ref) Caller {
	return Caller{Ref: ref, Owner: "session:" + ref.Machine + "/" + ref.Session}
}

// noticeOwner sends Persona's own notices (a2aBounce); they are never answered with another notice.
const noticeOwner = "persona"

// message is one A2A message as stored: its row and its body.
type message struct {
	managerstore.A2ARow
	messageBody
}

type messageBody struct {
	Text        string `json:"text"`
	SourceTitle string `json:"source_title,omitempty"`
	// Attempted: when Persona first tried to deliver it; Tries: how often the target's computer refused it.
	Attempted time.Time `json:"attempted,omitzero"`
	Tries     int       `json:"tries,omitempty"`
	// Why: why it failed, or the computer's last refusal while it waits.
	Why string `json:"why,omitempty"`
	// Notice: Persona's own text to a sender whose message failed, delivered as it is.
	Notice     bool                   `json:"notice,omitempty"`
	Held       bool                   `json:"held,omitempty"`
	Input      proto.InputReceipt     `json:"input_receipt,omitzero"`
	PeerTarget bool                   `json:"peer_target,omitempty"`
	Permission proto.SourcePermission `json:"source_permission,omitzero"`
	// Start: the Agent a2a_create starts with Text as its first message.
	Start *Start `json:"start,omitempty"`
}

func (m *message) target() Ref { return Ref{m.TargetMachine, m.TargetSession} }
func (m *message) source() Ref { return Ref{m.SourceMachine, m.SourceSession} }

func (m *message) settled() bool {
	return m.State == a2aDelivered || m.State == a2aFailed || m.State == a2aObserved
}

func (m *message) retainsFailureReceipt() bool {
	// A stale binding needs a fresh preparation against the current catalog.
	return m.Input.State == proto.InputExpired ||
		m.Start != nil && m.Start.Refusal != nil && m.Start.Refusal.Code != contextpolicy.StaleBinding
}

func decodeMessage(row *managerstore.A2ARow, err error) (*message, error) {
	if row == nil || err != nil {
		return nil, err
	}
	m := &message{A2ARow: *row}
	if err := json.Unmarshal(row.Body, &m.messageBody); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *message) encode() error {
	raw, err := json.Marshal(m.messageBody)
	m.Body = raw
	return err
}

// save stores m if nobody changed it since it was read. The worker looks at it again at next, never once it settled.
// A failure eligible for another attempt releases its request key.
func (s *Domain) save(ctx context.Context, st Store, m *message, next time.Duration) error {
	if m.State == a2aFailed && m.Owner != noticeOwner && !m.retainsFailureReceipt() {
		m.Request = "failed-" + m.ID
	}
	if err := m.encode(); err != nil {
		return err
	}
	var at *time.Time
	if !m.settled() {
		due := s.clock.Now().Add(next)
		at = &due
	}
	ok, err := st.A2AUpdate(ctx, m.A2ARow, at)
	if err != nil {
		return err
	}
	if !ok {
		return errA2AConflict
	}
	m.Revision++
	if m.State == a2aDelivered {
		s.received(ctx, m) // a delivered message is settled, so it is saved, and told of, once
	}
	return nil
}

// a2aPost stores text from c to session to for delivery, under asked: the words c sends, which a rule may have
// rewritten as text. The same words sent again within a2aRetryWindow are the message stored first, which a2aPost
// returns with old true.
func (s *Domain) a2aPost(ctx context.Context, st Store, c Caller, to Ref, asked, text string) (m *message, old bool, err error) {
	m, keys, err := s.a2aFind(ctx, st, c, to, asked, nil)
	if m != nil || err != nil {
		return m, m != nil, err
	}
	return s.a2aStore(ctx, st, c, to, text, nil, keys[0])
}

// a2aFind is the message c stored within a2aRetryWindow for text to to (or, with start, for the Agent start starts
// on to's computer), if any, and the request keys a new one is stored under.
func (s *Domain) a2aFind(ctx context.Context, st Store, c Caller, to Ref, text string, start *Start) (*message, []string, error) {
	now := s.clock.Now()
	keys := a2aRetryKeys(to, text, start, now)
	for _, key := range keys {
		m, err := decodeMessage(st.A2ARequest(ctx, c.Owner, key))
		if err != nil {
			return nil, nil, err
		}
		if m != nil && now.Sub(m.Created) < a2aRetryWindow && (m.State != a2aFailed || m.retainsFailureReceipt()) {
			return m, keys, nil
		}
	}
	return nil, keys, nil
}

// a2aStore stores text from c to to (with start: the first message of the Agent start starts) under request key.
// A message stored under key meanwhile is returned instead.
func (s *Domain) a2aStore(ctx context.Context, st Store, c Caller, to Ref, text string, start *Start, key string) (*message, bool, error) {
	m := &message{A2ARow: managerstore.A2ARow{ID: s.newID(), Owner: c.Owner, Request: key, TargetMachine: to.Machine,
		TargetSession: to.Session, SourceMachine: c.Ref.Machine, SourceSession: c.Ref.Session, State: a2aQueued},
		messageBody: messageBody{Text: text, SourceTitle: c.title, Start: start}}
	if start != nil {
		m.AssignedRole = start.Role
	} else {
		m.ClaimFor = a2aAttempt
		m.Permission = devicewire.SourcePermissionFrom(ctx)
	}
	cause, err := s.a2aLineage(ctx, st, c)
	if err != nil {
		return nil, false, err
	}
	m.Causal = cause
	if m.Causal.RootID == "" {
		m.Causal.RootID = "sys:" + m.ID
	}
	if err := m.encode(); err != nil {
		return nil, false, err
	}
	stored, err := decodeMessage(st.A2ACreate(ctx, m.A2ARow))
	if err == nil && stored == nil {
		err = errA2AConflict
	}
	return stored, stored != nil && stored.ID != m.ID, err
}

// a2aLineage is the work a message from c belongs to: the call's, else its session's, never the owner's own trust.
func (s *Domain) a2aLineage(ctx context.Context, st Store, c Caller) (managerstore.CausalLineage, error) {
	cause := managerstore.CausalFrom(ctx)
	if cause.Trust == "" && c.Ref.Session != "" {
		// Older entry points can reach the delivery domain without a tool snapshot.
		state, err := st.CausalState(ctx, c.Ref.Machine, c.Ref.Session)
		if err != nil {
			return managerstore.CausalLineage{}, err
		}
		cause = state.CausalLineage
		if cause.Trust == "" {
			cause.DispatchGen = 1
		}
	}
	if cause.Trust == "" || cause.Trust == string(hookwire.TrustOwner) {
		cause.Trust = string(hookwire.TrustInternal)
	}
	return cause, nil
}

// causalContext is lineage as a hook reads it.
func causalContext(c managerstore.CausalLineage) hookwire.CausalContext {
	return hookwire.CausalContext{RootID: c.RootID, DispatchGen: c.DispatchGen, Trust: hookwire.Trust(cmp.Or(c.Trust, string(hookwire.TrustInternal)))}
}

// a2aRetryKeys are the request keys a message is stored and found under: its fingerprint in this ten-minute window,
// then in the one before.
func a2aRetryKeys(to Ref, text string, start *Start, now time.Time) []string {
	h := sha256.New()
	fields := []string{to.Machine, to.Session, text}
	if start != nil {
		fields = []string{to.Machine, start.CWD, start.Launcher, start.Tier, start.Model, start.Effort, text}
	}
	if start != nil && start.Label != "" {
		fields = append(fields, start.Label)
	}
	if start != nil && start.Repo != "" {
		fields = append(fields, "repo", start.Repo)
	}
	if start != nil && start.CreateDir {
		fields = append(fields, "create_dir", "true")
	}
	if start != nil && start.Role != "" {
		fields = append(fields, "role", start.Role)
	}
	if start != nil && start.SpawnContract != (SpawnContract{}) {
		contract, _ := json.Marshal(start.SpawnContract)
		fields = append(fields, "spawn-contract", string(contract))
	}
	for _, f := range fields {
		fmt.Fprintf(h, "%d:%s\n", len(f), f)
	}
	if start != nil && !contextpolicy.Empty(start.ContextPolicy) {
		data, _ := json.Marshal(start.ContextPolicy)
		fmt.Fprintf(h, "context_policy:%s\n", data)
	}
	sum := hex.EncodeToString(h.Sum(nil)[:16])
	window := now.Unix() / int64(a2aRetryWindow/time.Second)
	return []string{fmt.Sprintf("fp-%s-%d", sum, window), fmt.Sprintf("fp-%s-%d", sum, window-1)}
}

func (s *Domain) a2aMachineAllowed(ctx context.Context, cfg assistantwire.A2AConfig, machine string) bool {
	return !cfg.Disabled && machine != "" && s.machines.Trusted(ctx, machine)
}

// Persona binds callers to Node-attested sessions and keeps discovery and delivery
// within the owning manager's confirmed computers.
func (s *Domain) a2aAllowed(ctx context.Context, cfg assistantwire.A2AConfig, ref Ref) bool {
	if ref.Session == "" || !s.a2aMachineAllowed(ctx, cfg, ref.Machine) || !s.visibility.Available(ctx, ref) {
		return false
	}
	if machine := s.nodes.ExecutionMachine(ctx, ref); machine != ref.Machine && !s.a2aMachineAllowed(ctx, cfg, machine) {
		return false
	}
	if row, ok := s.nodes.Listed(ref); ok && (!s.a2aVisible(row) || s.visibility.HiddenByDirectory(ref.Machine, row)) {
		return false
	}
	return !s.visibility.Private(ctx, ref)
}

func (s *Domain) a2aVisible(session proto.Session) bool {
	return !session.Archived && !session.IsDeleted() && !session.HiddenByDirectory() && !session.IsSubagent &&
		!s.visibility.InTrack(session)
}

func (s *Domain) a2aSendable(session proto.Session) bool {
	return s.a2aVisible(session) &&
		(session.Capabilities == nil && session.SourceKind == "" || session.Capabilities != nil && session.Capabilities.Send)
}

// a2aEnded: sess is not running; a message to it resumes it (a2aResume) unless the owner stopped it (a2aOwnStopped).
func a2aEnded(sess proto.Session) bool {
	return sess.Status == proto.StatusOffline || sess.Status == proto.StatusInterrupted
}

// a2aOwnStopped: the owner stopped sess, or it stopped for a reason this build does not know, which may be the owner's.
func a2aOwnStopped(sess proto.Session) bool {
	return sess.Capabilities != nil && !sess.Capabilities.StopCause.AllowsDelegatedResume()
}

// a2aResumable: ended session sess can be resumed for another Agent: it ended for a cause a supervisor may resume, or
// its node takes the delegated resume of an end without the owner's Stop (proto.StopCause.AllowsDelegatedResume).
func a2aResumable(sess proto.Session) bool {
	c := sess.Capabilities
	return c == nil || c.StopCause.AllowsSupervisorResume() || c.DelegatedResume
}

// a2aReachable says whether a message can be delivered to sess as it is listed now: a running session that takes
// messages, or one that ended without the owner's Stop, which delivery resumes.
func (s *Domain) a2aReachable(ctx context.Context, ref Ref, sess proto.Session, owner string) error {
	switch {
	case !s.a2aVisible(sess):
		return errA2ANotFound
	case owner != noticeOwner && (sess.Assistant || s.visibility.Main(ctx, ref)):
		return errA2AAssistant
	case a2aEnded(sess) && a2aOwnStopped(sess):
		return errA2AOwnStop
	case a2aEnded(sess) && !a2aResumable(sess):
		return errA2ANoResume
	case a2aEnded(sess):
		return nil
	case !s.a2aSendable(sess):
		return errA2AReadOnly
	}
	return nil
}

// missing is why no session of machine was found: cause, or that the computer has yet to say what it runs, which passes.
func (s *Domain) missing(machine string, cause a2aError) error {
	if s.nodes.Unlisted(machine) {
		return errA2AUnlisted
	}
	return cause
}

func (s *Domain) a2aSessionsOn(ctx context.Context, machine string) []proto.Session {
	return s.nodes.Sessions(ctx, machine)
}

// a2aListed is session ref as its computer lists it now.
func (s *Domain) a2aListed(ctx context.Context, ref Ref) (proto.Session, bool) {
	for _, sess := range s.a2aSessionsOn(ctx, ref.Machine) {
		if sess.SessionID == ref.Session {
			return sess, true
		}
	}
	return proto.Session{}, false
}

func a2aValidID(id string) bool {
	return id != "" && len(id) <= 200 && strings.IndexFunc(id, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}

func a2aValidText(text string) bool {
	return len(text) <= a2aMaxText && strings.TrimSpace(text) != "" && strings.IndexFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) < 0
}

// a2aDecode reads a tool's arguments into out, refusing fields the tool does not have.
func a2aDecode(args json.RawMessage, out any) error {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		msg := err.Error()
		if strings.Contains(msg, "unknown field") {
			if fields := a2aAcceptedFields(out); len(fields) > 0 {
				msg += " (accepted fields: " + strings.Join(fields, ", ") + ")"
			}
		}
		return fmt.Errorf("%w: %s", errA2AInvalid, msg)
	}
	return nil
}

func a2aAcceptedFields(out any) []string {
	t := reflect.TypeOf(out)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	var names []string
	var walk func(reflect.Type)
	walk = func(st reflect.Type) {
		for i := range st.NumField() {
			f := st.Field(i)
			if !f.IsExported() {
				continue
			}
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if f.Anonymous && name == "" {
				ft := f.Type
				for ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if ft.Kind() == reflect.Struct {
					walk(ft)
					continue
				}
			}
			if name == "" {
				name = f.Name
			}
			names = append(names, name)
		}
	}
	walk(t)
	return names
}
