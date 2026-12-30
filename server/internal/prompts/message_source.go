package prompts

import (
	"encoding/json"
	"html"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var messageContextRe = lazyre.New(`(?s)^\s*<persona-context\b([^>]*)>(.*?)</persona-context>\s*`)
var sourceKindRe = lazyre.New(`\bkind="message-source"`)

const segmentOncePrefix = "segment-once:"

// The canonical relay context (assistant/relay.md), then the Chinese one it rendered before: transcripts keep it.
// In both the body's groups are the sending conversation, the tool, the hop, the hop limit and the conversation to
// answer.
var relayTitleRe = lazyre.New(`\btitle="From the conversation “(.*?)”"`)
var relayBodyRe = lazyre.New(`^The user did not send this message: another Persona conversation \(([^\s()]+)\) sent it with (agent_send|conversation_send|conversation_new), hop ([0-9]+) of at most ([0-9]+)\.\nDo what it says\. To tell that conversation the result, send it back to ([^\s;]+) with (?:agent_send|conversation_send); do not reply just to acknowledge, so the two conversations do not message back and forth\.$`)
var legacyRelayTitleRe = lazyre.New(`\btitle="来自对话「(.*?)」"`)
var legacyRelayBodyRe = lazyre.New(`^这条消息不是用户本人发的，是 Persona 的另一段对话（([^\s（）]+)）用 (conversation_send|conversation_new) 发来的，第 ([0-9]+) 跳（最多 ([0-9]+) 跳）。\n按里面说的做。要把结果告诉那段对话就用 conversation_send 发回 ([^\s；]+)；只是确认收到就不要回，免得两段对话来回发。$`)

type messageSourceMetadata struct {
	proto.MessageSource
	Author  string `json:"author,omitempty"`
	RelayID string `json:"relay_id,omitempty"`
}

// PersonaAuthoredText records that Persona supplied the input. The model prompt
// and the delivery receipt retain their own formats.
func PersonaAuthoredText(text string) string {
	return personaAuthorContext() + text
}

// BeforePersonaAuthorship reconstructs an input queued before authorship was
// stored with the prompt, for an exact lookup of its existing delivery receipt.
func BeforePersonaAuthorship(text string) (string, bool) {
	return strings.CutPrefix(text, personaAuthorContext())
}

// KeepsRelayClientID preserves the logical client receipt used by relayed card answers and task notices.
func KeepsRelayClientID(original string) bool {
	meta, _, ok := ParsePersonaEnvelope(original)
	return ok && (meta.Channel == proto.EnvelopeChannelSystem && (meta.Kind == cardActionKind || meta.Kind == "ask_later") ||
		meta.Channel == proto.EnvelopeChannelSchedule && meta.Kind == "task_notice")
}

// PreviousInputText returns only formats that were previously written for this input.
// The Manager still matches each candidate against the complete stored receipt.
func PreviousInputText(original string) []string {
	if meta, body, ok := ParsePersonaEnvelope(original); ok && authoredSystemEnvelope(meta) {
		if marker := legacyDecisionMarker(meta.Kind); marker != "" {
			head, _, _ := strings.Cut(body, "\n")
			if head != marker {
				return nil
			}
			return []string{PersonaAuthoredText(body), body}
		}
		return []string{body}
	}
	return []string{original}
}

func personaAuthorContext() string {
	// Older readers require a kind to distinguish a provenance block from the
	// user sentinel. The author itself is consumed by transcript readers.
	return messageSourceText("", messageSourceMetadata{MessageSource: proto.MessageSource{Kind: "system"}, Author: "persona"})
}

// MessageSourceText persists provenance in the native transcript, not a short-lived
// echo cache. JSON's HTML escaping prevents a title from closing the context block.
func MessageSourceText(text string, source *proto.MessageSource) string {
	if source == nil || source.Kind == "" {
		return text
	}
	if existing, found := sourceMetadata(text); found && existing != nil {
		if *existing == *source {
			return text
		}
		if named := *existing; named.TurnID == "" {
			if named.TurnID = source.TurnID; named == *source {
				return withSourceTurnID(text, source.TurnID) // the sender's block, with the intent id it lacked
			}
		}
	}
	return messageSourceText(text, source)
}

// withSourceTurnID is text with turnID added to its leading message-source block, everything else as it was.
func withSourceTurnID(text, turnID string) string {
	offset := 0
	for {
		m := messageContextRe.FindStringSubmatchIndex(text[offset:])
		if m == nil {
			return text
		}
		if sourceKindRe.MatchString(text[offset+m[2] : offset+m[3]]) {
			var meta messageSourceMetadata
			if json.Unmarshal([]byte(strings.TrimSpace(text[offset+m[4]:offset+m[5]])), &meta) != nil {
				return text
			}
			meta.TurnID = turnID
			b, err := json.Marshal(meta)
			if err != nil {
				return text
			}
			return text[:offset+m[4]] + string(b) + text[offset+m[5]:]
		}
		offset += m[1]
	}
}

// RelayMessageText keeps a context-only relay identifiable when the transcript reader drops its context.
func RelayMessageText(text string, source *proto.MessageSource, id string) string {
	meta := messageSourceMetadata{RelayID: id}
	if source != nil {
		meta.MessageSource = *source
	}
	return messageSourceText(text, meta)
}

// RelayMessageID reads the id saved by RelayMessageText. The owner's provenance block takes precedence.
func RelayMessageID(text string) string {
	meta, _ := readSourceMetadata(text)
	if meta.Author == "user" {
		return ""
	}
	return meta.RelayID
}

// ScheduleDeliveryID is the client receipt used for a run sent to a coding agent.
func ScheduleDeliveryID(runID string) string { return "sched_" + runID }

func messageSourceText(text string, metadata any) string {
	b, err := json.Marshal(metadata)
	if err != nil {
		panic(err) // only fixed metadata structs are rendered
	}
	return render("shared/message_source", struct{ Metadata, Text string }{string(b), text})
}

// sourceMetadata returns the first leading provenance block, even if it says the
// author is the user. That sentinel prevents nested, user-pasted blocks impersonating
// an automated sender before client_msg_id arrives or on a user-started conversation.
func sourceMetadata(text string) (source *proto.MessageSource, found bool) {
	meta, found := readSourceMetadata(text)
	if meta.Author == "user" || meta.personaAuthored() || meta.Kind == "" {
		return nil, found
	}
	return &meta.MessageSource, true
}

func readSourceMetadata(text string) (messageSourceMetadata, bool) {
	for {
		m := messageContextRe.FindStringSubmatch(text)
		if m == nil {
			return messageSourceMetadata{}, false
		}
		// The private tab predates explicit authorship on quoted closeouts. Its audience survives echo expiry.
		if strings.TrimSpace(m[1]) == `kind="room-audience"` && strings.TrimSpace(m[0]) == strings.TrimSpace(RoomAudience("", true)) {
			return messageSourceMetadata{Author: "user"}, true
		}
		if sourceKindRe.MatchString(m[1]) {
			var meta messageSourceMetadata
			if json.Unmarshal([]byte(strings.TrimSpace(m[2])), &meta) != nil {
				return messageSourceMetadata{}, true // malformed explicit metadata must not become a guessed source
			}
			return meta, true
		}
		text = text[len(m[0]):]
	}
}

// ProtectUserMessage retains the user's words verbatim but marks suspicious pasted
// templates as theirs. Ordinary input needs no wrapper; client_msg_id protects it too.
func ProtectUserMessage(text string) string {
	meta, found := readSourceMetadata(text)
	if meta.Author == "user" {
		return text
	}
	head, _, _ := strings.Cut(injectedBody(text), "\n")
	_, envelope := parseEnvelopeHeader(head)
	_, peerMsg := PeerMessageWords(text)
	if found || envelope || peerMsg || cardExchangeInput(text, "") ||
		RolloverCheckpoint(text) != "" || ParseRelaySource(text) != nil || ParseInjected(text) != nil {
		return messageSourceText(text, struct {
			Author string `json:"author"`
		}{"user"})
	}
	return text
}

// ParseRelaySource recognizes only the complete canonical relay context. A title,
// an emoji, or ordinary words alone never establish conversation provenance.
func ParseRelaySource(text string) *proto.MessageSource {
	for {
		m := messageContextRe.FindStringSubmatch(text)
		if m == nil {
			return nil
		}
		title := relayTitleRe.FindStringSubmatch(m[1])
		body := relayBodyRe.FindStringSubmatch(strings.TrimSpace(m[2]))
		if title == nil || body == nil {
			title = legacyRelayTitleRe.FindStringSubmatch(m[1])
			body = legacyRelayBodyRe.FindStringSubmatch(strings.TrimSpace(m[2]))
		}
		if title != nil && strings.Contains(m[1], `kind="context"`) && body != nil && body[1] == body[5] {
			return &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: body[1], Title: html.UnescapeString(title[1])}
		}
		text = text[len(m[0]):]
	}
}

// ItemSource prefers explicit fields, then persisted provenance, then existing
// injected metadata and exact legacy templates. App messages with IDs accept
// only provenance from an A2A envelope bound to that ID. Item.From is a name.
func ItemSource(it proto.Item) *proto.MessageSource {
	if it.Source != nil && it.Source.Kind != "" {
		return it.Source
	}
	if it.Role != "user" || it.Kind != proto.KindText || it.From != "" {
		return proto.SourceFromInjected(it.Injected)
	}
	meta, found := readSourceMetadata(it.Text)
	if meta.protectsUser(found) {
		return nil
	}
	if found && !meta.personaAuthored() {
		source := &meta.MessageSource
		switch {
		case it.ClientMsgID == "":
			return source
		case (source.Kind == proto.SourceConversation || source.Kind == proto.SourceSupervision || source.Kind == proto.SourceRollover || source.Kind == proto.SourceRoom) &&
			source.TurnID != "" && it.ClientMsgID == segmentOncePrefix+source.TurnID:
			return source
		case source.Kind == proto.SourceConversation && strings.HasPrefix(it.ClientMsgID, proto.A2ADeliveryPrefix) && meta.RelayID == it.ClientMsgID:
			// Early A2A inputs kept the peer's machine only in the envelope.
			if source.MachineID == "" {
				if peer, ok := peerEnvelopeSource(it.Text); ok && peer.ID == it.ClientMsgID && peer.FromSession == source.ConversationID {
					source.MachineID = peer.Machine
				}
			}
			return source
		case scheduledSource(source):
			if it.ClientMsgID == ScheduleDeliveryID(source.ScheduleRunID) || scheduledInjection(TranscriptInjection(it)) {
				return source
			}
		}
	}
	if source := proto.SourceFromInjected(it.Injected); source != nil {
		return source
	}
	if it.ClientMsgID != "" || found {
		return nil
	}
	if source := ParseRelaySource(it.Text); source != nil {
		return source
	}
	return proto.SourceFromInjected(ParseInjected(it.Text))
}

func scheduledSource(source *proto.MessageSource) bool {
	return source.ScheduleRunID != "" && (source.Kind == proto.SourceFollowup || source.Kind == proto.SourcePatrol || source.Kind == "schedule")
}

// OwnerWords is what the owner wrote in text, or chose on a card. ok is false for a message Persona wrote or brought: its
// envelope says so whatever id the transcript gives it, and a node has given one the id of the owner's message beside it.
func OwnerWords(text string) (words string, ok bool) {
	body := injectedBody(text)
	if UserAuthoredContext(text) {
		return body, true // an envelope in it is one the owner pasted
	}
	if meta, found := readSourceMetadata(text); found && meta.Kind == proto.SourceConversation {
		return "", false
	}
	if _, peer := PeerMessageWords(text); peer {
		return "", false
	}
	if env, said, enveloped := ParsePersonaEnvelope(body); enveloped {
		return said, env.State == "ask_answered"
	}
	return text, true
}

// UserAuthoredContext marks a protected user message for other legacy classifiers.
func UserAuthoredContext(text string) bool {
	meta, found := readSourceMetadata(text)
	return meta.protectsUser(found)
}

// PersonaAuthoredContext identifies inputs explicitly marked as written by Persona.
func PersonaAuthoredContext(text string) bool {
	meta, _ := readSourceMetadata(text)
	return meta.personaAuthored()
}

func (meta messageSourceMetadata) protectsUser(found bool) bool {
	return found && (meta.Author == "user" || meta.Kind == "")
}

func (meta messageSourceMetadata) personaAuthored() bool {
	return meta.Author == "persona" && meta.Kind == "system"
}

func peerEnvelopeSource(text string) (proto.PersonaEnvelope, bool) {
	head, _, _ := strings.Cut(injectedBody(text), "\n")
	meta, ok := parseEnvelopeHeader(head)
	return meta, ok && meta.Channel == proto.EnvelopeChannelA2a
}
