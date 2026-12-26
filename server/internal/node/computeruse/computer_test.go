package computeruse

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ioreg's console: whose desktop is on screen and whether it is locked.
func TestParseConsole(t *testing.T) {
	user := func(uid string, extra string) string {
		return `{"kCGSSessionOnConsoleKey"=Yes,"kCGSSessionUserIDKey"=` + uid + `,"kCGSSessionLoginDoneKey"=Yes` + extra + `}`
	}
	root := func(locked string, users ...string) string {
		return `+-o Root  <class IORegistryEntry, id 0x100000100, retain 25>
    {
      "IOConsoleLocked" = ` + locked + `
      "IOConsoleUsers" = (` + strings.Join(users, ",") + `)
    }`
	}
	for _, c := range []struct{ name, out, want string }{
		{"mine, unlocked", root("No", user("501", "")), "active"},
		{"mine, locked", root("Yes", user("501", `,"CGSSessionScreenIsLocked"=Yes`)), "locked"},
		{"another user switched in", root("No", strings.Replace(user("501", ""), "OnConsoleKey\"=Yes", "OnConsoleKey\"=No", 1), user("502", "")), "away"},
		{"uid 5010 is not 501", root("No", user("5010", "")), "away"},
		{"nobody logged in", root("No"), "away"},
		{"not ioreg's root", "nothing", ""},
	} {
		if got := parseConsole(c.out, 501); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The live screen needs macOS's Screen Sharing: something on the port that greets like VNC.
func TestComputerReadySaysWhatIsMissing(t *testing.T) {
	ok := proto.Computer{Installed: true, Daemon: true, Accessibility: "granted", ScreenRecording: "granted", Desktop: "active"}
	if ready, note := computerReady(ok); !ready || note != "" {
		t.Fatal(note)
	}
	for _, c := range []struct {
		edit func(*proto.Computer)
		want string
	}{
		{func(c *proto.Computer) { c.Installed = false }, "没有装"},
		{func(c *proto.Computer) { c.Daemon = false }, "自动打开"},
		{func(c *proto.Computer) { c.Accessibility, c.ScreenRecording = "missing", "missing" }, "辅助功能、屏幕录制权限"},
		{func(c *proto.Computer) { c.ScreenRecording = "missing" }, "还没有屏幕录制权限"},
		{func(c *proto.Computer) { c.Desktop = "locked" }, "锁屏"},
		{func(c *proto.Computer) { c.Desktop = "away" }, "没有你登录的桌面"},
	} {
		s := ok
		c.edit(&s)
		if ready, note := computerReady(s); ready || !strings.Contains(note, c.want) {
			t.Errorf("%+v: %v %q", s, ready, note)
		}
	}
}

// fakeCua is a cua-driver that is running, answers call with what it was given, and writes a 4×2 PNG as the
// screenshot of a window read.
func fakeCua(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	img.Set(1, 1, color.NRGBA{R: 255, A: 255})
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	pngPath := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(pngPath, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$1" in
status) echo "Cua Driver daemon is running"; exit 0 ;;
call)
  out="$3"; tool="$4"; input=$(cat)
  case "$tool" in get_window_state) cp "` + pngPath + `" "$out" ;; esac
  case "$input" in *fail*) echo "boom: no window" >&2; exit 3 ;; esac
  printf '{"tool": "%s", "input": %s}\n' "$tool" "$input" ;;
esac
`
	bin := filepath.Join(dir, "cua-driver")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestComputerCall(t *testing.T) {
	bin := fakeCua(t)
	svc := testService(t)
	svc.cuaBin = func() string { return bin }
	ctx := context.Background()

	res, err := svc.computerCall(ctx, json.RawMessage(`{"session": "persona-c1", "tool": "get_window_state", "args": {"pid": 63, "window_id": 2318}}`))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Tool  string         `json:"tool"`
		Input map[string]any `json:"input"`
	}
	if err := json.Unmarshal(res.Output, &got); err != nil || got.Tool != "get_window_state" || got.Input["session"] != "persona-c1" ||
		got.Input["window_id"] != float64(2318) {
		t.Fatalf("the args on stdin, with the session label: %s %v", res.Output, err)
	}
	if res.Image == nil || res.Image.Width != 4 || res.Image.Height != 2 {
		t.Fatalf("the screenshot beside the JSON: %+v", res.Image)
	}
	data, _ := base64.StdEncoding.DecodeString(res.Image.Data)
	if _, format, err := image.Decode(bytes.NewReader(data)); err != nil || "image/"+format != res.Image.Mime {
		t.Fatalf("%s %v", format, err)
	}

	res, err = svc.computerCall(ctx, json.RawMessage(`{"session": "persona-c1", "tool": "run_script", "args": {"script": "return 1", "session": "mine"}}`))
	if err != nil || !strings.Contains(string(res.Output), `"session":"mine"`) || res.Image != nil {
		t.Fatalf("a session the caller gave is kept; no screenshot: %s %v", res.Output, err)
	}
	if _, err := svc.computerCall(ctx, json.RawMessage(`{"tool": "run_steps", "args": {"steps": "fail"}}`)); err == nil || !strings.Contains(err.Error(), "boom: no window") {
		t.Fatalf("what it said on failure: %v", err)
	}
	for _, tool := range []string{"set_config", "clipboard_read", "kill_app", "update"} {
		if _, err := svc.computerCall(ctx, json.RawMessage(`{"tool": "`+tool+`", "args": {}}`)); err == nil {
			t.Errorf("%s is not the hub's to call", tool)
		}
	}
	// args null is no args: not a panic (a nil map written to) that takes the whole node down.
	res, err = svc.computerCall(ctx, json.RawMessage(`{"session": "persona-c1", "tool": "list_apps", "args": null}`))
	if err != nil || !strings.Contains(string(res.Output), `"session":"persona-c1"`) {
		t.Fatalf("args null: %s %v", res.Output, err)
	}
	svc.cuaBin = func() string { return "" }
	if _, err := svc.computerCall(ctx, json.RawMessage(`{"tool": "list_apps"}`)); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("not installed: %v", err)
	}
}

// fakeCuaEnded is a cua-driver that has ended the session labels named by files in its ended directory (#7590): it
// refuses every call under one as Cua Driver does, until start_session; it logs each call's tool and input.
func fakeCuaEnded(t *testing.T, ended ...string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	gone := filepath.Join(dir, "ended")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, l := range ended {
		if err := os.WriteFile(filepath.Join(gone, l), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	log = filepath.Join(dir, "calls")
	script := `#!/bin/sh
case "$1" in
status) echo "Cua Driver daemon is running"; exit 0 ;;
call)
  tool="$4"; input=$(cat)
  echo "$tool $input" >> "` + log + `"
  label=$(printf '%s' "$input" | sed -n 's/.*"session":"\([^"]*\)".*/\1/p')
  if [ -n "$label" ] && [ -e "` + gone + `/$label" ]; then
    if [ "$tool" = start_session ]; then rm "` + gone + `/$label"; printf '{"active": true, "revived": true}\n'; exit 0; fi
    echo "session has ended; tool call '$tool' was rejected. Call start_session with session '$label' to start it again, or use a new session label." >&2
    exit 1
  fi
  printf '{"tool": "%s", "input": %s}\n' "$tool" "$input" ;;
esac
`
	bin = filepath.Join(dir, "cua-driver")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

// The hub may start the call's own label again, and nothing else with it; the node's own label starts again by
// itself once Cua Driver ended it (5 minutes idle), a conversation's is the hub's to decide (#7590).
func TestComputerCallSessionEnded(t *testing.T) {
	bin, log := fakeCuaEnded(t, "persona-gate", "persona-c1")
	svc := testService(t)
	svc.cuaBin = func() string { return bin }
	ctx := context.Background()
	calls := func() string { b, _ := os.ReadFile(log); return string(b) }

	res, err := svc.computerCall(ctx, json.RawMessage(`{"session": "persona-gate", "tool": "list_windows", "args": {}}`))
	if err != nil || !strings.Contains(string(res.Output), `"tool": "list_windows"`) {
		t.Fatalf("the node's own label is started again and read: %v %s\n%s", err, res.Output, calls())
	}
	if got := calls(); strings.Count(got, "list_windows") != 2 || !strings.Contains(got, `start_session {"session":"persona-gate"}`) {
		t.Fatalf("refused, started again, read again: %s", got)
	}

	_, err = svc.computerCall(ctx, json.RawMessage(`{"session": "persona-c1", "conversation": "c1", "tool": "list_windows", "args": {}}`))
	if err == nil || !strings.Contains(err.Error(), "cua-driver list_windows: session has ended") {
		t.Fatalf("a conversation's label: Cua Driver's own answer, for the hub: %v", err)
	}
	if strings.Contains(calls(), `start_session {"session":"persona-c1"}`) {
		t.Fatalf("the node started a conversation's label again by itself: %s", calls())
	}

	res, err = svc.computerCall(ctx, json.RawMessage(`{"session": "persona-c1", "tool": "start_session",
		"args": {"session": "someone-else", "cursor_theme": {"theme_id": "x"}}}`))
	if err != nil || !strings.Contains(string(res.Output), `"revived": true`) || !strings.Contains(calls(), `start_session {"session":"persona-c1"}`+"\n") {
		t.Fatalf("start_session: the call's own label and nothing else: %v %s\n%s", err, res.Output, calls())
	}
	if _, err := svc.computerCall(ctx, json.RawMessage(`{"tool": "start_session", "args": {"session": "someone-else"}}`)); err == nil {
		t.Fatal("start_session with no label of the call's own")
	}
}

// cua-driver waiting for macOS's permissions says nothing of where to allow them, so the node does.
func TestComputerCallSaysWhereToAllowAWaitingPermission(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "cua-driver")
	script := `#!/bin/sh
case "$1" in
status) echo "Cua Driver daemon is running" ;;
call) cat >/dev/null; printf 'permissions_pending: waiting\nmore\n' >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := testService(t)
	svc.cuaBin = func() string { return bin }
	_, err := svc.computerCall(context.Background(), json.RawMessage(`{"tool": "list_apps"}`))
	if err == nil || !strings.Contains(err.Error(), "cua-driver list_apps: permissions_pending: waiting") ||
		!strings.Contains(err.Error(), "System Settings › Privacy & Security › Accessibility and Screen Recording") {
		t.Fatalf("%v", err)
	}
}
