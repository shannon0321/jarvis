package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// conversationsRequest answers assistant.conversations and assistant.messages; false for any other method.
func (s *Service) conversationsRequest(ctx context.Context, method string, params json.RawMessage) (any, bool, error) {
	switch method {
	case assistantwire.MethodExtensionTrustForget: // an extension was removed (extension_trust.go)
		var p assistantwire.ExtensionTrustForget
		if err := strictParams(method, params, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{}, true, s.forgetExtensionTrust(ctx, p.Extension)
	case assistantwire.MethodAssistantExtensionRead: // one of them for an extension the extension manager names
		var e assistantwire.AssistantExtensionRead
		if err := strictParams(method, params, &e); err != nil {
			return nil, true, err
		}
		switch e.Method {
		case assistantwire.MethodAssistantConversations, assistantwire.MethodAssistantMessages, assistantwire.MethodAssistantMemory:
		default:
			return nil, true, conversationsInvalid(method, "method must be an assistant read")
		}
		if len(e.Params) == 0 {
			e.Params = json.RawMessage("{}")
		}
		out, _, err := s.conversationsRequest(s.withExtensionReader(ctx, e.Extension), e.Method, e.Params)
		return out, true, err
	case assistantwire.MethodAssistantConversations:
		var p assistantwire.AssistantConversationsParams
		if err := strictParams(method, params, &p); err != nil {
			return nil, true, err
		}
		out, err := s.conversation.ExtensionConversations(ctx, p)
		return out, true, err
	case assistantwire.MethodAssistantMessages:
		var p assistantwire.AssistantMessagesParams
		if err := strictParams(method, params, &p); err != nil {
			return nil, true, err
		}
		out, err := s.conversation.ExtensionMessages(ctx, p)
		return out, true, err
	case assistantwire.MethodAssistantEntriesList:
		var p assistantwire.AssistantEntriesParams
		if err := strictParams(method, params, &p); err != nil {
			return nil, true, err
		}
		personal, err := s.extensionEntriesPersonal(ctx)
		if err != nil {
			return nil, true, err
		}
		out, err := s.listEntries(ctx, p, personal)
		return out, true, err
	case assistantwire.MethodAssistantMemory:
		var p assistantwire.AssistantMemoryParams
		if err := strictParams(method, params, &p); err != nil {
			return nil, true, err
		}
		out, err := s.extensionMemory(ctx, p)
		return out, true, err
	}
	return nil, false, nil
}

func strictParams(method string, raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		msg := err.Error()
		if strings.Contains(msg, "unknown field") {
			if fields := acceptedJSONFields(out); len(fields) > 0 {
				msg += " (accepted fields: " + strings.Join(fields, ", ") + ")"
			}
		}
		return conversationsInvalid(method, msg)
	}
	return nil
}

func acceptedJSONFields(out any) []string {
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

func conversationsCallError(err error) error { return conversation.ReadError(err, ErrNoDevice) }

func conversationsInvalid(method, message string) error {
	return conversation.InvalidParams(method, message)
}

func extensionMessage(it proto.Item) (assistantwire.AssistantMessage, bool) {
	return conversation.ExtensionMessage(it)
}

type conversationHost struct{ s *Service }

func (h conversationHost) AssistantRoute(ctx context.Context) (machine, main string) {
	cfg := h.s.settings(ctx)
	return cfg.MachineID, cfg.Main
}

func (h conversationHost) ConversationSessions(ctx context.Context, machine string) ([]proto.Session, error) {
	return h.s.sessions(ctx, machine)
}

func (h conversationHost) ListedConversation(machine, id string) (proto.Session, bool) {
	return h.s.listedSession(machine, id)
}

func (h conversationHost) ConversationSpace(session proto.Session) string {
	return spaceOf(session)
}

func (h conversationHost) ConversationName(c proto.Session, main string) string {
	return conversationName(c, main)
}

func (h conversationHost) ConversationLocation(ctx context.Context) *time.Location {
	return h.s.location(ctx)
}

func (h conversationHost) CanReadConversation(ctx context.Context, c proto.Session) bool {
	// A shared chat's holds a colleague's words and the owner's private notes on them: no extension reads it.
	return !h.s.isGuest(ctx, c.MachineID, c.SessionID) && !h.s.extensionHidesConversation(ctx, c) && !h.s.isRoomConversation(ctx, c.SessionID)
}

func (h conversationHost) ConversationOrigins() func(string) string {
	origins, _ := h.s.conversationOrigins()
	return func(id string) string { return origins[id].origin }
}

func (h conversationHost) ConversationStarted(id string) time.Time {
	_, at := h.s.titleOf(id)
	return at
}

func (h conversationHost) CheckExtensionConversation(ctx context.Context, machine, id string) (bool, error) {
	row, ok, err := h.s.deletedConversation(ctx, machine, id)
	if err == nil && ok && row.Space == "" {
		return true, h.s.conversationAvailable(ctx, row.Machine, row.ID)
	}
	return false, err
}

func (h conversationHost) ReadConversation(ctx context.Context, machine, id string, window conversation.ReadWindow) (conversation.Page, error) {
	p := map[string]any{"session_id": id, "lazy_images": true}
	if window.AfterSeq != nil {
		p["after_seq"] = *window.AfterSeq
	} else {
		p["turns"] = window.Turns
	}
	var page conversation.Page
	err := h.s.call(ctx, machine, DeviceSessionItems, p, &page)
	return page, err
}

func (s *Service) newConversationDomain() *conversation.Domain {
	host := conversationHost{s}
	return conversation.New(conversation.Dependencies{
		Catalog: host, Extension: host, Transcript: host, Notices: host,
		NoDevice: ErrNoDevice, Now: time.Now, Logf: s.logf,
	})
}
