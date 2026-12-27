package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/assistant/conversation"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const defaultMainCompactWindow = assistantwire.DefaultMainCompactWindow

func validMainCompactWindow(w int) bool { return conversation.ValidMainWindow(w) }

func mainCompactWindowOf(v Settings) int { return conversation.MainWindow(v.MainCompactWindow) }

func (s *Service) mainContextSettingsDetails(ctx context.Context) any {
	cfg := s.settings(ctx)
	row, _ := s.session(ctx, cfg.mainRouteMachine(), cfg.Main)
	binding := contextpolicy.Binding(row)
	var policy proto.ContextPolicy
	var capability *proto.ModelContextCapability
	if binding != nil {
		policy, capability = binding.Policy, binding.Capability
	}
	return struct {
		LegacyWindow int                  `json:"main_compact_window"`
		Context      contextpolicy.Report `json:"context"`
	}{mainCompactWindowOf(cfg), contextpolicy.Describe("main", policy, binding, contextpolicy.Native(row), capability)}
}

// putMainCompactWindow puts the window in effect into p, a start or message for the main conversation (its is_main);
// another conversation's carries none.
func putMainCompactWindow(cfg Settings, p map[string]any) {
	if main, _ := p["is_main"].(bool); main {
		p["main_compact_window"] = mainCompactWindowOf(cfg)
	} else {
		delete(p, "main_compact_window")
	}
}

func (s *Service) setMainCompactWindow(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	w, err := conversation.ParseMainWindow(v)
	if err != nil {
		return nil, err
	}
	before := mainCompactWindowOf(s.settings(ctx))
	if w == before {
		return &ownChange{summary: "assistant.main_compact_window is unchanged"}, nil
	}
	if s.store() == nil {
		return nil, errors.New("no database on this hub")
	}
	label := func(l i18n.Lang, w int) string {
		if w == 0 {
			return i18n.T(l, "assistant-settings_tool.main_compact_window_launcher")
		}
		return i18n.T(l, "assistant-settings_tool.main_compact_window_tokens", i18n.Args{"tokens": w})
	}
	return &ownChange{cardText: func(l i18n.Lang) string {
		return i18n.T(l, "assistant-settings_tool.change_main_compact_window", i18n.Args{"before": label(l, before), "after": label(l, w)})
	},
		apply: func(ctx context.Context) (string, error) {
			if _, err := s.updateSettings(ctx, func(v *Settings) error { v.MainCompactWindow = &w; return nil }); err != nil {
				return "", err
			}
			s.settingsChanged(ctx)
			return fmt.Sprintf("assistant.main_compact_window is %d from the main conversation's next message while it is idle.", w), nil
		}}, nil
}
