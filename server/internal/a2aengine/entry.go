package a2aengine

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strconv"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

// Session is an Agent session on one of the owner's computers, as the engine projects it.
type Session struct {
	Machine string
	Session string
	Title   string
	Agent   string
	Status  string
}

// SessionURL is the address of a Persona session inside Persona (the @ quote's), the interface of its projected card.
func SessionURL(machine, session string) string {
	return "persona://session/" + url.PathEscape(machine) + "/" + url.PathEscape(session)
}

// ProjectSession is a Persona session as an A2A agent: its card is made when asked (never stored), its one interface
// is PERSONA-RUNTIME at its session address, it is reached by the internal runtime binding and it is the owner's.
func ProjectSession(s Session) a2awire.AgentEntry {
	name := s.Title
	if name == "" {
		name = s.Session
	}
	streaming := false
	return a2awire.AgentEntry{
		Card: a2awire.AgentCard{
			Name: name, Description: s.Agent, Version: a2awire.Version,
			SupportedInterfaces: []a2awire.AgentInterface{{URL: SessionURL(s.Machine, s.Session),
				ProtocolBinding: a2awire.ProtocolPersonaRuntime, ProtocolVersion: a2awire.Version}},
			Capabilities:      a2awire.AgentCapabilities{Streaming: &streaming},
			DefaultInputModes: []string{"text/plain"}, DefaultOutputModes: []string{"text/plain"},
			Skills: []a2awire.AgentSkill{},
		},
		Address:   s.Machine + "/" + s.Session,
		Binding:   a2awire.BindingInternalRuntime,
		TrustZone: a2awire.TrustOwner,
	}
}

// UserMessage is the message Persona sends an agent: the text, structured input when there is any, and the skill
// the sender aimed at as metadata.skillHint.
func UserMessage(id, contextID, taskID, text string, input json.RawMessage, skillHint string) a2awire.Message {
	m := a2awire.Message{MessageID: id, ContextID: contextID, TaskID: taskID, Role: a2awire.RoleUser,
		Parts: []a2awire.Part{a2awire.TextPart(text)}}
	if in := bytes.TrimSpace(input); len(in) > 0 && !bytes.Equal(in, []byte("{}")) && !bytes.Equal(in, []byte("null")) {
		m.Parts = append(m.Parts, a2awire.DataPart(in))
	}
	if skillHint != "" {
		m.Metadata, _ = json.Marshal(map[string]string{"skillHint": skillHint})
	}
	return m
}

// PartsText is the readable text of parts: text parts as they are, data as JSON, a URL as itself, raw bytes by size.
func PartsText(parts []a2awire.Part) string {
	var b bytes.Buffer
	for i, p := range parts {
		if i > 0 {
			b.WriteByte('\n')
		}
		switch p.Kind() {
		case a2awire.PartText:
			b.WriteString(*p.Text)
		case a2awire.PartData:
			_ = json.Compact(&b, p.Data)
		case a2awire.PartURL:
			b.WriteString(*p.URL)
		case a2awire.PartRaw:
			b.WriteString("[" + p.MediaType + " " + strconv.Itoa(len(p.Raw)) + " bytes]")
		}
	}
	return b.String()
}
