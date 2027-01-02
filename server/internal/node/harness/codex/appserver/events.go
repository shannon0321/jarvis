package appserver

import (
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// EventKind identifies a notification by what the node needs to do with it.
type EventKind uint8

const (
	ThreadSettings EventKind = iota + 1
	ThreadReverted
	TurnStarted
	TurnCompleted
	ItemStarted
	ItemCompleted
	AgentMessageDelta
	ReasoningDelta
	TokenUsageUpdated
	ThreadCompacted
	UnretriedError
	RequestResolved
	SafetyBufferingUpdated
	CommandLifecycle
)

// Event is the decoded app-server notification for either connection owner.
type Event struct {
	Kind             EventKind       `json:"-"`
	ThreadID         string          `json:"threadId"`
	TurnID           string          `json:"turnId"`
	ItemID           string          `json:"itemId"`
	Delta            string          `json:"delta"`
	SummaryIndex     int             `json:"summaryIndex"`
	ContentIndex     int             `json:"contentIndex"`
	ReasoningSummary bool            `json:"-"`
	RequestID        json.RawMessage `json:"requestId"`
	Command          json.RawMessage `json:"-"`
	Settings         struct {
		Model       string          `json:"model"`
		Effort      string          `json:"effort"`
		ServiceTier json.RawMessage `json:"serviceTier"`
	} `json:"threadSettings"`
	Turn struct {
		ID     string          `json:"id"`
		Status string          `json:"status"`
		Error  json.RawMessage `json:"error"`
	} `json:"turn"`
	Item  EventItem `json:"item"`
	Error struct {
		Message           string          `json:"message"`
		AdditionalDetails string          `json:"additionalDetails"`
		CodexErrorInfo    json.RawMessage `json:"codexErrorInfo"`
	} `json:"error"`
	RawError   json.RawMessage        `json:"-"`
	WillRetry  bool                   `json:"willRetry"`
	TokenUsage codex.TokenUsageUpdate `json:"tokenUsage"`

	Failure           string `json:"-"`
	FailureKind       string `json:"-"`
	FailureHTTPStatus int    `json:"-"`
}

// EventItem is the app-server's live ThreadItem and its small fields used for approval and streaming.
type EventItem struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	ClientID string `json:"clientId"`
	Text     string `json:"text"`
	Changes  []struct {
		Path string `json:"path"`
	} `json:"changes"`
	Raw           json.RawMessage `json:"-"`
	CompletedAtMS *int64          `json:"completedAtMs"`
}

// AsyncQuestion reads the accepted request_user_input_async carried by a completed agentMessage.
func (e Event) AsyncQuestion(session, cwd string, now time.Time, wait time.Duration) (proto.Interaction, bool) {
	if e.Kind != ItemCompleted || e.Item.Type != "agentMessage" {
		return proto.Interaction{}, false
	}
	return codex.AsyncQuestion(session, cwd, ApprovalID(session, proto.CodexAsyncQuestion, e.Item.ID, "", ""), e.Item.ID, e.Item.Raw, now, wait)
}

// CompletedItems uses the indexed-history mapper for completed app-server items.
func (e Event) CompletedItems(seq int, received time.Time) []proto.Item {
	if e.Kind != ItemCompleted {
		return nil
	}
	if e.Item.CompletedAtMS != nil {
		received = time.UnixMilli(*e.Item.CompletedAtMS).UTC()
	}
	record, ok := codex.ThreadItemRecord(received, e.TurnID, e.Item.Type, e.Item.Raw)
	if !ok {
		return nil
	}
	return transcript.ProjectCodexRecord(seq, record, &transcript.Meta{})
}

func (e Event) CompletedMessage(received time.Time) string {
	for _, item := range e.CompletedItems(0, received) {
		if item.Role == "assistant" && item.Kind == proto.KindText {
			return item.Text
		}
	}
	return ""
}

func (it *EventItem) UnmarshalJSON(raw []byte) error {
	type plain EventItem
	var envelope struct {
		Payload json.RawMessage `json:"payload"`
		*plain
	}
	envelope.plain = (*plain)(it)
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return err
	}
	if len(envelope.Payload) > 0 && string(envelope.Payload) != "null" {
		raw = envelope.Payload
		if err := json.Unmarshal(raw, (*plain)(it)); err != nil {
			return err
		}
	}
	it.Raw = append(json.RawMessage(nil), raw...)
	return nil
}

// Paths lists the files in a file change so both approval modes show the same scope.
func (i EventItem) Paths() []string {
	paths := make([]string, len(i.Changes))
	for j, change := range i.Changes {
		paths[j] = change.Path
	}
	return paths
}

// DecodeEvent consumes a supported native notification and classifies the result of a turn once.
func DecodeEvent(method string, params json.RawMessage) (Event, bool) {
	var ev Event
	switch method {
	case "thread/settings/updated":
		ev.Kind = ThreadSettings
	case "thread/reverted":
		ev.Kind = ThreadReverted
	case "turn/started":
		ev.Kind = TurnStarted
	case "turn/completed":
		ev.Kind = TurnCompleted
	case "item/started":
		ev.Kind = ItemStarted
	case "item/completed":
		ev.Kind = ItemCompleted
	case "item/commandExecution/terminalInteraction", "process/exited", "backgroundEvent":
		ev.Kind, ev.Command = CommandLifecycle, params
	case "item/agentMessage/delta":
		ev.Kind = AgentMessageDelta
	case "item/reasoning/textDelta":
		ev.Kind = ReasoningDelta
	case "item/reasoning/summaryTextDelta":
		ev.Kind = ReasoningDelta
		ev.ReasoningSummary = true
	case "thread/tokenUsage/updated":
		ev.Kind = TokenUsageUpdated
	case "thread/compacted":
		ev.Kind = ThreadCompacted
	case "error":
		ev.Kind = UnretriedError
	case "serverRequest/resolved":
		ev.Kind = RequestResolved
	case codex.MethodSafetyBufferingUpdated:
		ev.Kind = SafetyBufferingUpdated
	default:
		return Event{}, false
	}
	if err := json.Unmarshal(params, &ev); err != nil || (ev.Kind == UnretriedError && ev.WillRetry) {
		return Event{}, false
	}
	if ev.Kind == UnretriedError {
		var raw struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(params, &raw) == nil {
			ev.RawError = raw.Error
		}
		ev.Failure, ev.FailureKind, ev.FailureHTTPStatus = transcript.CodexTurnErrorDetail(ev.RawError)
		if ev.Error.Message == "" && ev.Error.AdditionalDetails != "" {
			ev.Failure = ev.Error.AdditionalDetails
		}
	}
	if ev.Kind == TurnCompleted && ev.Turn.Status != "interrupted" {
		ev.Failure, ev.FailureKind, ev.FailureHTTPStatus = transcript.CodexTurnErrorDetail(ev.Turn.Error)
		if ev.Failure == "" && ev.Turn.Status != "completed" && ev.Turn.Status != "" {
			ev.Failure = transcript.CodexTurnFailed
		}
	}
	return ev, true
}
