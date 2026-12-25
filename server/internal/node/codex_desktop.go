package node

import (
	"context"
	"net"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/desktop"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const codexDesktopTimeout = 60 * time.Second

const codexDesktopUnavailableKey = "codex-desktop.control_unavailable"

// This refusal is safe to retry: no turn or settings request reached the App. Keep transport diagnostics out of
// the user-facing message, including the stale socket's path after an App update removes the bus.
func codexDesktopUnavailable(ctx context.Context) error {
	return refusal("codex_read_only", i18n.T(i18n.From(ctx), codexDesktopUnavailableKey), nil)
}

// codexDesktopLoadWait: how long a thread the App has not loaded (one a thread just created, one not opened since the
// App started) is given to load after the App is asked to open it.
var codexDesktopLoadWait = 30 * time.Second

var codexDesktopBus = &desktop.Bus{}
var openCodexThread = desktop.OpenThread

func codexDesktopAvailable(home string) bool { return codexDesktopBus.Available(home) }

func dialCodexDesktop(ctx context.Context, home string) (*appserver.Desktop, error) {
	return appserver.New(appserver.Config{}).DialDesktop(ctx, func(ctx context.Context) (net.Conn, error) {
		return codexDesktopBus.Dial(ctx, home)
	}, identity.NewUUID)
}

// sendCodexDesktop runs a turn in a thread the Codex App has loaded.
func (n *Node) sendCodexDesktop(ctx context.Context, src codexSource, text string, images []proto.Image) error {
	// Refuse before saving attachments for an unavailable App.
	if !codexDesktopAvailable(src.home) {
		return codexDesktopUnavailable(ctx)
	}
	paths, err := n.saveImages(images)
	if err != nil {
		return refusal("bad_image", err.Error(), nil)
	}
	return n.sendIdleCodexDesktop(ctx, src, text, paths)
}

// startCodexDesktopTurn asks the window owning src's thread to run a turn with input, as the App's own composer does.
func (n *Node) startCodexDesktopTurn(ctx context.Context, src codexSource, input []map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, codexDesktopTimeout)
	defer cancel()
	c, err := dialCodexDesktop(ctx, src.home)
	if err != nil {
		return codexDesktopUnavailable(ctx)
	}
	defer c.Close()
	owner, err := loadedCodexDesktopOwner(ctx, c, src.thread)
	if err != nil {
		return err
	}
	if err := external.SendDesktop(c, src.thread, owner.HandledByClient, identity.NewUUID(), input, codexDeliveryErrors()); err != nil {
		return err
	}
	n.notifyCodex()
	return nil
}

// interruptCodexDesktop stops the turn running in a thread the Codex App owns, as the App's own stop button does
// (thread-follower-interrupt-turn, mode "user-stop": the turn and the subagents it started). A thread no App window has
// loaded runs no turn there, and it is not opened to be stopped.
func (n *Node) interruptCodexDesktop(ctx context.Context, src codexSource) error {
	ctx, cancel := context.WithTimeout(ctx, codexDesktopTimeout)
	defer cancel()
	c, err := dialCodexDesktop(ctx, src.home)
	if err != nil {
		return codexDesktopUnavailable(ctx)
	}
	defer c.Close()
	if err := external.StopDesktop(c, src.thread, codexDeliveryErrors()); err != nil {
		return err
	}
	n.notifyCodex()
	return nil
}

// The Codex App's threads are listed like its sidebar: grouped by its projects, newest first, and those of the last
// few days with a state like herdr's — working while a turn runs; after it, done ("Unread") while the App's sidebar
// still marks the thread unread, idle once it was looked at in the App (or, as for any agent, in Persona).
// A process holding the rollout open only ever said "unknown", which the phone folds away with the quiet ones.
const codexDesktopRecent = 72 * time.Hour

// placeCodexDesktopIn is placeCodexDesktop with the App's state looked up once per home in a list pass (listPass).
func (n *Node) placeCodexDesktopIn(s *proto.Session, src codexSource, group string, subagent bool, pass *listPass) {
	app := pass.appState(src.home)
	s.SpaceKind = "codex_app"
	if pid, name := app.ProjectFor(group, s.Cwd); pid != "" && name != "" && !app.InNoProject(group) {
		s.SpaceID, s.SpaceName = "codex-app:"+pid, name
	} else {
		s.SpaceID, s.SpaceName = "codex-app:chats", "Codex 对话"
	}
	if src.path == "" || s.UpdatedAt.IsZero() || time.Since(s.UpdatedAt) >= codexDesktopRecent {
		return
	}
	s.Status, _ = desktopCatalog.RolloutTurn(src.path)
	if s.Status == proto.StatusDone && (subagent || !app.Unread(src.thread)) {
		s.Status = proto.StatusIdle // looked at in the App
	}
	if s.Status == proto.StatusWorking && !subagent && s.Capabilities != nil && s.Capabilities.Send {
		// Stopped from the phone as with the App's stop button (interruptCodexDesktop); a subagent stops with its chat.
		s.Capabilities.Interrupt = true
	}
}

// slotCodexDesktop numbers each project's threads newest first (thread ids are time-ordered), as the App lists them.
func slotCodexDesktop(list []proto.Session) {
	next := map[string]int{}
	for i := len(list) - 1; i >= 0; i-- { // list is sorted by session id, oldest first
		s := &list[i]
		if s.SpaceKind != "codex_app" {
			continue
		}
		s.SlotIndex = int32(next[s.SpaceID])
		next[s.SpaceID]++
	}
}

var codexOrigins codex.OriginCache

// codexThreadOrigin is where src's thread came from: its rollout's first line, or, once the App moved the rollout into
// its database and deleted it, the database row (codexAppThread.origin, #8191). Without either it says nothing.
func codexThreadOrigin(src codexSource) codex.Origin {
	disk := codexOrigins.Read(src.path)
	if t, ok := codexAppThreadOf(src); ok {
		o := t.Origin()
		o.Nickname = firstNonEmpty(o.Nickname, disk.Nickname)
		o.AgentPath = firstNonEmpty(o.AgentPath, disk.AgentPath)
		return o
	}
	return disk
}

// codexDesktopChat identifies an App chat independently of whether the App still exposes its control bus.
// An unavailable bus still leaves this a Desktop chat. The separate release-only resume path checks native ownership.
func codexDesktopChat(src codexSource) bool { return codexDesktopChatIn(src, nil) }

// codexDesktopChatIn is codexDesktopChat with sidebar state read once per home in a list pass (listPass).
func codexDesktopChatIn(src codexSource, pass *listPass) bool {
	if src.path == "" { // its rollout is gone: one the App's sidebar lists and its database has (codex_appdb.go), not a subagent
		t, ok := codexAppThreadOf(src)
		return ok && !t.Origin().Subagent
	}
	o := codexOrigins.Read(src.path)
	return o.Desktop && o.Parent == "" && (o.Persona || pass.appState(src.home).Listed(src.thread))
}

// loadedCodexDesktopOwner maps an unavailable window to the node's session refusal.
func loadedCodexDesktopOwner(ctx context.Context, c *appserver.Desktop, thread string) (appserver.DesktopFrame, error) {
	owner, err := c.WaitOwner(ctx, thread, codexDesktopLoadWait, openCodexThread)
	if err != nil {
		return owner, refusal("codex_desktop_not_loaded", appserver.DesktopNotLoadedMessage, nil)
	}
	return owner, nil
}

func folderKey(p string) string        { return pathutil.FolderKey(p) }
func pathWithin(dir, root string) bool { return pathutil.WithinFolder(dir, root) }
