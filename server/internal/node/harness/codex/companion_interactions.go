package codex

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type activeCard struct {
	id          string
	turn        string
	cancel      context.CancelFunc
	nonBlocking bool
}

func (p *companion) requestCard(s *companionSession, message Message) {
	r := p.r
	switch message.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/tool/requestUserInput",
		"item/permissions/requestApproval", "mcpServer/elicitation/request", "execCommandApproval", "applyPatchApproval":
	default:
		r.unhandledWithSeverity(s, message.Method, "", "unknown_server_request", proto.NoticeSeverityWarning)
		p.wire.ReplyError(message.ID, -32601, "Method not found")
		return
	}
	var params CardRequest
	legacy := message.Method == "execCommandApproval" || message.Method == "applyPatchApproval"
	valid := false
	if legacy {
		params, valid = legacyRequest(message.Method, message.Params)
	} else if json.Unmarshal(message.Params, &params) == nil {
		valid = params.ItemID != ""
		if message.Method == "mcpServer/elicitation/request" {
			valid = params.ServerName != ""
		}
	}
	if s == nil || !valid {
		r.unhandledWithSeverity(s, message.Method, "", "invalid_server_request", proto.NoticeSeverityWarning)
		p.wire.ReplyError(message.ID, -32602, "Invalid params")
		return
	}
	key := string(message.ID)
	r.mu.Lock()
	if reply, ok := toolApproval(s, message.Method, params); ok {
		r.mu.Unlock()
		p.wire.Reply(message.ID, reply)
		return
	}
	now := r.cfg.Clock.Now().UTC()
	hash := sha256.Sum256([]byte(s.row.SessionID + "\x00" + key + "\x00" + cmp.Or(params.ItemID, params.ElicitationID, params.ServerName)))
	card := proto.Interaction{ID: fmt.Sprintf("ix_%x", hash[:16]), SessionID: s.row.SessionID, Cwd: s.row.Cwd,
		Agent: r.cfg.Dialect, Kind: proto.IxPermission, ToolUseID: params.ItemID, Summary: params.Reason,
		CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute), CanCancel: true}
	switch message.Method {
	case "mcpServer/elicitation/request":
		if !params.ElicitationCard(&card) {
			r.mu.Unlock()
			switch params.Mode {
			case "openai/userVerification", "openai/form", "openaiForm":
				p.wire.Reply(message.ID, map[string]any{"action": "decline", "content": nil, "_meta": nil})
			default:
				r.unhandledWithSeverity(s, message.Method, "", "invalid_server_request", proto.NoticeSeverityWarning)
				p.wire.ReplyError(message.ID, -32602, "Invalid params")
			}
			return
		}
	default:
		if message.Method == "item/tool/requestUserInput" && !params.ValidQuestions() {
			r.mu.Unlock()
			r.unhandledWithSeverity(s, message.Method, "", "invalid_questions", proto.NoticeSeverityWarning)
			p.wire.ReplyError(message.ID, -32602, "Invalid questions")
			return
		}
		params.PopulateCard(message.Method, &card, nil)
	}
	blocking := message.Method != "item/tool/requestUserInput" || params.IsBlocking == nil || *params.IsBlocking
	p.startCardLocked(s, key, params.TurnID, card, blocking, func(ctx context.Context, res proto.Resolution, err error) {
		if err != nil {
			res = proto.Resolution{}
		}
		switch message.Method {
		case "mcpServer/elicitation/request":
			p.wire.Reply(message.ID, ElicitationReply(card.Elicitation, res, err))
		case "item/tool/requestUserInput":
			p.wire.Reply(message.ID, params.QuestionReply(res))
		case "item/permissions/requestApproval":
			p.wire.Reply(message.ID, params.PermissionReply(res, false))
		default:
			p.wire.Reply(message.ID, executionReply(message.Method, res.Allowed()))
		}
	})
	r.unlockAndSend()
}

func executionReply(method string, allow bool) map[string]string {
	accept, decline := "accept", "decline"
	if method == "execCommandApproval" || method == "applyPatchApproval" {
		accept, decline = "approved", "abort"
	}
	if allow {
		return map[string]string{"decision": accept}
	}
	return map[string]string{"decision": decline}
}

func (s *companionSession) blockedByCard() bool {
	for _, c := range s.cards {
		if !c.nonBlocking {
			return true
		}
	}
	return false
}

// startCardLocked registers the request before a resolution or turn end can retire it.
// Only the current card may write to the app-server, serialized with session input.
func (p *companion) startCardLocked(s *companionSession, key, turn string, card proto.Interaction, blocking bool, reply func(context.Context, proto.Resolution, error)) {
	r := p.r
	if _, exists := s.cards[key]; exists {
		return
	}
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Minute)
	s.cards[key] = activeCard{id: card.ID, turn: turn, cancel: cancel, nonBlocking: !blocking}
	if blocking {
		s.row.Status = proto.StatusBlocked
		if s.ready {
			r.publishLocked()
		}
	}
	go func() {
		defer cancel()
		var res proto.Resolution
		err := r.callHost(ctx, "interaction.create", map[string]any{"interaction": card}, &res)
		s.op.Lock()
		defer s.op.Unlock()
		r.mu.Lock()
		if s.cards[key].id != card.ID {
			r.mu.Unlock()
			return
		}
		if err != nil {
			p.cancelCardLocked(s, key)
		} else {
			s.removeCard(key)
		}
		if s.ready && blocking {
			r.publishLocked()
		}
		r.unlockAndSend()
		reply(ctx, res, err)
	}()
}

// asyncQuestionLocked handles the notification form, which has no JSON-RPC
// request id. The answer is a correlated message even after this turn ends.
func (p *companion) asyncQuestionLocked(s *companionSession, item nativeItem) {
	if _, seen := s.live[item.ID]; seen {
		return
	}
	key := "async:" + item.ID
	hash := sha256.Sum256([]byte(s.row.SessionID + "\x00" + key))
	card, ok := AsyncQuestion(s.row.SessionID, s.row.Cwd, fmt.Sprintf("ix_%x", hash[:16]), item.ID, item.Raw, p.r.cfg.Clock.Now(), 10*time.Minute)
	if !ok {
		return
	}
	p.startCardLocked(s, key, "", card, false, func(ctx context.Context, res proto.Resolution, err error) {
		if err != nil || res.Cancel || res.Dismiss {
			return
		}
		text := transcript.CodexQuestionReply(item.ID, card.Questions, res.Answers)
		if text == "" {
			return
		}
		if _, err := p.r.send(ctx, s, runtimeParams{Text: text, MessageID: card.ID, answer: true}, "session.send"); err != nil {
			p.r.unhandledWithSeverity(s, "item/completed", item.Type, "question_answer_failed", proto.NoticeSeverityWarning)
		}
	})
}

func buildCodexElicitation(mode, message, id, rawURL string, rawSchema json.RawMessage) (*proto.Elicitation, bool) {
	switch mode {
	case "form", "openai/form", "openaiForm":
		normalized, ok := normalizeElicitationSchema(rawSchema)
		if !ok {
			return nil, false
		}
		return &proto.Elicitation{Mode: "form", Message: message, ID: id, RequestedSchema: normalized}, true
	case "url":
		u, err := url.Parse(rawURL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || id == "" {
			return nil, false
		}
		return &proto.Elicitation{Mode: "url", Message: message, ID: id, URL: rawURL}, true
	default:
		return nil, false
	}
}

func normalizeElicitationSchema(raw json.RawMessage) (json.RawMessage, bool) {
	var schema map[string]any
	if json.Unmarshal(raw, &schema) != nil || schema["type"] != "object" {
		return nil, false
	}
	stripNilMapValues(schema)
	if props, ok := schema["properties"].(map[string]any); ok {
		for _, val := range props {
			prop, ok := val.(map[string]any)
			if !ok {
				continue
			}
			stripNilMapValues(prop)
			normalizeTitledConstOptions(prop, "oneOf")
			if prop["type"] == "array" {
				if items, ok := prop["items"].(map[string]any); ok {
					stripNilMapValues(items)
					normalizeTitledConstOptions(items, "anyOf")
				}
			}
		}
	}
	out, err := json.Marshal(schema)
	if err != nil {
		return nil, false
	}
	return out, true
}

func stripNilMapValues(m map[string]any) {
	for k, v := range m {
		if v == nil {
			delete(m, k)
		}
	}
}

func normalizeTitledConstOptions(schema map[string]any, key string) {
	list, ok := schema[key].([]any)
	if !ok || len(list) == 0 {
		return
	}
	values := make([]string, 0, len(list))
	labels := make([]string, 0, len(list))
	for _, entry := range list {
		option, ok := entry.(map[string]any)
		if !ok {
			return
		}
		value, okV := option["const"].(string)
		title, okT := option["title"].(string)
		if !okV || !okT {
			return
		}
		values = append(values, value)
		labels = append(labels, title)
	}
	delete(schema, key)
	if _, hasType := schema["type"]; !hasType {
		schema["type"] = "string"
	}
	schema["enum"] = values
	schema["enumNames"] = labels
}

// ElicitationReply forwards only explicit owner form and link responses.
func ElicitationReply(elicit *proto.Elicitation, res proto.Resolution, err error) map[string]any {
	if err == nil && !res.Cancel && !res.Dismiss && res.AnsweredBy == "" && res.Action == "accept" {
		if elicit != nil && elicit.Mode == "form" {
			content := res.Content
			if content == nil {
				content = map[string]any{}
			}
			return map[string]any{"action": "accept", "content": content, "_meta": nil}
		}
		return map[string]any{"action": "accept", "content": nil, "_meta": nil}
	}
	if err == nil && (res.Action == "decline" || res.Dismiss && !res.Cancel) {
		return map[string]any{"action": "decline", "content": nil, "_meta": nil}
	}
	return map[string]any{"action": "cancel", "content": nil, "_meta": nil}
}

func (p *companion) cancelCardLocked(s *companionSession, key string) {
	if card, ok := s.cards[key]; ok {
		s.removeCard(key)
		card.cancel()
		p.r.notifyLocked("interaction.cancel", map[string]string{"id": card.id, "session_id": s.row.SessionID})
	}
}

func (s *companionSession) removeCard(key string) {
	delete(s.cards, key)
	if s.row.Status == proto.StatusBlocked && !s.blockedByCard() {
		s.row.Status = proto.StatusIdle
		if s.turn != "" {
			s.row.Status = proto.StatusWorking
		}
	}
}

func (p *companion) cancelCardsLocked(s *companionSession, turn string) {
	for key, card := range s.cards {
		if turn == "" || card.turn == turn {
			p.cancelCardLocked(s, key)
		}
	}
}
