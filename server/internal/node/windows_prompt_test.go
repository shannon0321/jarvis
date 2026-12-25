package node

import (
	"context"
	"errors"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestWindowsHerdrPromptDoesNotSubmitIntoADialog(t *testing.T) {
	for _, afterPaste := range []bool{false, true} {
		t.Run(map[bool]string{false: "already blocked", true: "blocked after paste"}[afterPaste], func(t *testing.T) {
			n, f, home := herdrNode(t)
			status := proto.StatusBlocked
			if afterPaste {
				status = proto.StatusIdle
			}
			f.reply("agent.get", map[string]any{"agent": agentOf("claude", startThread, status, "w1:p2", "w1:t2", "w1", home, "")})
			f.after(func(c herdrCall) {
				if c.Method == "pane.send_text" {
					f.reply("agent.get", map[string]any{"agent": agentOf("claude", startThread, proto.StatusBlocked, "w1:p2", "w1:t2", "w1", home, "")})
				}
			})
			err := n.hosts.Get(host.Herdr).(*herdrHost).prompt(context.Background(), host.ParsePane("w1:p2"), "title\nbody", true)
			if err == nil || len(f.trace("pane.send_keys")) != 0 {
				t.Fatalf("dialog received a submit: %v", err)
			}
			if errors.Is(err, host.ErrAgentBlocked) == afterPaste {
				t.Fatalf("delivery classification lost: %v", err)
			}
		})
	}
}
