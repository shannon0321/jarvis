package computeruse

// ego lite on this Mac, the agent browser the assistant drives (the built-in plugin ego):
// what is there (browser.status), installing it from its official DMG and opening it for its first-run setup
// (browser.install, browser.open, browser.cancel), and running a script in it (browser.call). The hub asks only about
// a machine while the plugin is on.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	// egoTeam is Citro Labs' Developer ID team: an app that is not signed by it is not installed.
	egoTeam = "JGQLC6YQYJ"
	egoName = "ego lite"
	// egoDMGEnv holds the link browser.install downloads ego lite's DMG from, "{arch}" in it standing for arm64 or
	// x64. Persona ships none: without one, the owner installs the app from https://lite.ego.app.
	egoDMGEnv = "PERSONA_EGO_DMG_URL"
)

// egoDMG is the configured DMG link for this Mac's chip, "" when none is.
func egoDMG() string {
	arch := "arm64"
	if runtime.GOARCH == "amd64" {
		arch = "x64"
	}
	return strings.ReplaceAll(strings.TrimSpace(os.Getenv(egoDMGEnv)), "{arch}", arch)
}

// findEgoApp finds the installed app, "" when there is none.
func (d *Service) findEgoApp() string {
	for _, dir := range []string{"/Applications", filepath.Join(d.home, "Applications")} {
		p := filepath.Join(dir, egoName+".app")
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			return p
		}
	}
	return ""
}

// egoBin is the ego-browser CLI its first-run setup registers, "" before that.
func (d *Service) egoBin() string {
	p := filepath.Join(d.home, ".local", "bin", "ego-browser")
	if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
		return p
	}
	return ""
}

func (d *Service) egoData() string {
	return filepath.Join(d.home, "Library", "Application Support", "Citro Labs", egoName)
}

func (d *Service) BrowserStatus(ctx context.Context) proto.Browser {
	b := proto.Browser{CanInstall: d.egoDMG() != ""}
	if app := d.egoApp(); app != "" {
		b.Installed = true
		b.Version = d.plistString(ctx, filepath.Join(app, "Contents", "Info.plist"), "CFBundleShortVersionString")
	}
	b.SetUp, b.Imported, b.Analytics = d.egoSetUp()
	if b.Installed && b.SetUp {
		b.Ready, b.Note = d.probeEgo(ctx)
	}
	if !b.Ready || b.Note == "" {
		b.Note = browserNote(b, b.Note)
	}
	screen := d.screen(ctx)
	b.ScreenSharing, b.ScreenCursor, b.Displays = screen.Sharing, screen.Cursor, screen.Displays
	b.ScreenVideo = screen.Video
	b.Job = d.egoJob.current()
	b.Checked = d.now().UTC() // last: the hub keeps the answer with the latest (keepBrowser)
	return b
}

// egoSetUp reads ego's Local State: whether its first-run setup ran (ego.welcome_page_shown), whether that imported
// another browser's data, and Chromium's usage statistics (on while its consent file is there).
func (d *Service) egoSetUp() (setUp, imported bool, analytics string) {
	analytics = "unknown"
	data := d.egoData()
	raw, err := os.ReadFile(filepath.Join(data, "Local State"))
	if err != nil {
		return false, false, analytics
	}
	var state struct {
		Ego struct {
			Welcome  bool `json:"welcome_page_shown"`
			Imported int  `json:"onboarding_imported_browser_data"`
		} `json:"ego"`
	}
	_ = json.Unmarshal(raw, &state)
	analytics = "off"
	if _, err := os.Stat(filepath.Join(data, "Consent To Send Stats")); err == nil {
		analytics = "on"
	}
	return state.Ego.Welcome && d.egoBin() != "", state.Ego.Imported > 0, analytics
}

// probeEgo lists ego's task spaces through ego-browser (reads nothing of any page).
func (d *Service) probeEgo(ctx context.Context) (bool, string) {
	status := d.egoProbe.Get(ctx, d.egoBin(), runEgoProbe)
	return status.Ready, status.Note
}

// egoOutputWait is how long a killed ego-browser's output is still read: a child of its own can hold the pipe open.
const egoOutputWait = 2 * time.Second

func runEgoProbe(ctx context.Context, bin string) BrowserProbe {
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, bin, "nodejs", "-e", `console.log("ready " + (await listTaskSpaces()).length)`)
	cmd.WaitDelay = egoOutputWait
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("ready ")) {
		return BrowserProbe{Note: i18n.T(i18n.Default, "hub-browser.rpc_probe", i18n.Args{"detail": oneLine(string(out), 2)})}
	}
	return BrowserProbe{Ready: true}
}

func browserNote(b proto.Browser, probe string) string {
	switch {
	case !b.Installed:
		return i18n.T(i18n.Default, "hub-browser.rpc_missing")
	case !b.SetUp:
		return i18n.T(i18n.Default, "hub-browser.rpc_setup")
	case probe != "":
		return probe
	case !b.Ready:
		return i18n.T(i18n.Default, "hub-browser.rpc_unknown")
	}
	return ""
}

// installEgo downloads the configured DMG, checks the app in it (signed by Citro Labs' team, notarized), copies it into
// /Applications and checks it there again. What node downloads carries no quarantine (as with curl), so Gatekeeper's
// check is verifyEgoApp's spctl, before and after the copy.
func (d *Service) installEgo(ctx context.Context, step func(string)) error {
	if d.installOS != "darwin" {
		return i18n.Err("hub-computer.rpc_mac_only")
	}
	if d.egoApp() != "" {
		return i18n.Err("hub-computer.rpc_installed")
	}
	app, done, err := d.fetchEgo(ctx, step)
	if err != nil {
		return err
	}
	defer done()
	step(i18n.T(i18n.Default, "hub-browser.rpc_applications_step"))
	dest := filepath.Join("/Applications", egoName+".app")
	if out, err := exec.CommandContext(ctx, "/usr/bin/ditto", app, dest).CombinedOutput(); err != nil {
		_ = os.RemoveAll(dest) // a copy cut short would count as installed from then on
		return i18n.Err("hub-browser.rpc_applications", i18n.Args{"detail": oneLine(string(out), 2)})
	}
	if err := d.verifyEgoApp(ctx, dest); err != nil {
		_ = os.RemoveAll(dest)
		return err
	}
	return nil
}

// fetchEgo downloads ego's DMG, mounts it read-only and checks the app in it (verifyEgoApp); done unmounts it and
// removes the download.
func (d *Service) fetchEgo(ctx context.Context, step func(string)) (app string, done func(), err error) {
	link := d.egoDMG()
	if link == "" {
		return "", nil, errors.New("no ego lite download link is set (" + egoDMGEnv + "): install the app from https://lite.ego.app")
	}
	dir, err := os.MkdirTemp("", "persona-ego-install-")
	if err != nil {
		return "", nil, err
	}
	step(i18n.T(i18n.Default, "hub-browser.rpc_download_step"))
	dmg := filepath.Join(dir, "egolite.dmg")
	if err := download(ctx, link, dmg); err != nil {
		os.RemoveAll(dir)
		return "", nil, fmt.Errorf("%s%w", i18n.T(i18n.Default, "hub-browser.rpc_download", i18n.Args{"detail": ""}), err)
	}
	step(i18n.T(i18n.Default, "hub-browser.rpc_verify_step"))
	mount := filepath.Join(dir, "mnt")
	if out, err := exec.CommandContext(ctx, "/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-mountpoint", mount, dmg).CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		return "", nil, i18n.Err("hub-browser.rpc_open_package", i18n.Args{"detail": oneLine(string(out), 2)})
	}
	done = func() {
		_ = exec.Command("/usr/bin/hdiutil", "detach", "-force", mount).Run()
		os.RemoveAll(dir)
	}
	app = filepath.Join(mount, egoName+".app")
	if err := d.verifyEgoApp(ctx, app); err != nil {
		done()
		return "", nil, err
	}
	return app, done, nil
}

// verifyEgoApp: the app's signature is whole, it is Citro Labs' team's, and Gatekeeper takes it as notarized. Not
// codesign's --strict: it fails on a Finder attribute inside the shipped app (2026-11-04, 0.6.2).
func checkEgoApp(ctx context.Context, app string) error {
	if out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", app).CombinedOutput(); err != nil {
		return i18n.Err("hub-browser.rpc_signature", i18n.Args{"detail": oneLine(string(out), 2)})
	}
	info, _ := exec.CommandContext(ctx, "/usr/bin/codesign", "-dv", "--verbose=2", app).CombinedOutput()
	if !strings.Contains(string(info), "TeamIdentifier="+egoTeam) {
		return i18n.Err("hub-browser.rpc_signer")
	}
	gk, _ := exec.CommandContext(ctx, "/usr/sbin/spctl", "-a", "-vv", "-t", "exec", app).CombinedOutput()
	if !strings.Contains(string(gk), "accepted") || !strings.Contains(string(gk), "Notarized") {
		return i18n.Err("hub-browser.rpc_notarization", i18n.Args{"detail": oneLine(string(gk), 2)})
	}
	return nil
}

// download fetches url to path (the DMG is a few hundred MB at most).
func download(ctx context.Context, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, io.LimitReader(resp.Body, 1<<30))
	return err
}

// openEgo brings ego lite up on the Mac's screen: its first-run setup is answered there (or over its live screen).
func (d *Service) openEgo(ctx context.Context, step func(string)) error {
	app := d.egoApp()
	if app == "" {
		return i18n.Err("hub-browser.rpc_missing")
	}
	step(i18n.T(i18n.Default, "hub-browser.rpc_open_step"))
	if out, err := exec.CommandContext(ctx, "/usr/bin/open", app).CombinedOutput(); err != nil {
		return i18n.Err("hub-browser.rpc_open", i18n.Args{"detail": oneLine(string(out), 2)})
	}
	return nil
}

// ---- running a script ----

// browserMost: the most of a script's output the model gets back.
const browserMost = 60000

// browserCall runs the assistant's script in ego (browser.call): in the conversation's own task space (its name is
// the hub's session label, so tabs and snapshot refs carry from one call to the next), with `task` and `page` (its
// tab p1) at hand; look takes the page's snapshot instead. A screenshot of the page comes back beside the output.
func (d *Service) BrowserCall(ctx context.Context, params json.RawMessage) (*proto.ComputerResult, error) {
	var p struct {
		Session    string `json:"session"`
		Script     string `json:"script"`
		Look       bool   `json:"look"`
		Full       bool   `json:"full"`
		Screenshot bool   `json:"screenshot"`
		TimeoutMS  int    `json:"timeout_ms"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	bin := d.egoBin()
	if bin == "" {
		if d.egoApp() == "" {
			return nil, errors.New("ego lite is not installed on this Mac: the user downloads it from https://lite.ego.app, finishes its first-time setup, then checks again on this computer's page in the app")
		}
		return nil, errors.New("ego lite is installed but its first-time setup is not finished (no ~/.local/bin/ego-browser): the user opens ego lite, finishes it, then checks again on this computer's page in the app")
	}
	if p.Session == "" || (!p.Look && strings.TrimSpace(p.Script) == "") {
		return nil, errors.New("browser.call: need a session and a script")
	}
	dir, err := os.MkdirTemp("", "persona-browser-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	shot := filepath.Join(dir, "page.png")
	wrapped := browserScript(p.Session, p.Script, p.Look, p.Full, p.Screenshot || p.Look, shot)
	timeout := time.Duration(p.TimeoutMS) * time.Millisecond
	if timeout <= 0 || timeout > 2*time.Minute {
		timeout = time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout+10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "nodejs")
	cmd.Stdin = strings.NewReader(wrapped) // not in the process list, no length limit
	cmd.Dir = dir
	cmd.WaitDelay = egoOutputWait
	out := &keptOutput{headMost: browserHeadMost, tailMost: browserTailMost}
	cmd.Stdout, cmd.Stderr = out, out // the same writer: exec calls its Write from one goroutine at a time
	runErr := cmd.Run()
	text, result := splitBrowserOutput(out.String())
	if result == nil {
		if cctx.Err() != nil {
			return nil, fmt.Errorf("timed out (%s)", timeout)
		}
		if runErr != nil {
			return nil, i18n.Err("hub-browser.err_run_failed", i18n.Args{"detail": oneLine(text, 4)})
		}
		return nil, errors.New("ego-browser gave no result")
	}
	if text != "" {
		result["console"] = clipOutput(text, browserMost/4)
	}
	raw, _ := json.Marshal(result)
	res := &proto.ComputerResult{Output: json.RawMessage(clipJSON(raw))}
	res.Image = d.fittedScreenshot(shot) // a page is driven through its snapshot's references: fitted for the model
	return res, nil
}

// What of a script's output is kept while it runs: the start of what it printed (the model gets a quarter of
// browserMost of it), and the end, where its result line is (a page's snapshot in it is cut to browserMost later).
// The rest is dropped as it comes, so a script or a page that prints without end does not grow the node (#3980).
const (
	browserHeadMost = 64 << 10
	browserTailMost = 16 << 20
)

// keptOutput keeps the first headMost bytes written to it and the last tailMost; what is between is counted, not
// kept.
type keptOutput struct {
	headMost, tailMost int
	head, tail         []byte
	dropped            int64
}

func (k *keptOutput) Write(p []byte) (int, error) {
	n := len(p)
	if room := k.headMost - len(k.head); room > 0 {
		take := min(room, len(p))
		k.head = append(k.head, p[:take]...)
		p = p[take:]
	}
	if len(k.tail)+len(p) > 2*k.tailMost { // slide now and then, not on every write
		cut := max(0, len(k.tail)+len(p)-k.tailMost)
		if cut >= len(k.tail) {
			k.dropped += int64(len(k.tail))
			cut -= len(k.tail)
			k.tail = k.tail[:0]
			k.dropped += int64(cut)
			p = p[cut:]
		} else {
			k.dropped += int64(cut)
			k.tail = k.tail[:copy(k.tail, k.tail[cut:])]
		}
	}
	if need := len(k.tail) + len(p); need > cap(k.tail) { // doubling, up to what the tail ever holds
		grown := make([]byte, len(k.tail), min(max(need, 2*cap(k.tail), 4<<10), 2*k.tailMost))
		copy(grown, k.tail)
		k.tail = grown
	}
	k.tail = append(k.tail, p...)
	return n, nil
}

// String is what was kept, with a line saying how much was left out between the start and the end.
func (k *keptOutput) String() string {
	tail, dropped := k.tail, k.dropped
	if len(tail) > k.tailMost {
		dropped += int64(len(tail) - k.tailMost)
		tail = tail[len(tail)-k.tailMost:]
	}
	gap := ""
	if dropped > 0 {
		gap = fmt.Sprintf("\n… (%d bytes left out)\n", dropped)
	}
	var b strings.Builder
	b.Grow(len(k.head) + len(gap) + len(tail))
	b.Write(k.head)
	b.WriteString(gap)
	b.Write(tail)
	return b.String()
}

// browserMark starts the line the wrapped script prints its result on.
const browserMark = "@@persona-browser@@"

// browserScript wraps the assistant's script: the task space and its first tab, the script as the body of an async
// function, and one last line with what it returned (or threw), the page's address and title, and the snapshot when
// it is a look.
func browserScript(session, script string, look, full, screenshot bool, shot string) string {
	var b strings.Builder
	b.WriteString("const task = await taskSpace(" + jsString(session) + ");\n")
	b.WriteString("const page = task.page(\"p1\");\n")
	b.WriteString("const __r = {};\n")
	b.WriteString("try {\n")
	if look {
		scope := `"only_within_viewport"`
		if full {
			scope = `"full_page"`
		}
		b.WriteString("  __r.snapshot = await page.snapshot({ scope: " + scope + " });\n")
	} else {
		b.WriteString("  __r.value = await (async () => {\n" + script + "\n  })() ?? null;\n")
	}
	b.WriteString("} catch (e) { __r.error = String(e && e.message || e); __r.code = e && e.code; }\n")
	b.WriteString("try { __r.url = await page.url(); __r.title = await page.title(); } catch (e) {}\n")
	if screenshot {
		b.WriteString("try { await page.screenshot({ path: " + jsString(shot) + " }); } catch (e) {}\n")
	}
	b.WriteString("console.log(" + jsString(browserMark) + " + JSON.stringify(__r));\n")
	return b.String()
}

// splitBrowserOutput: what the script printed, and its result line.
func splitBrowserOutput(out string) (string, map[string]any) {
	i := strings.LastIndex(out, browserMark)
	if i < 0 {
		return strings.TrimSpace(out), nil
	}
	line, _, _ := strings.Cut(out[i+len(browserMark):], "\n")
	var r map[string]any
	if json.Unmarshal([]byte(line), &r) != nil {
		return strings.TrimSpace(out), nil
	}
	return strings.TrimSpace(out[:i]), r
}

func clipOutput(s string, most int) string {
	if len(s) <= most {
		return s
	}
	cut := most
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n… (%d more bytes)", len(s)-cut)
}

// clipJSON keeps a result the model can read: a long snapshot is cut (as text), the rest as it is.
func clipJSON(raw []byte) []byte {
	if len(raw) <= browserMost {
		return raw
	}
	var r map[string]any
	if json.Unmarshal(raw, &r) == nil {
		if s, ok := r["snapshot"].(string); ok {
			r["snapshot"] = clipOutput(s, browserMost-2000)
		}
		if out, err := json.Marshal(r); err == nil && len(out) <= browserMost+200 {
			return out
		}
	}
	out, _ := json.Marshal(clipOutput(string(raw), browserMost)) // still JSON: the text as a string
	return out
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
