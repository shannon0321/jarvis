package external

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
)

type InitializationWire interface {
	Caller
	AcknowledgeInitialization() error
}

// Initialize confirms the expected home before acknowledging the connection.
// Older servers can leave the home unspecified.
func Initialize(ctx context.Context, wire InitializationWire, version, userHome, expectedHome string) (bool, error) {
	var init struct {
		CodexHome string `json:"codexHome"`
	}
	params := struct {
		Capabilities map[string]bool   `json:"capabilities"`
		ClientInfo   map[string]string `json:"clientInfo"`
	}{
		Capabilities: map[string]bool{"experimentalApi": true},
		ClientInfo:   map[string]string{"name": "persona", "title": "Persona", "version": version},
	}
	if err := wire.Call(ctx, "initialize", params, &init); err != nil {
		return false, err
	}
	if init.CodexHome != "" && codex.CanonicalHome(init.CodexHome, userHome) != expectedHome {
		return false, errors.New("app-server reported a different Codex home")
	}
	if err := wire.AcknowledgeInitialization(); err != nil {
		return false, err
	}
	return init.CodexHome != "", nil
}

type LoadedReader interface {
	LoadedThreads(context.Context) ([]string, error)
}

// CheckLoaded verifies a writer still has the requested thread before Attach.
func (t Turns) CheckLoaded(ctx context.Context, source LoadedReader, thread string) error {
	ids, err := source.LoadedThreads(ctx)
	if err != nil || !slices.Contains(ids, thread) {
		return t.delivery.Refuse("codex_read_only", "会话已不在原 app-server 中运行，未恢复或新建会话", nil)
	}
	return nil
}

type Attachment struct {
	Thread                     appserver.Thread
	Model, Effort, ServiceTier string
}

// Attach joins an already observed thread without overriding runtime configuration.
func (t Turns) Attach(ctx context.Context, thread string) (Attachment, error) {
	var reply struct {
		Thread      appserver.Thread `json:"thread"`
		Model       string           `json:"model"`
		Effort      string           `json:"reasoningEffort"`
		ServiceTier json.RawMessage  `json:"serviceTier"`
	}
	params := struct {
		ExcludeTurns bool   `json:"excludeTurns"`
		ThreadID     string `json:"threadId"`
	}{ExcludeTurns: true, ThreadID: thread}
	if err := t.wire.Call(ctx, "thread/resume", params, &reply); err != nil {
		return Attachment{}, err
	}
	if reply.Thread.ID != thread {
		return Attachment{}, errors.New("app-server 接入返回了不同的会话")
	}
	return Attachment{Thread: reply.Thread, Model: cmp.Or(reply.Model, reply.Thread.Model),
		Effort: cmp.Or(reply.Effort, reply.Thread.Effort), ServiceTier: codex.ServiceTier(reply.ServiceTier)}, nil
}

// CanContinueDesktop checks the native properties of a resumed thread.
func (a Attachment) CanContinueDesktop() bool {
	return !a.Thread.Ephemeral && !a.Thread.IsSubagent() && a.Thread.Cwd != ""
}

func (a Attachment) RunningTurn(current, ended string) string {
	for _, turn := range a.Thread.Turns {
		if turn.Status == "inProgress" && turn.ID != ended {
			current = turn.ID
		}
	}
	return current
}
