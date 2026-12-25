package conversationlog

import (
	"context"
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type TurnTelemetryRequest struct {
	Session   string `json:"session_id"`
	Telemetry int    `json:"turn_telemetry"`
	Strict    bool   `json:"strict_read"`
	Before    int    `json:"before_seq"`
	Through   int    `json:"through_seq"`
}

type TurnTelemetryPage struct {
	RelayPage
	Partial   *bool `json:"partial,omitempty"`
	MoreAfter *bool `json:"more_after,omitempty"`
}

// ReadTurnTelemetryPage selects complete pages from requests that opted into measurements.
func ReadTurnTelemetryPage(params, out json.RawMessage) (TurnTelemetryRequest, TurnTelemetryPage, bool) {
	var request TurnTelemetryRequest
	var page TurnTelemetryPage
	if json.Unmarshal(params, &request) != nil || request.Telemetry != 1 || request.Strict || request.Session == "" {
		return request, page, false
	}
	ok := json.Unmarshal(out, &page) == nil && len(page.Items) != 0 && (page.Partial == nil || !*page.Partial)
	return request, page, ok
}

// AttachTurnTelemetry backfills projections on a typed history page. A saved measurement
// already on the input can describe a wider source span than this page.
func AttachTurnTelemetry(items []proto.Item, records []TurnTelemetryRecord) {
	if len(records) == 0 {
		return
	}
	byInput := make(map[string]proto.TurnTelemetry, len(records))
	for _, r := range records {
		byInput[r.InputID] = r.Telemetry
	}
	for i := range items {
		if measurement, ok := byInput[items[i].ID]; ok && items[i].TurnTelemetry == nil {
			items[i].TurnTelemetry = &measurement
		}
	}
}

type TurnTelemetryStore interface {
	PutTurnTelemetry(context.Context, string, string, string, []TurnTelemetryRecord) error
	TurnTelemetry(context.Context, string, string, string, int, int) ([]TurnTelemetryRecord, error)
}

// Measure combines observed and saved measurements before the response is encoded.
func (page *TurnTelemetryPage) Measure(ctx context.Context, machine string, request TurnTelemetryRequest, row *proto.Session, store TurnTelemetryStore, logf func(string, ...any)) bool {
	latest := request.Before == 0 && request.Through == 0 && (page.MoreAfter == nil || !*page.MoreAfter)
	last := page.Items[len(page.Items)-1]
	closed := latest && row != nil && (row.Status == proto.StatusIdle || row.Status == proto.StatusDone) &&
		!last.TS.IsZero() && !row.UpdatedAt.Before(last.TS) && (row.Facets == nil || row.Facets.Turn == nil || !row.Facets.Turn.Open)
	records := ProjectTurnTelemetry(page.Values(), closed)
	byInput := make(map[string]proto.TurnTelemetry, len(records))
	for _, r := range records {
		byInput[r.InputID] = r.Telemetry
	}
	if store != nil && page.History != "" {
		if len(records) > 0 {
			if err := store.PutTurnTelemetry(ctx, machine, request.Session, page.History, records); err != nil {
				logf("[%s] store turn telemetry: %v", machine, err)
			}
		}
		saved, err := store.TurnTelemetry(ctx, machine, request.Session, page.History, page.Items[0].Seq, last.Seq)
		if err != nil {
			logf("[%s] read turn telemetry: %v", machine, err)
		}
		for _, r := range saved {
			byInput[r.InputID] = r.Telemetry
		}
	}
	changed := false
	for i := range page.Items {
		if value, ok := byInput[page.Items[i].ID]; ok {
			page.Items[i].TurnTelemetry = &value
			changed = true
		}
	}
	return changed
}
