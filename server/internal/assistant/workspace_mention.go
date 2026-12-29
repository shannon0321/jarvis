package assistant

// Leading composer references give the assistant the workspace to dispatch to or the shared chat to read.
// The original room address stays in its tag so the transcript still links to the same chat.

import (
	"context"
	"html"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// leadingContextRe is one attributed context block at the start of what is left of a message: the clients put the
// picked contexts in front, so a block further on (one quoted inside another's text) is never taken for a mention.
var leadingContextRe = lazyre.New(`(?s)^\s*<` + compat.ContextPattern() + `\b([^>]*)>(.*?)</` + compat.ContextPattern() + `>`)

// contextAttrRe is one name="value" on a context tag.
var contextAttrRe = lazyre.New(`([a-z_]+)="([^"]*)"`)

const (
	// workspaceSessionsMost is how many of the agents that worked in a workspace its block lists.
	workspaceSessionsMost = 5
	// workspaceListWait is how long a mention waits for the computer's sessions; past it the block goes without them.
	workspaceListWait = 3 * time.Second
)

// fillMentions expands leading workspace and Main chat references. Only fully resolved workspaces count
// as the user's own words for secret handoff. Each must name only the kind "workspace" (as
// its own attribute, not data-kind), and no other context block is anywhere in it. A block an app put in it carries
// someone else's words (a mail or a Lark message handed on from the Inbox, a page's selection used as context or for an
// AI edit, another conversation's message, a document, a to-do's decisions): such a message is not the user's asking,
// whoever sent it (the decision on #3962).
func (s *Service) fillMentions(ctx context.Context, text string, main bool) (filled string, own bool) {
	if !contextTagRe.MatchString(text) {
		return text, true
	}
	own = true
	var b strings.Builder
	rest := text
	for {
		m := leadingContextRe.FindStringSubmatchIndex(rest)
		if m == nil {
			break
		}
		block := rest[:m[1]]
		tag := rest[m[2]:m[3]]
		attrs := contextAttrs(tag)
		workspace := false
		switch attrs["kind"] {
		case "context":
			// Keep the original address and any other attributes. A resend already carries the note.
			id := attrs["room_id"]
			if main && strings.HasPrefix(id, "room_") && attrs["url"] == "/rooms/"+id && strings.TrimSpace(rest[m[4]:m[5]]) == "" {
				block = rest[:m[4]] + "\n" + prompts.RenderRoomMention() + "\n" + rest[m[5]:m[1]]
			}
		case "workspace":
			if filled, ok := s.workspaceBlock(ctx, attrs); ok {
				lead := block[:len(block)-len(strings.TrimLeft(block, " \t\r\n"))]
				block, workspace = lead+filled, true
			}
		}
		own = own && workspace && onlyWorkspaceKind(tag)
		b.WriteString(block)
		rest = rest[m[1]:]
	}
	b.WriteString(rest)
	return b.String(), own && !contextTagRe.MatchString(rest)
}

// contextTagRe is a context block's opening tag, with its attributes.
var contextTagRe = lazyre.New(`<` + compat.ContextPattern() + `\b([^>]*)>`)

// kindAttrRe is a context tag's own kind="…" attribute (not data-kind="…" and the like).
var kindAttrRe = lazyre.New(`(?:^|\s)kind="([^"]*)"`)

// onlyWorkspaceKind: tag (a context tag's attributes) names a kind, and every kind it names is "workspace".
func onlyWorkspaceKind(tag string) bool {
	kinds := kindAttrRe.FindAllStringSubmatch(tag, -1)
	for _, k := range kinds {
		if k[1] != "workspace" {
			return false
		}
	}
	return len(kinds) > 0
}

// contextAttrs are a context tag's attributes, unescaped.
func contextAttrs(tag string) map[string]string {
	out := map[string]string{}
	for _, m := range contextAttrRe.FindAllStringSubmatch(tag, -1) {
		out[m[1]] = html.UnescapeString(m[2])
	}
	return out
}

// workspaceBlock is the filled-in block for a mention with these attributes; false when it names no computer the hub
// knows or no folder.
func (s *Service) workspaceBlock(ctx context.Context, attrs map[string]string) (string, bool) {
	d, cwd, ok := s.workspaceDevice(ctx, attrs)
	if !ok {
		return "", false
	}
	w := prompts.WorkspaceMention{Title: strings.TrimSpace(attrs["title"]), Machine: d.ID, MachineName: firstNonEmpty(d.Name, d.ID),
		Cwd: cwd, Branch: strings.TrimSpace(attrs["branch"]), Online: d.Online}
	if w.Title == "" {
		w.Title = path.Base(strings.TrimRight(cwd, `/\`))
	}
	if d.Online {
		lctx, cancel := context.WithTimeout(ctx, workspaceListWait)
		list, err := s.sessions(lctx, d.ID)
		cancel()
		if err == nil {
			loc := s.location(ctx)
			for _, ss := range workspaceSessions(visibleDirectorySessions(list), cwd) {
				ws := prompts.WorkspaceSession{Title: clip(oneLine(firstNonEmpty(ss.Title, path.Base(ss.Cwd))), 80), Agent: firstNonEmpty(ss.AgentLabel, ss.Agent, "claude"),
					Status: ss.Status, ID: ss.SessionID}
				if !ss.UpdatedAt.IsZero() {
					ws.When = ss.UpdatedAt.In(loc).Format("01-02 15:04")
				}
				if sub := sessionDir(ss); !sameDir(sub, cwd) {
					ws.Cwd = sub
				}
				w.Sessions = append(w.Sessions, ws)
			}
		} else {
			s.logf("assistant: workspace mention on %s: sessions: %v", d.ID, err)
		}
	}
	return prompts.RenderWorkspaceMention(w), true
}

// workspaceDevice is the computer and folder a workspace mention's attributes name; false when either is missing or the
// computer is not one the manager knows (the mention then stays as the app wrote it).
func (s *Service) workspaceDevice(ctx context.Context, attrs map[string]string) (Device, string, bool) {
	machine, cwd := strings.TrimSpace(attrs["machine"]), strings.TrimSpace(attrs["cwd"])
	if machine == "" || cwd == "" {
		return Device{}, "", false
	}
	d, ok := s.device(ctx, machine)
	return d, cwd, ok
}

// workspaceSessions are the agents (not the assistant's own conversations) whose folder is dir or under it, the most
// recently active first, at most workspaceSessionsMost.
func workspaceSessions(list []proto.Session, dir string) []proto.Session {
	var out []proto.Session
	for _, ss := range list {
		if ss.Assistant {
			continue
		}
		if d := sessionDir(ss); sameDir(d, dir) || underDir(d, dir) {
			out = append(out, ss)
		}
	}
	slices.SortStableFunc(out, func(a, b proto.Session) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	if len(out) > workspaceSessionsMost {
		out = out[:workspaceSessionsMost]
	}
	return out
}

// sessionDir is where a session works: the node-verified folder when it has one.
func sessionDir(ss proto.Session) string {
	return firstNonEmpty(ss.WorkspaceCwd, ss.Cwd)
}

func sameDir(a, b string) bool {
	return a != "" && strings.TrimRight(a, `/\`) == strings.TrimRight(b, `/\`)
}

func underDir(sub, dir string) bool {
	d := strings.TrimRight(dir, `/\`)
	return d != "" && sub != "" && (strings.HasPrefix(sub, d+"/") || strings.HasPrefix(sub, d+`\`))
}
