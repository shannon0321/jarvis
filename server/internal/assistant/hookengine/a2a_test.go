package hookengine

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// Under the owner's brake there is no engine: every exchange passes as written.
func TestNoEngineLetsAnExchangeThrough(t *testing.T) {
	var e *Engine
	p := hookwire.A2APayload{PeerKind: hookwire.PeerExternal, PeerID: "helper", Text: "as written"}
	fits := func(string) bool { return false }
	for name, judge := range map[string]func() (string, error){
		"a send": func() (string, error) {
			return e.SendA2A(t.Context(), hookwire.SessionContext{}, hookwire.CausalContext{}, p, fits, nil)
		},
		"a report": func() (string, error) {
			return e.AdmitA2A(t.Context(), hookwire.SessionContext{}, hookwire.CausalContext{}, p, fits)
		},
	} {
		if text, err := judge(); text != p.Text || err != nil {
			t.Errorf("%s: %q, %v", name, text, err)
		}
	}
	e.ReceivedA2A(hookwire.SessionContext{}, hookwire.CausalContext{}, p)
}
