package assistant

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/toolreg"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Persona declares up front what the conversation's kind lists (assistant/sessioncap) and leaves the rest behind
// persona_call, unless assistant.load_all_tools is on; a guest declares its whole grant. Antigravity takes
// declarations in rank order within its byte budget. Setting changes wake the MCP tool watch.
func (s *Service) withToolLoading(ctx context.Context, tools []proto.Tool, role sessioncap.Role, kind sessioncap.Kind) []proto.Tool {
	settings := s.settings(ctx)
	all := kind == sessioncap.KindGuest || settings.LoadAllTools != nil && *settings.LoadAllTools
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name
	}
	return toolreg.MarkLoading(newToolRegistry(nil, nil, nil, nil), tools, toolreg.Loading{
		Ranks: sessioncap.CoreRanks(role, kind, names),
		All:   all,
		// The work guide is the assistant's: a scheduled run's patrol tools never wait for it.
		WorkGuide: !all && settings.workGuideOn() && (kind == sessioncap.KindMain || kind == sessioncap.KindAssistant),
	})
}

// loadAllTools: every Persona tool loads up front (assistant.load_all_tools, off by default).
func (s *Service) loadAllTools(ctx context.Context) bool {
	v := s.settings(ctx).LoadAllTools
	return v != nil && *v
}

func (s *Service) setLoadAllTools(ctx context.Context, v json.RawMessage) (*ownChange, error) {
	change, err := s.setBoolSetting(ctx, v, s.loadAllTools, "assistant.load_all_tools is unchanged", func(l i18n.Lang, before, after string) string {
		return i18n.T(l, "assistant-settings_tool.change_load_all_tools", i18n.Args{"before": before, "after": after})
	}, func(v *Settings) **bool { return &v.LoadAllTools }, prompts.RenderLoadAllToolsSaved())
	if err != nil || change.apply == nil {
		return change, err
	}
	apply := change.apply
	change.apply = func(ctx context.Context) (string, error) {
		out, err := apply(ctx)
		if err == nil {
			// Saved first, so every watch this wakes lists its tools with the new setting.
			s.mcpChanges.notify()
		}
		return out, err
	}
	return change, nil
}
