package node

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/files"
	"github.com/shannon0321/jarvis/server/internal/node/folderaccess"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The destination owns path resolution: the hub cannot resolve a remote symlink.
func (n *Node) guardAgentDirectory(ctx context.Context, cwd string) error {
	cwd = proto.ExpandHome(strings.TrimSpace(cwd), n.home)
	if err := n.folderReadable(ctx, cwd); err != nil { // first: what follows reads the folder too
		return err
	}
	blocked := identity.IsAssistantDir(cwd)
	resolved, err := filepath.EvalSymlinks(cwd)
	if err == nil {
		cwd = resolved
	} else {
		cwd = filepath.Clean(cwd)
	}
	blocked = blocked || identity.IsAssistantDir(cwd)
	candidate, statErr := os.Stat(cwd)
	for _, state := range []string{n.dir, identity.DataDir(n.home)} {
		dirs, _ := os.ReadDir(state)
		for _, dir := range dirs {
			if identity.IsManagerDirName(strings.ToLower(dir.Name()), "tracks") {
				// A track's directory (tracks/<slug>, #13472), however its path is spelled.
				tracks := filepath.Join(state, dir.Name())
				if info, err := os.Stat(tracks); statErr == nil && err == nil && identity.ValidTrackSlug(strings.ToLower(filepath.Base(cwd))) {
					if parent, err := os.Stat(filepath.Dir(cwd)); err == nil && os.SameFile(parent, info) {
						blocked = true
					}
				}
				continue
			}
			if !identity.IsManagerDirName(dir.Name(), "assistant") {
				continue
			}
			expected := filepath.Join(state, dir.Name())
			if cwd == expected {
				blocked = true
			}
			info, err := os.Stat(expected)
			if statErr == nil && err == nil && os.SameFile(candidate, info) {
				blocked = true
			}
		}
	}
	if blocked {
		return refusal("agent_assistant_workspace", i18n.T(i18n.From(ctx), "rpc-errors.agent_assistant_workspace"), nil)
	}
	return nil
}

func (n *Node) listSelectedFolder(path string) error {
	real, err := n.fileService().WorkspacePath(path)
	if err != nil {
		return err
	}
	return folderaccess.List(real)
}

// folderReadable refuses a folder the computer holds back. The caller's own
// operation reports ordinary errors such as a missing directory.
func (n *Node) folderReadable(ctx context.Context, cwd string) error {
	cwd = proto.ExpandHome(strings.TrimSpace(cwd), n.home)
	if !filepath.IsAbs(cwd) {
		return nil
	}
	held, err := n.folders.Held(ctx, cwd)
	if !held {
		if errors.Is(err, files.ErrICloud) || errors.Is(err, files.ErrOffLimits) {
			return err
		}
		return ctx.Err()
	}
	program := "persona-node"
	if n.exe != "" {
		program = filepath.Base(n.exe)
	}
	return refusal("folder_unreadable", i18n.T(i18n.From(ctx), "rpc-errors.folder_unreadable", i18n.Args{"path": cwd, "program": program}), nil)
}

// agentRulesFile supplies the owner's standing rules for Agents started on this computer.
const agentRulesFile = "agent-rules.md"

// agentStartRules puts the node's rules in the first message, hidden from transcript presentation.
func (n *Node) agentStartRules(prompt string) string {
	if n.dir == "" {
		return prompt
	}
	raw, err := os.ReadFile(filepath.Join(n.dir, agentRulesFile))
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("agent rules: %v", err)
		}
		return prompt
	}
	return prompts.WithConversationRole(prompt, strings.TrimSpace(string(raw)))
}

// An empty start defers the role until a real message arrives.
func (n *Node) awaitAgentInput(session *proto.Session) {
	if !n.state.Update(session.SessionID, func(st *sessions.Record) bool {
		if st.AwaitingFirstMessage {
			return false
		}
		st.AwaitingFirstMessage = true
		return true
	}) {
		n.state.Put(session.SessionID, sessions.Record{Launcher: session.Launcher, Cwd: session.Cwd, StartedAt: time.Now().UTC(), AwaitingFirstMessage: true})
	}
}

// claimFirstAgentInput lets only one pending send carry the role at a time.
func (n *Node) claimFirstAgentInput(ctx context.Context, id, text string, images int) (func(bool), error) {
	if images == 0 && (strings.TrimSpace(text) == "" || harness.CommandOnly(text, images)) {
		return nil, nil
	}
	if st, _ := n.state.Get(id); !st.AwaitingFirstMessage || n.isAssistantSession(id) {
		return nil, nil
	}
	leave, err := n.firstAgentSends.enter(ctx, id)
	if err != nil {
		return nil, err
	}
	if st, _ := n.state.Get(id); !st.AwaitingFirstMessage {
		leave()
		return nil, nil
	}
	return func(accepted bool) {
		defer leave()
		if accepted {
			n.state.Update(id, func(st *sessions.Record) bool {
				st.AwaitingFirstMessage = false
				return true
			})
		}
	}, nil
}
