package node

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// promptLands makes the transcript of the session claude was started with (--session-id) get the user's message
// after the try-th agent.prompt (1 when omitted), as Claude writes it when it takes a message; earlier ones are dropped.
func promptLands(t *testing.T, f *fakeHerdr, home, cwd string, try ...int) {
	t.Helper()
	at := 1
	if len(try) > 0 {
		at = try[0]
	}
	var mu sync.Mutex
	prompts, id := 0, ""
	f.after(func(c herdrCall) {
		mu.Lock()
		defer mu.Unlock()
		switch c.Method {
		case "pane.send_input":
			if m := sessionIDArg.FindStringSubmatch(str(c.Params["text"])); m != nil {
				id = m[1]
			}
		case "agent.prompt":
			if prompts++; prompts == at {
				writeUserLine(t, home, cwd, id, str(c.Params["text"]))
			}
		}
	})
}

var sessionIDArg = regexp.MustCompile(`--session-id (\S+)`)

// startedID is the session id the start typed (--session-id).
func startedID(f *fakeHerdr) string {
	for _, c := range f.calls() {
		if m := sessionIDArg.FindStringSubmatch(str(c.Params["text"])); c.Method == "pane.send_input" && m != nil {
			return m[1]
		}
	}
	return ""
}

func writeUserLine(t *testing.T, home, cwd, id, text string) {
	writeTranscript(t, home, cwd, id, time.Now(),
		`{"type":"user","timestamp":"`+time.Now().UTC().Format(time.RFC3339Nano)+`","cwd":"`+cwd+`","message":{"role":"user","content":"`+text+`"}}`)
}

// startPane makes herdr open pane w1:p2 for a start into workspace w1, with a claude that is idle there.
func startPane(t *testing.T, f *fakeHerdr, plain, ansi string) {
	f.reply("tab.create", map[string]any{"tab": map[string]any{"tab_id": "w1:t2"}, "root_pane": map[string]any{"pane_id": "w1:p2"}})
	startHerdr(f, "w1:p2", proto.StatusIdle)
	f.setScreens("w1:p2", plain, ansi)
}

// A start carries image bytes to the target machine, not a path on the sender's. The node saves those exact bytes and
// gives Claude the same attachment and path lines as an ordinary image message (#11084).
func TestStartDecodesImageAttachments(t *testing.T) {
	n, f, home := herdrNode(t)
	withSubmitGrace(t, 60*time.Millisecond)
	withFirstPromptWaits(t, 500*time.Millisecond, 3*time.Second)
	cwd := mkdir(t, filepath.Join(home, "proj"))
	empty, emptyANSI := screenFixture(t, "claude-2.1.312-empty-162.txt"), screenFixture(t, "claude-2.1.312-empty-162.ansi")
	startPane(t, f, empty, emptyANSI)
	raw := []byte("synthetic image bytes")
	encoded := base64.StdEncoding.EncodeToString(raw)
	var sent string
	f.after(func(c herdrCall) {
		if c.Method != "agent.prompt" {
			return
		}
		sent = str(c.Params["text"])
		line, err := json.Marshal(map[string]any{
			"type": "user", "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "cwd": cwd,
			"message": map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": encoded}},
				map[string]any{"type": "text", "text": sent},
			}},
		})
		if err != nil {
			t.Error(err)
			return
		}
		appendTranscript(t, home, cwd, startedID(f), string(line))
	})
	if _, err := request(t, n, "session.start", map[string]any{
		"cwd": cwd, "workspace_id": "w1", "prompt": "Inspect this screenshot",
		"images": []map[string]any{{"mime": "image/png", "data": encoded}},
	}); err != nil {
		t.Fatal(err)
	}
	n.firstWait.Wait()
	if !strings.Contains(sent, "Inspect this screenshot\n\n<attached_images>\n") {
		t.Fatalf("start prompt has no attachment block: %q", sent)
	}
	rest := strings.SplitN(sent, "<attached_images>\n", 2)[1]
	path := strings.SplitN(rest, "\n", 2)[0]
	if !filepath.IsAbs(path) {
		t.Fatalf("attachment is not a target-side absolute path: %q", path)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("saved image = %q, %v; want the transmitted bytes", got, err)
	}
	if !strings.Contains(sent, "path:"+path) {
		t.Fatalf("Claude's prompt lacks the image's path line: %q", sent)
	}
}

// The transcript getting a message typed at the computer clears it too.
