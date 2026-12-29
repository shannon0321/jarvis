package computeruse

// Operating this Mac for the assistant through Cua Driver (the built-in plugin cua). The hub
// asks only about a machine the user turned it on for: a node never looks for cua-driver by itself.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	_ "image/png" // cua-driver's screenshots
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// cuaBundle is CuaDriver.app: opening it starts the daemon, which holds the macOS permissions (TCC) under its own name.
const cuaBundle = "com.trycua.driver"

func findCua(home string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	if p, err := exec.LookPath("cua-driver"); err == nil {
		return p
	}
	var places []string
	if home != "" {
		places = append(places, filepath.Join(home, ".local", "bin", "cua-driver"))
	}
	places = append(places, "/Applications/CuaDriver.app/Contents/MacOS/cua-driver")
	for _, p := range places {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// cuaRun runs cua-driver with args and returns what it printed (stdout and stderr together).
func cuaRun(ctx context.Context, bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	return string(out), err
}

// computerStatus is what this Mac has of Cua Driver now (proto.Computer; Enabled is the hub's to say).
func (d *Service) computerStatus(ctx context.Context) proto.Computer {
	c := proto.Computer{}
	if bin := d.cuaBin(); bin != "" {
		c.Installed = true
		if out, err := cuaRun(ctx, bin, "--version"); err == nil {
			c.Version = d.cuaOutput.Version(out)
		}
		out, _ := cuaRun(ctx, bin, "status")
		c.Daemon = d.cuaOutput.DaemonRunning(out)
		c.Accessibility, c.ScreenRecording = "unknown", "unknown"
		if c.Daemon {
			if out, err := cuaRun(ctx, bin, "permissions", "status", "--json"); err == nil {
				c.Accessibility, c.ScreenRecording = d.cuaOutput.Permissions(out)
			}
		}
	}
	c.Desktop = d.desktop(ctx)
	screen := d.screen(ctx)
	c.ScreenSharing, c.ScreenCursor, c.Displays = screen.Sharing, screen.Cursor, screen.Displays
	c.ScreenVideo = screen.Video
	c.Ready, c.Note = computerReady(c)
	c.Backend = "cua"
	c.Job = d.currentJob()
	// Last, after the job was read: the hub keeps the answer with the latest checked, whatever order the answers of
	// questions asked at once arrive in.
	c.Checked = d.now().UTC()
	return c
}

func desktop(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-n", "Root", "-d1").Output()
	if err != nil {
		return ""
	}
	return parseConsole(string(out), os.Getuid())
}

// parseConsole reads `ioreg -n Root -d1`: whose desktop is on screen (IOConsoleUsers) and whether it is locked.
// active: uid's desktop is on the console and unlocked; locked; away: uid has no desktop on the console (logged out,
// another user switched in, the login window). "" when ioreg says nothing about it.
func parseConsole(out string, uid int) string {
	_, users, ok := strings.Cut(out, `"IOConsoleUsers" = (`)
	if !ok {
		return ""
	}
	mine := regexp.MustCompile(`"kCGSSessionUserIDKey"=` + strconv.Itoa(uid) + `\b`)
	for _, d := range strings.Split(users, "{") {
		if !mine.MatchString(d) || !strings.Contains(d, `"kCGSSessionOnConsoleKey"=Yes`) {
			continue
		}
		if strings.Contains(d, `"CGSSessionScreenIsLocked"=Yes`) || strings.Contains(out, `"IOConsoleLocked" = Yes`) {
			return "locked"
		}
		return "active"
	}
	return "away"
}

// computerReady: whether the assistant can operate the Mac now, and if not what is missing, for the app.
func computerReady(c proto.Computer) (bool, string) {
	switch {
	case !c.Installed:
		return false, i18n.T(i18n.Default, "hub-computer.rpc_missing_cua")
	case !c.Daemon:
		return false, i18n.T(i18n.Default, "hub-computer.rpc_daemon")
	case c.Accessibility == "missing" && c.ScreenRecording == "missing":
		return false, i18n.T(i18n.Default, "hub-computer.rpc_permission_both")
	case c.Accessibility == "missing":
		return false, i18n.T(i18n.Default, "hub-computer.rpc_permission_access")
	case c.ScreenRecording == "missing":
		return false, i18n.T(i18n.Default, "hub-computer.rpc_permission_screen")
	case c.Accessibility != "granted" || c.ScreenRecording != "granted":
		return false, i18n.T(i18n.Default, "hub-computer.rpc_permission_unknown")
	case c.Desktop == "locked":
		return false, i18n.T(i18n.Default, "hub-computer.rpc_locked")
	case c.Desktop == "away":
		return false, i18n.T(i18n.Default, "hub-computer.rpc_away")
	}
	return true, ""
}

// computerTools are the Cua Driver tools the hub may call: reading, and run_script / run_steps, which act through the
// daemon's own checks; start_session starts the call's own label again after it ended (#7590, the hub's
// computer_session.go says when). Not its settings, updates, extensions or clipboard.
func computerTool(tool string) bool {
	switch tool {
	case "get_desktop_state", "get_accessibility_tree", "get_window_state", "list_apps", "list_windows", "run_script", "run_steps", "start_session":
		return true
	}
	return false
}

// nodeSessions are the labels the node reads the screen under for itself (cua_gate.go). Cua Driver ends a named
// session after 5 minutes without a call, and then refuses every call under it ("session has ended") until
// start_session; no one stops these from the screen (they only read: no cursor, no bar), so one that ended is started
// again and the call retried once (#7590).
const gateSession = "persona-gate"

// computerCallTimeout: a run_script may take up to 120 s (its timeout_ms); a read is a few seconds.
const computerCallTimeout = 150 * time.Second

// computerCall runs one Cua Driver tool (computer.call): args go to `cua-driver call` with the hub's session label,
// so element tokens from one call work in the next one of the same conversation; a screenshot comes back as an image
// beside the tool's JSON, not inside it.
func (d *Service) computerCall(ctx context.Context, params json.RawMessage) (*proto.ComputerResult, error) {
	var p struct {
		Session string          `json:"session"`
		Tool    string          `json:"tool"`
		Args    json.RawMessage `json:"args"`
		// The Mac stays awake for a while after (awake.go), as the plugin's "Keep awake while operating or with VNC open" says.
		KeepAwake bool `json:"keep_awake"`
		// The plugin's "Click sound": none, foreground or all (cua_extras.go).
		ClickSound string `json:"click_sound"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	if !computerTool(p.Tool) {
		return nil, fmt.Errorf("computer.call: %q is not a tool the hub may call", p.Tool)
	}
	if p.KeepAwake {
		d.keepAwake()
	}
	bin := d.cuaBin()
	if bin == "" {
		return nil, &rpc.Error{Code: "not_installed", Message: "Cua Driver is not installed on this Mac: the user installs it with \"Install Cua Driver\" on this computer's page in the app, then allows Accessibility and Screen Recording on the Mac"}
	}
	args := map[string]any{}
	if len(p.Args) > 0 {
		if err := json.Unmarshal(p.Args, &args); err != nil {
			return nil, errors.New("computer.call: args must be an object")
		}
	}
	if args == nil { // "args": null: Unmarshal set the map to nil, and writing the session label to it would panic
		args = map[string]any{}
	}
	if p.Tool == "start_session" { // the call's own label, nothing else: no other's, no cursor or capture settings
		if p.Session == "" {
			return nil, errors.New("computer.call: start_session needs the call's session label")
		}
		args = map[string]any{}
	}
	if _, ok := args["session"]; !ok && p.Session != "" {
		args["session"] = p.Session
	}
	d.playClicks(p.ClickSound, p.Tool, args)
	input, _ := json.Marshal(args)
	if out, _ := cuaRun(ctx, bin, "status"); !d.cuaOutput.DaemonRunning(out) {
		d.startCua(ctx, bin)
	}
	res, err := d.cuaInvoke(ctx, bin, p.Tool, input)
	if err != nil && p.Session == gateSession && d.cuaOutput.Ended(err) {
		start, _ := json.Marshal(map[string]any{"session": p.Session})
		if _, serr := d.cuaInvoke(ctx, bin, "start_session", start); serr == nil {
			res, err = d.cuaInvoke(ctx, bin, p.Tool, input)
		}
	}
	return res, err
}

// cuaDriver ends a driver session whose agent owner failed or ended (cuadriver.Registry).
func (d *Service) EndSession(ctx context.Context, label string) error {
	bin := d.cuaBin()
	if bin == "" {
		return errors.New("Cua Driver is not installed")
	}
	input, _ := json.Marshal(map[string]string{"session": label})
	_, err := d.cuaInvoke(ctx, bin, "end_session", input)
	return err
}

// cuaInvoke runs `cua-driver call tool` with input on stdin: its JSON, or what it said on failure as
// "cua-driver <tool>: …" (the hub tells Cua Driver's own answers by that), and the screenshot it wrote.
func (d *Service) cuaInvoke(ctx context.Context, bin, tool string, input []byte) (*proto.ComputerResult, error) {
	dir, err := os.MkdirTemp("", "persona-computer-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	shot := filepath.Join(dir, "screenshot")
	cctx, cancel := context.WithTimeout(ctx, computerCallTimeout)
	defer cancel()
	// The input on stdin: no length limit, and not in the process list for anyone to read.
	cmd := exec.CommandContext(cctx, bin, "call", "--screenshot-out-file", shot, tool)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	runErr := cmd.Run()
	res := &proto.ComputerResult{}
	switch out := bytes.TrimSpace(stdout.Bytes()); {
	case len(out) > 0 && json.Valid(out):
		res.Output = json.RawMessage(out) // refusals too: they say what to do next
	case runErr != nil:
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		if cctx.Err() != nil {
			msg = "timed out (" + computerCallTimeout.String() + ")"
		}
		return nil, fmt.Errorf("cua-driver %s: %s", tool, cuaFailure(msg))
	default:
		res.Text = string(out)
	}
	res.Image = d.screenshot(shot)
	return res, nil
}

// cuaFailure is what cua-driver said on failure, its first line; a wait for macOS's permissions also says where the
// user allows them, which cua-driver does not.
func cuaFailure(msg string) string {
	line := textfmt.CompactFirstLine(msg)
	if strings.Contains(msg, "permissions_pending") {
		line += " — CuaDriver.app is waiting for macOS permission: the user allows it under System Settings › Privacy & Security › Accessibility and Screen Recording on that Mac, or presses \"Grant access\" on this computer's page in the app"
	}
	return line
}

// startCua opens CuaDriver.app in the background (its daemon, under its own permissions) and waits for it a little;
// without the agent cursor while this node has turned that off (cua_extras.go).
func (d *Service) startCua(ctx context.Context, bin string) {
	open := []string{"-g", "-b", cuaBundle}
	if d.cursorOff.Load() {
		open = append(open, "--args", "serve", "--no-overlay")
	}
	if err := exec.CommandContext(ctx, d.openPath, open...).Run(); err != nil {
		return
	}
	for deadline := d.now().Add(10 * time.Second); d.now().Before(deadline); {
		if out, _ := cuaRun(ctx, bin, "status"); d.cuaOutput.DaemonRunning(out) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}
