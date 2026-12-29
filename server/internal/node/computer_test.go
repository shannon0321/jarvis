package node

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/computeruse"
)

func TestAnswersRFB(t *testing.T) {
	listen := func(greeting string) string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_, _ = c.Write([]byte(greeting))
				_ = c.Close()
			}
		}()
		return l.Addr().String()
	}
	ctx := context.Background()
	if !answersRFB(ctx, listen("RFB 003.889\n")) {
		t.Fatal("Screen Sharing")
	}
	if answersRFB(ctx, listen("HTTP/1.1 400 Bad Request\r\n")) {
		t.Fatal("not VNC")
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	_ = l.Close()
	if answersRFB(ctx, addr) {
		t.Fatal("nothing there")
	}
}

// The real Cua Driver on this Mac (PERSONA_CUA_E2E=1, on a Mac with it set up and Calculator allowed to be clicked):
// 6 × 7 in Calculator through run_steps, then the window read under the same session, its screenshot written to
// PERSONA_CUA_SHOT when set.
func TestCuaEndToEnd(t *testing.T) {
	if os.Getenv("PERSONA_CUA_E2E") == "" {
		t.Skip("needs Cua Driver on this Mac: PERSONA_CUA_E2E=1")
	}
	ctx := context.Background()
	svc := newComputerUse(t.Logf, computeruse.LocalHost(computerScreenStatus))
	st := svc.ComputerStatus(ctx, nil)
	t.Logf("status: %+v", st)
	if !st.Ready {
		t.Fatalf("not ready: %s", st.Note)
	}
	steps := `{"session": "persona-e2e", "tool": "run_steps", "args": {"steps": [
		{"click": {"app": "Calculator", "role": "button", "name": "All Clear"}},
		{"click": {"app": "Calculator", "role": "button", "name": "6"}},
		{"click": {"app": "Calculator", "role": "button", "name": "Multiply"}},
		{"click": {"app": "Calculator", "role": "button", "name": "7"}},
		{"click": {"app": "Calculator", "role": "button", "name": "Equals"}}]}}`
	res, err := svc.ComputerCall(ctx, json.RawMessage(steps), nil)
	if err != nil || !strings.Contains(string(res.Output), `"ok": true`) && !strings.Contains(string(res.Output), `"ok":true`) {
		t.Fatalf("%v %s", err, res.Output)
	}
	found, err := svc.ComputerCall(ctx, json.RawMessage(`{"session": "persona-e2e", "tool": "run_script", "args": {"script": "const a = await cua.getApp(\"Calculator\"); return {pid: a.pid, window_id: a.windowId};"}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Value struct {
			PID      int `json:"pid"`
			WindowID int `json:"window_id"`
		} `json:"value"`
	}
	_ = json.Unmarshal(found.Output, &w)
	state, err := svc.ComputerCall(ctx, json.RawMessage(fmt.Sprintf(`{"session": "persona-e2e", "tool": "get_window_state", "args": {"pid": %d, "window_id": %d}}`,
		w.Value.PID, w.Value.WindowID)), nil)
	if err != nil || state.Image == nil || !strings.Contains(string(state.Output), "42") {
		t.Fatalf("%v %.400s", err, state.Output)
	}
	t.Logf("screenshot %s %dx%d, %d bytes of base64", state.Image.Mime, state.Image.Width, state.Image.Height, len(state.Image.Data))
	if out := os.Getenv("PERSONA_CUA_SHOT"); out != "" {
		data, _ := base64.StdEncoding.DecodeString(state.Image.Data)
		_ = os.WriteFile(out, data, 0o600)
	}
}
