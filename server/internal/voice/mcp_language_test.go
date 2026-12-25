package voice

import (
	"net/http"
	"testing"

	"github.com/coder/websocket"

	"github.com/shannon0321/jarvis/server/internal/extwire"
)

// The marks the model hands a bound conversation (Status:, Stop:, Answer:) are told in English; the ones older
// versions told it in Chinese are still understood.
func TestHandoverMarksParse(t *testing.T) {
	for prefix, want := range map[string]string{"Status:": "status", "Stop:": "stop", "Answer:": "answer",
		"状态：": "status", "停止：": "stop", "回答：": "answer"} {
		kind, rest := splitMark(prefix + "source text")
		if kind != want || rest != "source text" {
			t.Fatalf("instruction prefix %s no longer parses", prefix)
		}
	}
}

// A session starts with no function tools, in any language, and its instructions name none: the model hands work
// over as delegations only.
func TestSessionDeclaresNoTools(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			hub := newFakeHub(t)
			up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
				if f["type"] == "session.start" {
					u.send(c, map[string]any{"type": "session.started", "session": map[string]any{}})
				}
			})
			pl := testPlugin(t, Config{Providers: []Provider{{ID: "custom", URL: up.url(), Models: []string{"m1"}}}}, hub.server(t))
			a := dialApp(t, pl, map[string]any{"type": "start", "model": "custom/m1"}, http.Header{extwire.HeaderLang: {lang}})
			a.until(ofType("ready"))
			start := up.next("session.start")["session"].(map[string]any)
			if _, ok := start["tools"]; ok {
				t.Fatalf("the session declared tools: %v", start["tools"])
			}
		})
	}
}
