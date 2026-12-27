package node

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// A new chat in the Codex App, started from the phone (#5726). The
// App takes no chat with a first message from outside: codex://new only fills its composer, and its codex_app MCP
// channel takes only the App's own processes. It does list any chat its Codex home has from an interactive source
// (vscode among them: what an app-server's threads are), opens one at codex://threads/<id>, and runs a turn in one it
// has loaded when a follower asks (thread-follower-start-turn, codex_desktop.go). So a start with codexAppLauncher:
//
//  1. starts the chat through the local Codex launcher (as `codex app-server` over stdio, client
//     codexAppClient): thread/start in the folder, then thread/name/set with the title, which writes the chat (Codex
//     writes one at its first turn otherwise); no model request; the app-server exits;
//  2. sends the first message as to any chat of the App (sendCodexDesktop): the App opens it (in front), and runs the
//     turn. Until then the App does not list it: a chat with no message is not in its sidebar.
//
// The chat is in the App's sidebar in the project its folder is in, or among the chats in no project, and the App runs
// it with its own settings. Persona lists it as one of the App's chats by its originator (codexOrigin.persona).

// codexAppLauncher is the launcher a computer whose Codex App runs offers (launchers.list), codexAppSource its Source;
// codexAppClient is the client name the chats are started with, which Codex writes as their originator.
const (
	codexAppLauncher = "codex-app"
	codexAppSource   = "codex_app"
	codexAppClient   = codex.DesktopClientName
)

// codexAppModelLocked says why New Agent's model does not apply to the launcher; codexAppCheckMsg why Settings ›
// Models' Test has nothing to run for it.
const (
	codexAppCheckMsg = "这个启动器在 Codex App 里新开对话，用的是 App 自己的设置，没有可以单独测试的命令。"
)

var (
	// codexAppSeedWait bounds the App's codex starting the chat.
	codexAppSeedWait = 30 * time.Second

	// codexAppCLI is the Codex CLI the App bundles (the same version as the App's own app-server), else one on PATH or
	// where Codex installs (a variable: tests use their own).
	codexAppCLI = func() (string, error) {
		if runtime.GOOS == "windows" {
			if p := desktop.BundledCLI(); p != "" {
				return p, nil
			}
		}
		if p := bundledCodexCLI(); p != "" {
			return p, nil
		}
		return agentExecutable("codex")
	}

	// bundledCodexCLI is the Codex CLI bundled with the desktop app (ChatGPT on macOS, Codex on Windows), "" when
	// there is none (a variable: tests use their own). Its program name is codex, so herdr, codex-start and
	// codexEffortInherited take it for plain codex.
	bundledCodexCLI = desktop.ExecutableCLI

	// seedCodexAppChat starts a chat named title in dir with codex in home, and returns its thread id (a variable:
	// tests start their own).
	seedCodexAppChat          = (*Node).startCodexAppChat
	seedCodexAppChatInProject = (*Node).startCodexAppChatInProject
)

// isCodexAppLauncher: name is the Codex App's launcher, not a login shell's of that name.
func isCodexAppLauncher(name string) bool {
	return name == codexAppLauncher && !shellLauncherNames()[name]
}

// errCodexAppLauncherInTerminal refuses the Codex App's launcher where a terminal would run it.
var errCodexAppLauncherInTerminal = errors.New("codex-app 只在 Codex App 里新开对话，不能在终端里运行；换一个启动器。")

// terminalLauncher is the launcher a start in a terminal runs (control.go start): the Codex App's runs nowhere but in
// its App. A resume naming it (New Agent's launcher, which the hub sends for a session nothing says the launcher of)
// runs plain codex; a new start with it is refused (session.start sends it to the App before this; Run Agent Here and
// a work session would type it into a shell).
func terminalLauncher(launcher, resume string) (string, error) {
	switch {
	case isCodexAppLauncher(launcher) && resume == "":
		return "", errCodexAppLauncherInTerminal
	case isCodexAppLauncher(launcher):
		return "codex", nil
	}
	return launcher, nil
}

// withCodexAppLauncher is list with the Codex App's launcher after it, on a computer whose App runs for this node's
// Codex home (its bus accepts connections) and where a Codex CLI to start chats with is found; added reports whether it was.
// A launcher of the login shell's with its name is left as it is: that one runs.
func (n *Node) withCodexAppLauncher(list []proto.Launcher) (out []proto.Launcher, added bool) {
	if n.sessionScope != nil || !codexDesktopAvailable(n.codexHome()) || slices.ContainsFunc(list, func(l proto.Launcher) bool { return l.Name == codexAppLauncher }) {
		return list, false
	}
	if _, err := codexAppCLI(); err != nil && !shellLauncherNames()["codex"] {
		return list, false
	}
	return append(slices.Clone(list), proto.Launcher{Name: codexAppLauncher, Source: codexAppSource, Agent: "codex"}), true
}

// startInCodexApp starts a new chat in the Codex App for a start with its launcher; handled false for any other start
// (and a resume: a chat of the App is continued by a message, codex_desktop.go).
func (n *Node) startInCodexApp(ctx context.Context, p runtimeStartParams, nameHint string) (s *proto.Session, err error, handled bool) {
	if !isCodexAppLauncher(p.Launcher) || p.Resume != "" {
		return nil, nil, false
	}
	s, err = n.newCodexAppChat(ctx, p, nameHint)
	return s, err, true
}

func (n *Node) newCodexAppChat(ctx context.Context, p runtimeStartParams, nameHint string) (*proto.Session, error) {
	if p.ContextBinding != nil {
		return nil, contextpolicy.Refuse(contextpolicy.Unsupported)
	}
	if n.sessionScope != nil {
		return nil, refusal("desktop_scope_unavailable", "Desktop sessions are unavailable in a scoped node.", nil)
	}
	home := n.codexHome()
	projectID, err := parseCodexDesktopProjectID(home, p.DesktopProjectID)
	if err != nil {
		return nil, err
	}
	if !codexDesktopAvailable(home) {
		return nil, codexDesktopUnavailable(ctx)
	}
	if p.PermissionMode == "plan" {
		// The App runs the chat in its own mode, and a plan waiting for approval there could not be answered here.
		return nil, readonlyStartUnsupported()
	}
	prompt := strings.TrimSpace(p.Prompt)
	if prompt == "" && len(p.Images) == 0 {
		// The App lists a chat once it has a message: one with none would be nowhere to be seen.
		return nil, refusal("codex_needs_prompt", "在 Codex App 里新开对话需要第一条消息，这次没有发送。", nil)
	}
	model, effort := strings.TrimSpace(p.Model), strings.TrimSpace(p.Effort)
	if model != "" && !proto.ValidModelID(model) {
		return nil, fmt.Errorf("invalid model %q", model)
	}
	cli, _ := codexAppCLI() // Fallback for a desktop installation outside the interactive shell.
	title := harness.DesktopLaunchTitle(cmp.Or(prompt, nameHint), "")
	dir, err := n.codexAppStartDir(ctx, p.Cwd, cmp.Or(prompt, nameHint))
	if err != nil {
		return nil, err
	}
	var thread string
	if projectID == "" {
		thread, err = seedCodexAppChat(n, ctx, cli, home, dir, title)
	} else {
		thread, err = seedCodexAppChatInProject(n, ctx, cli, home, dir, title, projectID)
	}
	if err != nil && !validID(thread) {
		if maybeDelivered(err) {
			return nil, err
		}
		return nil, fmt.Errorf("Codex 没能新开对话：%v", err)
	}
	if !validID(thread) {
		return nil, uncertain(errors.New("Codex returned no valid identifier for the new desktop chat"))
	}
	s := &proto.Session{SessionID: n.codexPublicID(home, thread), Cwd: dir, Title: title, Agent: "codex",
		Launcher: codexAppLauncher, Status: proto.StatusIdle, StartedByPersona: true, UpdatedAt: time.Now().UTC()}
	n.state.Put(s.SessionID, sessions.Record{Launcher: codexAppLauncher, Cwd: dir, StartedAt: s.UpdatedAt,
		DesktopPendingModel: model, DesktopPendingEffort: effort})
	if err != nil {
		return s, desktopCreatedError(s, err, false)
	}
	log.Printf("new Codex App chat %s in %s", thread, dir)
	publicID := n.codexPublicID(home, thread)
	src := codexSource{home: home, thread: thread, path: rolloutPath(home, thread)}
	if err := n.finishCreatedCodexAppSettings(ctx, publicID, src); err != nil {
		log.Printf("new Codex App chat %s: initial settings (%q, %q) did not take: %v", thread, model, effort, err)
		return s, desktopCreatedError(s, err, false)
	}
	s.Model, s.Effort = n.codexAppPickOf(publicID).Initial(model, effort)
	if err := n.sendCodexDesktop(ctx, src, p.Prompt, p.Images); err != nil {
		log.Printf("new Codex App chat %s: the first message did not go in: %v", thread, err)
		return s, desktopCreatedError(s, err, true)
	}
	n.notifyCodex()
	s.Status = proto.StatusWorking
	return s, nil
}

// A thread whose creation reached the desktop may have no rollout yet (for example, naming failed).
// Keep its first-message retry on the owning App even before the normal catalog can recognize it.
func (n *Node) sendCreatedCodexApp(ctx context.Context, id, text string, images []proto.Image) (bool, error) {
	if n.state == nil {
		return false, nil
	}
	if err := n.state.Loaded(ctx); err != nil {
		return true, err
	}
	state, known := n.state.Get(id)
	if !known || state.Launcher != codexAppLauncher {
		return false, nil
	}
	if n.sessionScope != nil || n.codexBlocked(id) {
		return true, refusal("codex_read_only", "The desktop session is outside this node's scope or has an identity conflict.", nil)
	}
	if _, writer, err := n.codexOwner(id); err == nil && writer.releasedDesktop {
		return false, nil // an explicit continuation resumed this original thread on the shared app-server
	}
	refs, err := assistantskills.References(text)
	if err != nil {
		return true, skillSelectionError(err)
	}
	if len(refs) > 0 {
		return true, skillSelectionError(assistantskills.ErrReference)
	}
	src, known := n.codexSource(id)
	if !known {
		return true, refusal("codex_read_only", "The desktop session's source is not available yet. Reopen it in Codex before sending.", nil)
	}
	if err := n.finishCreatedCodexAppSettings(ctx, id, src); err != nil {
		return true, err
	}
	return true, n.sendCodexDesktop(ctx, src, text, images)
}

// finishCreatedCodexAppSettings recovers initial setup on the original native thread. Requested values are kept
// separately from confirmed settings, so a failed readback never silently sends its first message on another model.
func (n *Node) finishCreatedCodexAppSettings(ctx context.Context, id string, src codexSource) error {
	state, _ := n.state.Get(id)
	model, effort := state.DesktopPendingModel, state.DesktopPendingEffort
	if model == "" && effort == "" {
		return nil
	}
	if err := n.setCodexDesktopSettings(ctx, id, src, model, effort); err != nil {
		return err
	}
	n.state.Update(id, func(cur *sessions.Record) bool {
		if cur.DesktopPendingModel != model || cur.DesktopPendingEffort != effort {
			return false
		}
		cur.DesktopPendingModel, cur.DesktopPendingEffort = "", ""
		return true
	})
	return nil
}

// codexAppStartDir is where a new chat of the App runs: dir (~ expanded), made when it is not there yet but the folder
// it goes in is (New Agent's new folder); with none, a folder of its own where the App keeps a chat in no project,
// ~/Documents/Codex/<date>/<slug of its first message's first line>, made now.
func (n *Node) codexAppStartDir(ctx context.Context, dir, first string) (string, error) {
	if strings.TrimSpace(dir) != "" {
		path, err := n.resolveStartDir(ctx, dir, true, false)
		var mkdir *os.PathError
		if errors.As(err, &mkdir) {
			return "", fmt.Errorf("建不了文件夹 %s：%v", mkdir.Path, err)
		}
		return path, err
	}
	day := filepath.Join(n.home, "Documents", "Codex", time.Now().Format("2006-01-02"))
	line, _, _ := strings.Cut(strings.TrimSpace(first), "\n")
	base := desktop.WorkdirSlug(line)
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		p := filepath.Join(day, name)
		if err := os.MkdirAll(day, 0o755); err != nil {
			return "", fmt.Errorf("建不了文件夹 %s：%v", day, err)
		}
		switch err := os.Mkdir(p, 0o755); {
		case err == nil:
			return p, nil
		case errors.Is(err, os.ErrExist) && i < 100:
			continue // another chat's: one of its own
		default:
			return "", fmt.Errorf("建不了文件夹 %s：%v", p, err)
		}
	}
}

// codexAppSlug is a folder name from a line of text, as the App names one: its ASCII words, lower case, joined by "-",
// whole words up to 40 characters; "chat" when it has none.
func (n *Node) startCodexAppChat(ctx context.Context, cli, home, dir, title string) (string, error) {
	return n.startCodexAppChatInProject(ctx, cli, home, dir, title, "")
}

func (n *Node) startCodexAppChatInProject(ctx context.Context, cli, home, dir, title, projectID string) (string, error) {
	thread := ""
	err := n.withCodexAppServer(ctx, cli, home, dir, func(call codexAppCall) error {
		var startErr error
		thread, startErr = external.StartDesktopThread(call, dir, title, projectID, codexDeliveryErrors())
		return startErr
	})
	return thread, err
}

func (n *Node) startCodexStdio(ctx context.Context, cli, home, dir string, args ...string) (*appserver.Stdio, error) {
	return appserver.New(appserver.Config{}).StartStdio(ctx, codexAppSeedWait, func(ctx context.Context) (*exec.Cmd, error) {
		env := append(harness.DesktopLaunchEnvironment(os.Environ(), assistantOnlyEnvNames()), "CODEX_HOME="+home)
		args = append([]string{"app-server"}, args...)
		cmd, err := shellCmd(ctx, n.programScript("codex", cli), args...)
		if err != nil {
			var program string
			if program, env, err = codexStartProgram(cli, true, env); err != nil {
				return nil, err
			}
			cmd = exec.CommandContext(ctx, program, args...)
			killGroupOnCancel(cmd)
		}
		cmd.Dir, cmd.Env = dir, env
		if bin := desktop.NodeBin(cli); bin != "" {
			path := withDirsAfter(shellcmd.EnvValue(cmd.Env, "PATH"), []string{bin})
			cmd.Env = append(shellcmd.WithoutEnv(cmd.Env, []string{"PATH"}), "PATH="+path)
		}
		prepareDesktopChild(cmd)
		return cmd, nil
	})
}
