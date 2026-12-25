package prompts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	envelopeStart = "<persona-envelope>"
	envelopeEnd   = "</persona-envelope>"
)

// FormatPersonaEnvelope prefixes a rendered prompt with its canonical metadata.
// Renderers without a delivery ID get a stable content ID for the same prompt.
func FormatPersonaEnvelope(meta proto.PersonaEnvelope, body string) string {
	if meta.V == 0 {
		meta.V = 1
	}
	if meta.ID == "" {
		fields, _ := json.Marshal(meta)
		hash := sha256.New()
		hash.Write(fields)
		hash.Write([]byte{'\n'})
		hash.Write([]byte(body))
		meta.ID = "env_" + hex.EncodeToString(hash.Sum(nil)[:16])
	}
	data, _ := json.Marshal(meta)
	return envelopeStart + string(data) + envelopeEnd + "\n" + body
}

// ParsePersonaEnvelope accepts only the canonical v1 header, followed by a nonempty body.
// Channel and kind are open so a valid new message can still be identified as an injection.
func ParsePersonaEnvelope(text string) (proto.PersonaEnvelope, string, bool) {
	head, body, ok := strings.Cut(text, "\n")
	if !ok || strings.TrimSpace(body) == "" {
		return proto.PersonaEnvelope{}, "", false
	}
	if meta, ok := parseEnvelopeHeader(head); ok {
		return meta, body, true
	}
	return proto.PersonaEnvelope{}, "", false
}

func parseEnvelopeHeader(head string) (proto.PersonaEnvelope, bool) {
	var meta proto.PersonaEnvelope
	if !strings.HasPrefix(head, envelopeStart) || !strings.HasSuffix(head, envelopeEnd) {
		return meta, false
	}
	raw := head[len(envelopeStart) : len(head)-len(envelopeEnd)]
	if json.Unmarshal([]byte(raw), &meta) != nil || meta.V != 1 || meta.ID == "" || meta.Channel == "" || meta.Kind == "" {
		return proto.PersonaEnvelope{}, false
	}
	// Comparing the bytes also rejects duplicate, missing, unknown and non-canonical fields.
	canonical, _ := json.Marshal(meta)
	if raw != string(canonical) {
		return proto.PersonaEnvelope{}, false
	}
	return meta, true
}

// StripPersonaEnvelope removes a valid canonical <persona-envelope> header line, leaving other text unchanged.
func StripPersonaEnvelope(text string) string {
	if _, body, ok := ParsePersonaEnvelope(text); ok {
		return body
	}
	return text
}

func envelopeTodo(id string) []string {
	if id == "" {
		return nil
	}
	return []string{id}
}

func envelopeCount(n int) map[string]string { return map[string]string{"count": strconv.Itoa(n)} }

func personaSystemInput(kind, state, body string) string {
	return PersonaAuthoredText(FormatPersonaEnvelope(proto.PersonaEnvelope{
		Channel: proto.EnvelopeChannelSystem, Kind: kind, State: state,
	}, body))
}

const cardActionKind = "card_action"

// ViewActionText records a card selection without changing its reply or form payload.
func ViewActionText(deliveryID, body string) string {
	reply := body
	if footer := viewActionFooterOffset(body); footer >= 0 {
		reply = body[:footer]
	}
	return PersonaAuthoredText(FormatPersonaEnvelope(proto.PersonaEnvelope{
		ID: deliveryID, Channel: proto.EnvelopeChannelSystem, Kind: cardActionKind, State: "ask_answered",
		Title: clipRunes(strings.Join(strings.Fields(reply), " "), askAnswerCap),
	}, body))
}

func authoredSystemEnvelope(meta proto.PersonaEnvelope) bool {
	return meta.Channel == proto.EnvelopeChannelSystem && (isDecisionWake(meta.Kind) || meta.Kind == cardActionKind)
}

func renderSupervisionEnvelope(kind, level string, blocks []SuperviseBlock, body string) string {
	if level == "" {
		level = "triage"
	}
	var todos []string
	for _, block := range blocks {
		if block.ID != "" {
			todos = append(todos, block.ID)
		}
	}
	return FormatPersonaEnvelope(proto.PersonaEnvelope{
		Channel: proto.EnvelopeChannelSupervision, Kind: kind, Level: level, TodoIds: todos, Args: envelopeCount(len(blocks)),
	}, body)
}

func envelopeInjected(meta proto.PersonaEnvelope, body string) *proto.Injected {
	in := &proto.Injected{Kind: proto.InjectedSystem, State: meta.State, Title: meta.Title, Machine: meta.Machine}
	if isDecisionWake(in.State) {
		in.State = "" // Only the corresponding system kind establishes an action.
	}
	title := i18n.Args{"title": meta.Title}
	switch {
	case meta.Channel == proto.EnvelopeChannelSupervision && (meta.Kind == "supervise" || meta.Kind == "worker_supervise"):
		in.State, in.Level = "supervise", meta.Level
		if in.Level != "user" && in.Level != "info" {
			in.Level = "triage"
		}
		in.Line = superviseLine(strconv.Itoa(envelopeTaskCount(meta)))
	case meta.Channel == proto.EnvelopeChannelSchedule && meta.Kind == "task_notice":
		if len(meta.TodoIds) == 1 {
			in.TodoID = meta.TodoIds[0]
		}
		in.Kind = proto.InjectedTaskNotice
		state := meta.State
		if noticeLines[state] == "" {
			state = "done"
		}
		in.Line = i18n.T(i18n.ZhHans, "injected.task_"+state, title)
	case meta.Channel == proto.EnvelopeChannelSchedule && meta.Kind == "task_run":
		_, rest, _ := strings.Cut(body, "\n")
		in.Kind, in.Detail = proto.InjectedFollowup, followupDetail(rest)
		if meta.State == "once" {
			in.Line = i18n.T(i18n.ZhHans, "injected.followup_due", title)
		} else {
			in.Line = i18n.T(i18n.ZhHans, "injected.routine_started", title)
		}
	case meta.Channel == proto.EnvelopeChannelSystem && meta.Kind == "condition_wake":
		in.Line = i18n.T(i18n.ZhHans, "injected.condition_wake")
	case meta.Channel == proto.EnvelopeChannelSystem && isDecisionWake(meta.Kind):
		return decisionInjected(meta.Kind)
	case meta.Channel == proto.EnvelopeChannelSystem && meta.Kind == cardActionKind:
		if meta.State == "ask_expired" {
			in.State, in.Line = "ask_expired", i18n.T(i18n.ZhHans, "injected.ask_expired")
		} else {
			in.State, in.Line = "ask_answered", "Persona"
			if meta.Title != "" {
				in.Line = i18n.T(i18n.ZhHans, "injected.ask_answered", title)
				if footer := viewActionFooterOffset(body); footer >= 0 {
					in.Detail = body[:footer]
				}
			}
		}
	case meta.Channel == proto.EnvelopeChannelInbox && meta.Kind == "external_message":
		in.State = "inbox"
		in.Line = i18n.T(i18n.ZhHans, "injected.inbox_external", title)
	case meta.Channel == proto.EnvelopeChannelSystem && meta.Kind == "lost_tasks":
		in.State = "lost_tasks"
		if n := envelopeTaskCount(meta); n > 0 {
			in.Line = i18n.T(i18n.ZhHans, "injected.lost_tasks_n", i18n.Args{"count": n})
		} else {
			in.Line = i18n.T(i18n.ZhHans, "injected.lost_tasks")
		}
	case meta.Channel == proto.EnvelopeChannelSystem && meta.Kind == "ask_later":
		switch meta.State {
		case "ask_answered":
			in.Line = i18n.T(i18n.ZhHans, "injected.ask_answered", title)
		case "ask_expired":
			in.Line = i18n.T(i18n.ZhHans, "injected.ask_expired")
		default:
			in.Line = i18n.T(i18n.ZhHans, "injected.ask_closed")
		}
	default:
		in.Line = cmpOr(meta.Title, "Persona")
	}
	return in
}

func envelopeTaskCount(meta proto.PersonaEnvelope) int {
	count, err := strconv.ParseUint(meta.Args["count"], 10, min(53, strconv.IntSize-1))
	if err != nil {
		return len(meta.TodoIds)
	}
	return int(count)
}
