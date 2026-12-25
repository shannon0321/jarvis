package devices

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// annotateTurnTelemetry enriches the existing history response, preserving fields
// carried by runtimes newer than this Manager.
func (m *Machine) annotateTurnTelemetry(ctx context.Context, method string, params, out json.RawMessage) json.RawMessage {
	if method != "session.items" {
		return out
	}
	request, page, ok := conversationlog.ReadTurnTelemetryPage(params, out)
	if !ok {
		return out
	}
	row, found := m.session(request.Session)
	var current *proto.Session
	if found {
		current = &row
	}
	store, _ := m.d.opts.Store.(conversationlog.TurnTelemetryStore)
	if !page.Measure(ctx, m.cfg.ID, request, current, store, m.d.logf) {
		return out
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		return out
	}
	return encoded
}
