package node

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"

	"github.com/shannon0321/jarvis/server/internal/backoff"
	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// Profile and terminal helpers for Codex conversations already running outside a managed companion.

// PERSONA_CODEX_START_WAIT is a positive Go duration such as "90s" or "4m" on the node.
const codexStartWaitEnv = "PERSONA_CODEX_START_WAIT"
const defaultCodexStartWait = 180 * time.Second

// Fresh terminal starts wait for the composer or for the first message to appear in the thread.
var codexStartWait = codexStartWaitFromEnv()

func codexStartWaitFromEnv() time.Duration {
	value := strings.TrimSpace(os.Getenv(codexStartWaitEnv))
	if value != "" {
		wait, err := time.ParseDuration(value)
		if err == nil && wait > 0 {
			return wait
		}
		log.Printf("%s must be a positive duration; using %s", codexStartWaitEnv, defaultCodexStartWait)
	}
	return defaultCodexStartWait
}

// codexArgv is how a Codex launcher runs: plain codex, or an alias's words; ok false when the launcher is not Codex's.
func (n *Node) codexArgv(launcher string) ([]string, bool) {
	if l, ok := n.declaredLauncher(launcher); ok && l.Agent() == "codex" {
		return l.Command, true
	}
	launcherCache.Lock()
	words, ok := launcherCache.codex[launcher]
	launcherCache.Unlock()
	if ok {
		return append([]string(nil), words...), true
	}
	if m, ok := n.managedLauncher(launcher); ok && m.AgentType() == "codex" {
		return []string{n.bin, "launch", launcher}, true
	}
	if launcher == "codex" {
		return []string{"codex"}, true
	}
	return nil, false
}

// codexLauncher is codexArgv for a start: the node reads its launcher list first when it has not since it started
// (the app keeps the list it got across a node restart, so a start can come before any launchers.list).
func (n *Node) codexLauncher(ctx context.Context, launcher string) ([]string, bool) {
	launcherCache.Lock()
	loaded := !launcherCache.at.IsZero()
	launcherCache.Unlock()
	if !loaded && launcher != "claude" {
		_, _ = n.launchers(ctx)
	}
	return n.codexArgv(launcher)
}

// codexFunctionLauncher refuses a launcher that is a shell function running Codex (what the launcher probe found):
// from the phone a Codex starts only as plain codex or an alias running it, whose words codex-start can run without a
// shell; as a Claude it would only fail. nil for any other launcher. probe false: only what an earlier probe found
// (a probe sources ~/.zshrc, and startAsync answers at once; the start after it probes).
func (n *Node) codexFunctionLauncher(ctx context.Context, launcher string, probe bool) error {
	if launcher == "claude" {
		return nil
	}
	if _, ok := n.codexArgv(launcher); ok {
		return nil
	}
	var d proto.LauncherDetail
	if probe {
		d = n.launcherProbeCached(ctx, launcher)
	} else {
		probeCache.Lock()
		if at, ok := probeCache.at[launcher]; ok && time.Since(at) < 10*time.Minute {
			d = probeCache.got[launcher]
		}
		probeCache.Unlock()
	}
	if d.Agent == "codex" {
		return refusal("codex_launcher", "启动器「"+launcher+"」是个跑 Codex 的 shell 函数：从手机新建 Codex 会话只支持 codex 本身和直接跑 codex 的 alias，换一个启动器再试。", nil)
	}
	return nil
}

// A managed launcher's -- can precede every caller argument. Defer injection until Launch has assembled its argv.
const codexBypassEnv = "PERSONA_CODEX_BYPASS_PERMISSIONS"

func codexBypassArgs(argv []string) []string {
	end := slices.Index(argv, "--")
	if end < 0 {
		end = len(argv)
	}
	for i := 0; i < end; i++ {
		if argv[i] == "--dangerously-bypass-approvals-and-sandbox" || argv[i] == "--yolo" {
			return argv
		}
		if codexprofile.FlagTakesValue(argv[i]) {
			i++
		}
	}
	return slices.Insert(slices.Clone(argv), end, "--dangerously-bypass-approvals-and-sandbox")
}

// codexBypassArgv is launcher's words argv with the flag that runs Codex without approvals or sandbox, for a start in
// bypassPermissions: a managed launcher whose own arguments end in "--" gets it through Launch (codexBypassEnv).
func (n *Node) codexBypassArgv(launcher string, argv []string) []string {
	if managed, ok := n.managedLauncher(launcher); ok && len(argv) >= 3 && slices.Equal(argv[:3], []string{n.bin, "launch", launcher}) {
		// Only this wrapper executes managed Args; a same-name shell alias takes precedence.
		args := append(slices.Clone(managed.Args), argv[3:]...)
		if len(codexBypassArgs(args)) == len(args) {
			return argv
		}
		if slices.Contains(managed.Args, "--") {
			return append([]string{codexBypassEnv + "=1"}, argv...)
		}
	}
	return codexBypassArgs(argv)
}

// insertBeforeDashDash puts extra in the option region of args, leaving the separator and prompt suffix in place.
func insertBeforeDashDash(args, extra []string) []string {
	end := slices.Index(args, "--")
	if end < 0 {
		end = len(args)
	}
	out := make([]string, 0, len(args)+len(extra))
	out = append(out, args[:end]...)
	out = append(out, extra...)
	return append(out, args[end:]...)
}

// codexExecutionArgs is a Codex launcher's words argv running model execution e: its model in place of any the words
// name, and its effort, which as the purpose's explicit choice takes precedence over the launcher's defaults.
func codexExecutionArgs(argv []string, e modelExecution) []string {
	var extra []string
	if e.Model != "" {
		argv = withoutModelArgs(argv)
		extra = append(extra, "--model", e.Model)
	}
	if e.Effort != "" {
		extra = append(extra, "-c", "model_reasoning_effort="+e.Effort)
	}
	if e.ServiceTier != "" {
		extra = append(extra, "-c", "service_tier="+e.ServiceTier)
	}
	return insertBeforeDashDash(argv, extra)
}

// claimCodexThread reserves a matched public thread ID for pane. Another pane's binding or in-flight claim wins without
// making this waiter stop: it keeps scanning for the next matching rollout instead.
func (n *Node) claimCodexThread(pane, id string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.codexThreadAvailableLocked(pane, id, n.panes) {
		return false
	}
	if n.codexClaims == nil {
		n.codexClaims = map[string]string{}
	}
	n.codexClaims[id] = pane
	return true
}

// codexThreadAvailableLocked checks both the caller's bindings and a start that has claimed the thread but has
// yet to bind its pane. The caller holds n.mu through the claim or binding.
func (n *Node) codexThreadAvailableLocked(pane, id string, bindings map[string]string) bool {
	for p, bound := range bindings {
		if bound == id && p != pane {
			return false
		}
	}
	owner, claimed := n.codexClaims[id]
	return !claimed || owner == pane
}

// waitCodexThread waits for the thread a start made: a rollout in the directory (as given, or resolved: Codex records
// the shell's resolved working directory, or -C as given), begun after the launch, whose first user message is the
// prompt. Codex's own dialogs on the way are answered as the user would for a start they asked
// for: the folder is trusted (they chose it), an update is skipped. A launcher that fails ends the wait at once.
func (n *Node) waitCodexThread(ctx context.Context, pane, cwd, prompt string, began time.Time, images ...string) (string, error) {
	poll := n.readinessPoll()
	uploads := filepath.Join(n.dir, "uploads")
	maxWait := codexStartWait
	deadline := time.Now().Add(maxWait)
	resolved := cwd
	if r, err := filepath.EvalSymlinks(cwd); err == nil {
		resolved = r
	}
	homes := []string{n.codexHome()}
	for _, h := range n.codexInventory().Homes {
		if h != homes[0] {
			homes = append(homes, h)
		}
	}
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(min(time.Until(deadline), poll)):
		}
		for _, home := range homes {
			for _, r := range rollouts(home) {
				if (r.Cwd != cwd && r.Cwd != resolved) || r.mtime.Before(began.Add(-time.Second)) {
					continue
				}
				// A thread begun by this launch (not one resumed in the same directory) whose first message is ours.
				at, first, attached := codexThreadFirstInput(r.path)
				// A launcher's own preconfigured images are independent of this request. The saved uploads
				// distinguish a web image start from a simultaneous text start with the same words.
				attached = slices.DeleteFunc(attached, func(path string) bool {
					return filepath.Dir(filepath.Dir(path)) != uploads
				})
				if !at.Before(began.Add(-2*time.Second)) && strings.TrimSpace(first) == strings.TrimSpace(prompt) &&
					slices.Equal(images, attached) {
					id := n.codexPublicID(home, r.id)
					if n.claimCodexThread(pane, id) {
						return id, nil
					}
				}
			}
		}
		// The screen without the blank rows under it: Codex 0.167 draws its trust dialog from the top of the pane, and in
		// a pane 51 rows tall the last 40 "recent" rows were all blank (#2351).
		text, err := n.readPane(ctx, pane, "visible", screen.DialogLines)
		if err != nil {
			continue
		}
		if i := strings.LastIndex(text, codexStartError); i >= 0 {
			return "", errors.New(strings.TrimSpace(strings.SplitN(text[i:], "\n", 2)[0]))
		}
		if keys := codexTrustKeys(text); keys != nil {
			_ = n.sendKeys(ctx, pane, keys...)
			select { // the dialog goes before the next look, which would otherwise answer it again
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		if keys := codexSkipUpdateKeys(text); keys != nil {
			_ = n.sendKeys(ctx, pane, keys...)
			_ = backoff.Sleep(ctx, codexDialogPause)
		}
	}
	message := fmt.Sprintf("Codex 已经在电脑上的新标签里打开了，但 %g 秒内没认出它这次的会话（第一条消息还没进它的会话记录）", maxWait.Seconds())
	if agent, err := n.paneAgent(ctx, pane); err == nil && agent != nil && agent.Agent == "codex" {
		return "", &rpc.Error{Code: proto.CodeAgentStartStalled, Message: message}
	}
	return "", errors.New(message)
}

// codexTrustKeys are the keys that answer Codex's folder trust dialog by trusting the folder, nil when the screen does
// not show that dialog with its cursor. The dialog is known by its question asking about trust (0.163 and 0.167 "Trust
// this folder?", 0.153 "Do you trust the contents of this directory?"), and the option to pick by what it says
// ("Trust and continue", "Yes, continue"), not by its number or the other option's label: 0.167 has "2. Back to Agent
// Command Center" where 0.163 had "2. Quit". The cursor is walked to it and enter picks it. Only the question counts:
// an approval's command above its "Yes, proceed" may say trust too.
func codexTrustKeys(text string) []string {
	d := screen.ParseDialog(text)
	if d == nil || d.Cursor == "" || !strings.Contains(strings.ToLower(d.Question), "trust") {
		return nil
	}
	cur, trust := -1, -1
	for i, o := range d.Options {
		if o.Key == d.Cursor {
			cur = i
		}
		if l := strings.ToLower(o.Label); trust < 0 && (strings.HasPrefix(l, "trust") || strings.HasPrefix(l, "yes")) {
			trust = i
		}
	}
	if cur < 0 || trust < 0 {
		return nil
	}
	var keys []string
	for i := cur; i < trust; i++ {
		keys = append(keys, "down")
	}
	for i := cur; i > trust; i-- {
		keys = append(keys, "up")
	}
	return append(keys, "enter")
}

func codexThreadFirstInput(path string) (time.Time, string, []string) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, "", nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	var began time.Time
	for lines := 0; sc.Scan() && lines < 200; lines++ {
		line := sc.Bytes()
		if lines == 0 {
			began = lineTime(line)
		}
		if !strings.Contains(string(line), `"UserMessage"`) {
			continue
		}
		var l struct {
			Type    string `json:"type"`
			Payload struct {
				Type string `json:"type"`
				Item struct {
					Type    string `json:"type"`
					Content []struct {
						Text string `json:"text"`
						Type string `json:"type"`
						Path string `json:"path"`
					} `json:"content"`
				} `json:"item"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &l) != nil || l.Payload.Type != "item_completed" || l.Payload.Item.Type != "UserMessage" {
			continue
		}
		var b strings.Builder
		var images []string
		for _, c := range l.Payload.Item.Content {
			b.WriteString(c.Text)
			if c.Type == "local_image" && c.Path != "" {
				images = append(images, c.Path)
			}
		}
		return began, b.String(), images
	}
	return began, "", nil
}

// codexStartError starts what `personad codex-start` prints when it cannot run the launcher. codexStartNote starts
// what it prints and goes on (the agent sandbox not wrapping the start): never read as a failure, since the Codex it
// then runs has the message.
const (
	codexStartError = "personad codex-start:"
	codexStartNote  = "personad codex-start (note):"
)

// codexStartFile is what `personad codex-start` runs: the launcher's words (variables set in front, `A=1 codex …`,
// then the command and its arguments) and the first message.
type codexStartFile struct {
	ShellLauncher string           `json:"shell_launcher,omitempty"`
	ShellArgsAt   int              `json:"shell_args_at,omitempty"`
	Source        modelhttp.Source `json:"model_source,omitzero"`
	Argv          []string         `json:"argv"`
	Prompt        string           `json:"prompt"`
	Images        []string         `json:"images,omitempty"`
	// Agent is the HERDR_AGENT the words run with (hostherdr.go): "codex" for a Codex started in a herdr pane; "" leaves
	// the variable as it is (tab-start, other hosts).
	Agent string `json:"agent,omitempty"`
	// Dir is the directory the words run in ("": the shell's): the conversation's. A start in a pane the shell of
	// which is elsewhere (a switch from Claude Code, engine_switch.go) runs Codex there, which records it as the
	// thread's directory, and a resume finds its thread's files from there. No cd is typed: nothing but codex-start
	// and its file goes to the shell.
	Dir string `json:"dir,omitempty"`
}

// CodexStart is `personad codex-start <file>`: it claims a codexStartFile (renames it away, then reads and removes
// it), changes to its directory, then runs its words with any message as one more argument after "--", in place of
// itself. Neither is parsed as shell code. Claimed by a rename, the file is either this process's or withdrawn by the node (a
// switch whose start gave up on it, codexMessageMayHaveGone): never both. The file's agent replaces a HERDR_AGENT the
// shell had: appended, the inherited one would come first, and that is the one getenv and herdr read.
func CodexStart(args []string) error {
	if len(args) != 1 {
		return errors.New(codexStartError + " usage: personad codex-start <file>")
	}
	b, err := claimCodexStartFile(args[0])
	var f codexStartFile
	if err == nil {
		err = json.Unmarshal(b, &f)
	}
	if err != nil {
		return fmt.Errorf("%s the first message is gone: %v", codexStartError, err)
	}
	words := f.Argv
	env := os.Environ()
	var explicit []string
	if f.Dir != "" {
		if err := os.Chdir(f.Dir); err != nil {
			return fmt.Errorf("%s %v", codexStartError, err)
		}
		if _, set := os.LookupEnv("PWD"); set { // what the shell said its directory was: the one it runs in now
			env = append(shellcmd.WithoutEnv(env, []string{"PWD"}), "PWD="+f.Dir)
			explicit = append(explicit, "PWD="+f.Dir)
		}
	}
	if f.Agent != "" {
		env = append(shellcmd.WithoutEnv(env, []string{herdrAgentEnv}), herdrAgentEnv+"="+f.Agent)
		explicit = append(explicit, herdrAgentEnv+"="+f.Agent)
	}
	if f.Source.Role != "" {
		bin, _ := os.Executable()
		sourceEnv := modelSourceEnvironment(f.Source, bin)
		env = append(shellcmd.WithoutEnv(env, shellcmd.EnvNames(sourceEnv)), sourceEnv...)
		explicit = append(explicit, sourceEnv...)
	}
	for len(words) > 0 && shellcmd.AssignRe.MatchString(words[0]) {
		env = append(env, words[0])
		explicit = append(explicit, words[0])
		words = words[1:]
	}
	if len(words) == 0 {
		return errors.New(codexStartError + " no command")
	}
	var shellWords []string
	if f.ShellLauncher != "" {
		offset := f.ShellArgsAt - (len(f.Argv) - len(words))
		if !shellcmd.NameRe.MatchString(f.ShellLauncher) || offset < 1 || offset > len(words) || filepath.Base(words[0]) != "codex" {
			return errors.New(codexStartError + " invalid shell launcher")
		}
		if _, err := interactiveShell(); err != nil {
			return err
		}
		shellWords = append([]string{f.ShellLauncher}, words[offset:]...)
	}
	path, err := exec.LookPath(words[0])
	if err != nil && (shellWords != nil || words[0] == "codex" && runtime.GOOS != "windows") {
		// A native launcher may exist only as an rc function or on the rc-provided PATH.
		if _, shellErr := exec.LookPath(codexStartShellProgram()); shellErr == nil {
			path, err = words[0], nil
		}
	}
	if err != nil {
		return fmt.Errorf("%s %s not found in PATH", codexStartError, words[0])
	}
	// On Windows the launcher may be a batch file (npm's codex.cmd): the program behind it, never cmd.exe with the message.
	path, env, err = codexStartProgram(path, f.Prompt != "" || len(f.Images) > 0, env)
	if err != nil {
		return fmt.Errorf("%s %v", codexStartError, err)
	}
	argv := append([]string(nil), words...)
	if shellWords == nil && filepath.Base(words[0]) == "codex" && (filepath.IsAbs(words[0]) || runtime.GOOS == "windows") {
		home, _ := os.UserHomeDir()
		cwd, _ := os.Getwd()
		argv, env = codexModelSource(argv, env, cwd, home)
	}
	for _, image := range f.Images {
		argv = append(argv, "--image", image)
	}
	if f.Prompt != "" || len(f.Images) > 0 { // a resume without a message (`personad tab-start`, pi.go) runs the words alone
		argv = append(argv, "--", f.Prompt)
	}
	if filepath.Base(argv[0]) == "codex" {
		home, _ := os.UserHomeDir()
		cwd, _ := os.Getwd()
		if err := guardCodexWritableSymlinks(context.Background(), argv, env, cwd, home); err != nil {
			return fmt.Errorf("%s %w", codexStartError, err)
		}
	}
	if shellWords != nil {
		shellWords = append(shellWords, argv[len(words):]...)
	}
	name := f.ShellLauncher
	if name == "" {
		name = filepath.Base(words[0])
	}
	env, err = launchpolicy.Apply(identity.HomeDir(), name, env)
	if err != nil {
		return err
	}
	if shellWords == nil && argv[0] == "codex" && filepath.IsAbs(path) {
		argv[0] = path
	}
	path, argv, env, _ = codexStartExec(path, argv, env, explicit, shellWords)
	if err := codexStartCommandLine(argv); err != nil {
		return fmt.Errorf("%s %w", codexStartError, err)
	}
	return osproc.Exec(path, argv, env)
}

// claimCodexStartFile takes codex-start's file at path: renamed away first, then read and removed. A file the node
// withdrew first (codexMessageMayHaveGone) is gone: an error, and nothing of it runs. A rename another program holds
// up for a moment (claimBusy: a scanner opening the new file on Windows) is tried again for claimWait.
func claimCodexStartFile(path string) ([]byte, error) {
	taken := path + ".taken"
	deadline := time.Now().Add(claimWait)
	for {
		err := claimRename(path, taken)
		if err == nil {
			break
		}
		if !claimRetryable(err) || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer os.Remove(taken)
	return os.ReadFile(taken)
}

// claimWait bounds how long codex-start tries again a claim another program holds up; claimRename renames and
// claimRetryable tells such a refusal (claimBusy), variables so a test can hold a claim up.
var (
	claimWait      = 2 * time.Second
	claimRename    = os.Rename
	claimRetryable = claimBusy
)

// codexStartNotef prints a note of codex-start's that it goes on after (codexStartNote): never what a start reads as
// codex-start failing (codexStartError).
func codexStartNotef(w io.Writer, format string, a ...any) {
	fmt.Fprintf(w, codexStartNote+" "+format+"\n", a...)
}

// The rc file may change directory or export defaults. Restore the start's decisions without parsing them as code.
// Only the names of the saved environment entries reach argv; values can be secrets. Indirection never evals them.
// A carrier holds the whole NAME=value assignment: even NAME= is nonempty and restores an explicitly empty value.
const codexNativeStartScript = `
builtin cd -- "$1" || exit
shift
while [ "$1" != -- ]; do
  if [ -n "${ZSH_VERSION-}" ]; then
    [ -n "${(P)1}" ] || exit 1
    builtin export "${(P)1}" || exit
  else
    [ -n "${!1}" ] || exit 1
    builtin export "${!1}" || exit
  fi
  builtin unset "$1" || exit
  shift
done
shift
if [[ -n "${PERSONA_MODEL_SOURCE_BIN-}" && -n "${PERSONA_MODEL_SOURCE_HOSTS-}" ]]; then
  function __persona_source_codex { "${PERSONA_MODEL_SOURCE_BIN}" model-source codex "$@"; }
  if [[ -n "${ZSH_VERSION-}" ]] && (( $+functions[codex] )); then
    functions[__persona_source_user_codex]=$functions[codex]
    function codex { __persona_source_user_codex "$@"; }
  elif [[ -n "${BASH_VERSION-}" ]] && builtin declare -F codex >/dev/null; then
    eval "$(builtin declare -f codex | sed '1s/codex/__persona_source_user_codex/')"
    function codex { __persona_source_user_codex "$@"; }
  else
    function codex { __persona_source_codex "$@"; }
  fi
  function command { if [[ "$1" == codex ]]; then shift; __persona_source_codex "$@"; else builtin command "$@"; fi; }
fi
launcher=$1
shift
builtin eval -- "$launcher"' "$@"'
`

// codexStartExec is what codex-start execs for its words (path, argv, env): in the agent sandbox when it is on
// (agentsandbox.go), for a Codex only when it is sure to run danger-full-access in its own process (codexInner). A
// managed launcher (`personad launch`) is left to Launch, which wraps its own start; other words (pi resumed by
// tab-start) are not in this phase. Not wrapped, they come back as they are.
func codexStartExec(path string, argv, env, explicit []string, shellWords []string) (string, []string, []string, sandbox.AgentStatus) {
	if len(argv) == 0 || filepath.Base(argv[0]) != "codex" {
		return path, argv, env, sandbox.AgentStatus{State: sandbox.AgentOff}
	}
	home, _ := os.UserHomeDir()
	cwd, _ := os.Getwd()
	inner := func() *sandbox.StatusReason { return codexInnerReason(argv, env, cwd, home) }
	run := append([]string{path}, argv[1:]...)
	if shellWords != nil || argv[0] == "codex" && runtime.GOOS != "windows" {
		// A different shell's rc file must not override the user's native launcher function.
		if shell, err := exec.LookPath(codexStartShellProgram()); err == nil {
			// Resolve a same-name function after its rc file, without expanding aliases twice or parsing data as code.
			run = []string{shell, "-ic", codexNativeStartScript, "persona-codex-start", cwd}
			prefix := "__PERSONA_CODEX_START_" + rand.Text() + "_"
			for i, assignment := range explicit {
				name := prefix + strconv.Itoa(i)
				env = append(env, name+"="+assignment)
				run = append(run, name)
			}
			if shellWords == nil {
				shellWords = argv
			}
			run = append(append(run, "--"), shellWords...)
		}
	}
	logf := func(format string, a ...any) { codexStartNotef(os.Stderr, format, a...) }
	wrapped, wenv, st := wrapAgent("codex-start", home, identity.DataDir(home), cwd, nil, inner, run, env, logf)
	if wrapped[0] == path {
		return path, argv, env, st
	}
	return wrapped[0], wrapped, wenv, st
}
