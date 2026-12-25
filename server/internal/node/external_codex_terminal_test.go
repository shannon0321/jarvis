package node

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
)

// A Codex started with no first message (codex_waiting.go, #4961) against a fake herdr: the start answers with a
// waiting row once Codex's input box is up, the first message from the app goes in as one paste and the row becomes
// the thread it began, and a thread is attached only by what the pane's own Codex says (its process, herdr, the
// message sent, the message on its screen alone), never by directory.

// Screens of Codex 0.153.4 in a fresh herdr tab (2026-11-12), the directory replaced.
const (
	cxUpdateOffer = "\n  ✨ Update available! 0.153.4 -> 0.167.1\n\n  Release notes: https://github.com/openai/codex/releases/latest\n\n" +
		"› 1. Update now (runs `sh -c 'curl -fsSL https://chatgpt.com/codex/install.sh | CODEX_NON_INTERACTIVE=1 sh'`)\n" +
		"  2. Skip\n  3. Skip until next version\n\n  Press enter to continue\n"
	cxTrust0153 = "  Welcome to Codex, OpenAI's command-line coding agent\n\n> You are in /tmp/proj\n\n" +
		"  Do you trust the contents of this directory? Working with untrusted contents comes with higher risk of prompt injection. Trusting the directory allows\n" +
		"  project-local config, hooks, and exec policies to load.\n\n› 1. Yes, continue\n  2. No, quit\n\n  Press enter to continue\n"
	cxLoading = "╭──────────────────────────────────────╮\n│ >_ OpenAI Codex (v0.153.4)           │\n│                                      │\n" +
		"│ model:     loading   /model to change │\n│ directory: /tmp/proj                 │\n╰──────────────────────────────────────╯\n\n\n" +
		"› Ask Codex to do anything\n\n  ? for shortcuts\n"
	cxMCP = "│ model:     gpt-6 xhigh   /model to change │\n│ directory: /tmp/proj                     │\n" +
		"╰──────────────────────────────────────────╯\n\n• Starting MCP servers (1/3): codex_apps (0s • esc to interrupt)\n\n" +
		"› Ask Codex to do anything\n\n  gpt-6 xhigh · /tmp/proj\n"
	cxReady = "│ model:     gpt-6 xhigh   /model to change │\n│ directory: /tmp/proj                     │\n" +
		"╰──────────────────────────────────────────╯\n\n› Ask Codex to do anything\n\n  gpt-6 xhigh · /tmp/proj\n"
)

func withCodexWaits(t *testing.T) {
	t.Helper()
	oldStartPoll, oldPause := codexStartPoll, codexDialogPause
	codexStartPoll, codexDialogPause = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		codexStartPoll, codexDialogPause = oldStartPoll, oldPause
	})
}

func TestCodexStartScreens(t *testing.T) {
	if keys := codexSkipUpdateKeys(cxUpdateOffer); !slices.Equal(keys, []string{"escape"}) {
		t.Errorf("update offer keys %v", keys)
	}
	if codexSkipUpdateKeys(cxTrust0153) != nil || codexSkipUpdateKeys(cxReady) != nil {
		t.Error("skip keys for a screen without the offer")
	}
	if keys := codexTrustKeys(cxTrust0153); !slices.Equal(keys, []string{"enter"}) {
		t.Errorf("trust keys %v", keys)
	}
	if !codexLoadingRE.MatchString(cxLoading) || codexLoadingRE.MatchString(cxReady) || codexLoadingRE.MatchString(cxMCP) {
		t.Error("loading")
	}
	if !codexBusyStarting(cxMCP) || codexBusyStarting(cxReady) {
		t.Error("MCP servers starting")
	}
}

func codexWaitID() string { return codexWaitPrefix[:8] + identity.NewUUID()[8:] }

// codexBusyStarting: Codex starts its MCP servers after the model ("• Starting MCP servers (1/3): …"), and herdr
// shows the pane working meanwhile.
func codexBusyStarting(text string) bool { return strings.Contains(text, "Starting MCP servers") }
