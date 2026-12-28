package voice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeUpstream is a GPT-Live service: it records what it was sent and answers with what a test scripts.
type fakeUpstream struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	got     []map[string]any
	headers []http.Header
	conns   []*websocket.Conn
	frames  chan map[string]any
	// onFrame answers one frame (the first is the session start).
	onFrame func(u *fakeUpstream, c *websocket.Conn, f map[string]any)
}

func newFakeUpstream(t *testing.T, onFrame func(u *fakeUpstream, c *websocket.Conn, f map[string]any)) *fakeUpstream {
	u := &fakeUpstream{t: t, onFrame: onFrame, frames: make(chan map[string]any, 1024)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/live/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, `{"error":{"message":"no"}}`, http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"models":[{"id":"m1","displayName":"Model One"},{"id":"m2"}]}`)
	})
	mux.HandleFunc("GET /v1/live/voices", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"voices":[{"id":"v_`+r.URL.Query().Get("model")+`","name":"V"}],"defaultVoice":"v_x"}`)
	})
	mux.HandleFunc("GET /v1/live", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		c.SetReadLimit(1 << 20)
		u.mu.Lock()
		u.headers = append(u.headers, r.Header.Clone())
		u.conns = append(u.conns, c)
		u.mu.Unlock()
		for {
			_, b, err := c.Read(context.Background())
			if err != nil {
				return
			}
			var f map[string]any
			_ = json.Unmarshal(b, &f)
			u.mu.Lock()
			u.got = append(u.got, f)
			u.mu.Unlock()
			if f["type"] != "session.input_audio.append" && f["type"] != "input_audio.append" {
				u.frames <- f
			}
			u.onFrame(u, c, f)
		}
	})
	u.srv = httptest.NewServer(mux)
	t.Cleanup(u.srv.Close)
	return u
}

func (u *fakeUpstream) url() string { return "ws" + strings.TrimPrefix(u.srv.URL, "http") + "/v1/live" }

func (u *fakeUpstream) send(c *websocket.Conn, v any) {
	b, _ := json.Marshal(v)
	_ = c.Write(context.Background(), websocket.MessageText, b)
}

// next is the next frame the service got that is not audio, of type typ.
func (u *fakeUpstream) next(typ string) map[string]any {
	u.t.Helper()
	return u.nextMatch(typ, func(f map[string]any) bool { return f["type"] == typ })
}

// nextMatch is the next frame the service got that matches (what is described in a failure).
func (u *fakeUpstream) nextMatch(what string, match func(map[string]any) bool) map[string]any {
	u.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f := <-u.frames:
			if match(f) {
				return f
			}
		case <-deadline:
			u.t.Fatalf("the service never got %s", what)
		}
	}
}

// app is the phone's side of a conversation.
type app struct {
	t      *testing.T
	c      *websocket.Conn
	frames chan map[string]any
	audio  chan []byte
	mu     sync.Mutex
	types  map[string]bool // every frame type it got
}

// dialApp opens a conversation the way the hub forwards one (header: the caller's X-Persona-* it sets).
func dialApp(t *testing.T, pl *Plugin, start map[string]any, header ...http.Header) *app {
	t.Helper()
	srv := httptest.NewServer(pl.Handler())
	t.Cleanup(srv.Close)
	opts := &websocket.DialOptions{}
	if len(header) > 0 {
		opts.HTTPHeader = header[0]
	}
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws", opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	a := &app{t: t, c: c, frames: make(chan map[string]any, 1024), audio: make(chan []byte, 1024), types: map[string]bool{}}
	go func() {
		for {
			typ, b, err := c.Read(context.Background())
			if err != nil {
				close(a.frames)
				return
			}
			if typ == websocket.MessageBinary {
				a.audio <- b
				continue
			}
			var f map[string]any
			_ = json.Unmarshal(b, &f)
			ft, _ := f["type"].(string)
			a.mu.Lock()
			a.types[ft] = true
			a.mu.Unlock()
			a.frames <- f
		}
	}()
	if start != nil { // nil: the test sends it when it likes
		a.send(start)
	}
	return a
}

func (a *app) send(v any) {
	b, _ := json.Marshal(v)
	_ = a.c.Write(context.Background(), websocket.MessageText, b)
}

// until reads the app's frames until one matches.
func (a *app) until(match func(map[string]any) bool) map[string]any {
	a.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f, ok := <-a.frames:
			if !ok {
				a.t.Fatal("the plugin closed the conversation")
			}
			if match(f) {
				return f
			}
		case <-deadline:
			a.t.Fatal("timed out waiting for a frame")
		}
	}
}

// protocolOne: the app got only protocol 1's frames: no run, ask or link.
func (a *app) protocolOne() {
	a.t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	for typ := range a.types {
		switch typ {
		case "ready", "transcript", "tool", "error", "clear":
		default:
			a.t.Errorf("a %s frame on protocol 1", typ)
		}
	}
}

func ofType(typ string) func(map[string]any) bool {
	return func(f map[string]any) bool { return f["type"] == typ }
}

func finalLine(role, text string) func(map[string]any) bool {
	return func(f map[string]any) bool {
		return f["type"] == "transcript" && f["role"] == role && f["final"] == true && f["text"] == text
	}
}

func testPlugin(t *testing.T, cfg Config, hub *httptest.Server) *Plugin {
	t.Helper()
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
	var w io.Writer = io.Discard
	if os.Getenv("VOICE_TEST_LOG") != "" { // the plugin's log, when a test is being looked into
		w = os.Stderr
	}
	pl := New(cfg, hub.URL, "hubtoken", log.New(w, t.Name()+": ", 0))
	// Its conversations are over (their apps hung up first: cleanups run last first) before the test's tunables are
	// set back and the next test sets its own: their loops read them.
	t.Cleanup(func() {
		for deadline := time.Now().Add(10 * time.Second); pl.active.Load() > 0 && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
	})
	return pl
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func TestCodexDialect(t *testing.T) {
	hub := newFakeHub(t)
	up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
		switch f["type"] {
		case "session.update":
			u.send(c, map[string]any{"type": "session.started", "session": map[string]any{"id": "s1"}})
			u.send(c, map[string]any{"type": "input_transcript.added", "item": map[string]any{"text": "帮我"}})
			u.send(c, map[string]any{"type": "input_transcript.added", "item": map[string]any{"text": "查日程"}})
			u.send(c, map[string]any{"type": "turn.done", "turn": map[string]any{"role": "user", "transcript": "帮我查日程"}})
			u.send(c, map[string]any{"type": "output_transcript.added", "item": map[string]any{"text": "好的"}})
			u.send(c, map[string]any{"type": "output_audio.delta", "audio": b64([]byte{7, 7})})
			u.send(c, map[string]any{"type": "turn.done", "turn": map[string]any{"role": "assistant", "transcript": "好的，我去查。"}})
			u.send(c, map[string]any{"type": "delegation.created", "item": map[string]any{
				"id": "h1", "type": "delegation", "target": "client", "content": []map[string]string{{"type": "input_text", "text": "查明天的日程"}},
			}})
		}
	})
	pl := testPlugin(t, Config{Providers: []Provider{{ID: "codex", URL: up.url(), Dialect: DialectCodex, Key: "k"}}}, hub.server(t))
	a := dialApp(t, pl, map[string]any{"type": "start", "voice": "cove"})
	ready := a.until(ofType("ready"))
	if ready["input_rate"] != float64(24000) || ready["output_rate"] != float64(24000) || ready["model"] != "codex/gpt-live-1-codex" {
		t.Fatalf("ready: %v", ready)
	}
	upd := up.next("session.update")["session"].(map[string]any)
	if upd["model"] != nil || upd["delegation"].(map[string]any)["type"] != "client" || upd["audio"].(map[string]any)["output"].(map[string]any)["voice"] != "cove" {
		t.Fatalf("session.update: %v", upd)
	}
	h := up.headers[0]
	if h.Get("Openai-Alpha") != "quicksilver=v2" || h.Get("Authorization") != "Bearer k" {
		t.Fatalf("headers: %v", h)
	}
	a.until(finalLine("user", "帮我查日程"))
	a.until(finalLine("assistant", "好的，我去查。"))

	// The result in 500-byte pieces on the speakable channel; nothing before it.
	var result strings.Builder
	for !strings.Contains(result.String(), "</agent_output>") {
		f := up.next("delegation.context.append")
		if f["delegation_item_id"] != "h1" || f["channel"] != "speakable" {
			t.Fatalf("result: %v", f)
		}
		text := f["content"].([]any)[0].(map[string]any)["text"].(string)
		if len(text) > codexAppendBytes {
			t.Fatalf("a piece of %d bytes", len(text))
		}
		result.WriteString(text)
	}
	if !strings.Contains(result.String(), "明天下午三点有会") {
		t.Fatalf("result: %s", result.String())
	}
	if msgs := hub.messages(); len(msgs) != 1 || !strings.HasPrefix(msgs[0].Text, "查明天的日程") {
		t.Fatalf("main conversation got %+v", msgs)
	}
	// The socket's URL names the model.
	if !strings.Contains(up.srv.URL, "127.0.0.1") {
		t.Fatal(up.srv.URL)
	}

	// Microphone audio as input_audio.append.
	_ = a.c.Write(context.Background(), websocket.MessageBinary, []byte{5})
	deadline := time.Now().Add(5 * time.Second)
	for {
		up.mu.Lock()
		found := false
		for _, g := range up.got {
			found = found || (g["type"] == "input_audio.append" && g["audio"] == b64([]byte{5}))
		}
		up.mu.Unlock()
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no input_audio.append")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestReconnectTellsTheNewSessionWhatWasSaid(t *testing.T) {
	hub := newFakeHub(t)
	var sessions int
	up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
		if f["type"] != "session.start" {
			return
		}
		u.mu.Lock()
		sessions++
		n := sessions
		u.mu.Unlock()
		u.send(c, map[string]any{"type": "session.started", "session": map[string]any{}})
		if n == 1 {
			u.send(c, map[string]any{"type": "session.input_transcript.delta", "delta": "记住数字七"})
			u.send(c, map[string]any{"type": "session.output_transcript.delta", "delta": "好的，记住了。"})
			u.send(c, map[string]any{"type": "response.event", "delegation_id": "r1", "event": map[string]any{"type": "response.completed"}})
			_ = c.Close(websocket.StatusGoingAway, "upstream restarts")
		}
	})
	pl := testPlugin(t, Config{Providers: []Provider{{ID: "rt", URL: up.url(), Models: []string{"m1"}}}}, hub.server(t))
	a := dialApp(t, pl, map[string]any{"type": "start"})
	a.until(ofType("ready"))
	a.until(func(f map[string]any) bool {
		return f["type"] == "tool" && f["id"] == "reconnect" && f["done"] == false
	})
	a.until(func(f map[string]any) bool { return f["type"] == "tool" && f["id"] == "reconnect" && f["done"] == true })
	up.next("session.start")
	second := up.next("session.start")["session"].(map[string]any)["instructions"].(string)
	if !strings.Contains(second, "The voice connection just dropped") || !strings.Contains(second, "the user: 记住数字七") || !strings.Contains(second, "You: 好的，记住了。") {
		t.Fatalf("second session's instructions: %s", second)
	}
}

func TestModelsAcrossProviders(t *testing.T) {
	hub := newFakeHub(t)
	up := newFakeUpstream(t, func(*fakeUpstream, *websocket.Conn, map[string]any) {})
	pl := testPlugin(t, Config{Providers: []Provider{
		{ID: "rt", Name: "公司", URL: up.url(), Key: "k"},
		{ID: "codex", Name: "Codex", URL: "wss://gateway.example.com/v1/live", Dialect: DialectCodex},
	}}, hub.server(t))
	srv := httptest.NewServer(pl.Handler())
	defer srv.Close()
	get := func(path string, out any) int {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_ = json.NewDecoder(res.Body).Decode(out)
		return res.StatusCode
	}
	var models struct {
		Models  []ModelChoice
		Default string
	}
	get("/models", &models)
	want := []ModelChoice{{"rt/m1", "Model One · 公司"}, {"rt/m2", "m2 · 公司"}, {"codex/gpt-live-1-codex", "gpt-live-1-codex · Codex"}}
	if len(models.Models) != 3 || models.Models[0] != want[0] || models.Models[1] != want[1] || models.Models[2] != want[2] || models.Default != "rt/m1" {
		t.Fatalf("%+v", models)
	}
	var voices voiceList
	get("/voices?model=rt/m2", &voices)
	if len(voices.Voices) != 1 || voices.Voices[0].ID != "v_m2" || voices.Default != "v_x" {
		t.Fatalf("%+v", voices)
	}
	get("/voices?model=codex/gpt-live-1-codex", &voices)
	if voices.Default != "cove" || len(voices.Voices) != len(codexVoices) {
		t.Fatalf("%+v", voices)
	}
	if code := get("/voices?model=nope/x", &voices); code != http.StatusNotFound {
		t.Fatalf("unknown provider: %d", code)
	}
	if code := get("/voices?model=bad", &voices); code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", code)
	}
}

func TestStartFailureIsFatal(t *testing.T) {
	hub := newFakeHub(t)
	up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
		u.send(c, map[string]any{"type": "error", "error": map[string]any{"message": "unknown model", "code": "invalid_request"}})
	})
	pl := testPlugin(t, Config{Providers: []Provider{{ID: "rt", URL: up.url(), Models: []string{"m1"}}}}, hub.server(t))
	a := dialApp(t, pl, map[string]any{"type": "start", "model": "rt/zzz"})
	f := a.until(ofType("error"))
	if f["fatal"] != true || !strings.Contains(f["message"].(string), "unknown model") {
		t.Fatalf("%v", f)
	}
}

func TestClipTokens(t *testing.T) {
	cjk := strings.Repeat("字", 600)
	if got := clipTokens(cjk, 450); len([]rune(got)) != 451 || !strings.HasSuffix(got, "…") {
		t.Fatalf("%d runes", len([]rune(got)))
	}
	if got := clipTokens("short", 450); got != "short" {
		t.Fatal(got)
	}
	for _, c := range chunkBytes(strings.Repeat("中a", 400), 500) {
		if len(c) > 500 || !strings.HasPrefix(c, "中") && !strings.HasPrefix(c, "a") {
			t.Fatalf("chunk of %d bytes: %q…", len(c), c[:6])
		}
	}
}

func TestConfigValidation(t *testing.T) {
	for _, bad := range []Config{
		{},
		{Providers: []Provider{{ID: "Bad", URL: "wss://x"}}},
		{Providers: []Provider{{ID: "a", URL: "https://x"}}},
		{Providers: []Provider{{ID: "a", URL: "wss://x", Dialect: "other"}}},
		{Providers: []Provider{{ID: "a", URL: "wss://x"}, {ID: "a", URL: "wss://y"}}},
		{Providers: []Provider{{ID: "a", URL: "wss://x", InputRate: 8000}}},
	} {
		if err := bad.validate(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

// The voice says who it is by the assistant's own name, as the hub's view has it when the session starts.
func TestTheVoiceSaysWhoItIsByTheAssistantsName(t *testing.T) {
	for name, want := range map[string]string{"Friday": "You are Friday, the user's personal assistant", "": "You are Persona, the user's personal assistant"} {
		hub := newFakeHub(t)
		hub.name = name
		up := newFakeUpstream(t, func(u *fakeUpstream, c *websocket.Conn, f map[string]any) {
			if f["type"] == "session.start" {
				u.send(c, map[string]any{"type": "session.started", "session": map[string]any{}})
			}
		})
		pl := testPlugin(t, Config{Providers: []Provider{{ID: "rt", URL: up.url(), Models: []string{"m1"}}}}, hub.server(t))
		a := dialApp(t, pl, map[string]any{"type": "start"})
		a.until(ofType("ready"))
		if got := up.next("session.start")["session"].(map[string]any)["instructions"].(string); !strings.Contains(got, want) {
			t.Errorf("name %q: instructions lack %q: %s", name, want, got)
		}
	}
}
