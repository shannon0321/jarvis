package inboxview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// The main conversation's tools for the owner's Inbox (assistantwire.InboxTools): it lists the items to deal with,
// opens one, and marks how it dealt with it. Results are compact JSON for a model; an item's text is the sender's.

// toolItem is an item as inbox_list gives it.
type toolItem struct {
	ID              string `json:"item_id"`
	State           string `json:"state"`
	Source          string `json:"source"`
	Conversation    string `json:"conversation,omitempty"`
	Sender          string `json:"sender,omitempty"`
	AddressedTo     string `json:"addressed_to,omitempty"`
	Title           string `json:"title"`
	Preview         string `json:"preview,omitempty"`
	TriageNote      string `json:"triage_note,omitempty"`
	LinkedA2ATaskID string `json:"linked_a2a_task_id,omitempty"`
	LinkedTodoID    string `json:"linked_todo_id,omitempty"`
	UpdatedAt       string `json:"updated_at"`
}

func compact(i Item) toolItem {
	preview := i.Preview
	if utf8.RuneCountInString(preview) > 160 {
		preview = string([]rune(preview)[:159]) + "…"
	}
	if preview == i.Title {
		preview = ""
	}
	return toolItem{ID: i.ID, State: i.State, Source: i.Source, Conversation: i.Conversation, Sender: i.Sender,
		AddressedTo: i.AddressedTo, Title: i.Title, Preview: preview, TriageNote: i.TriageNote,
		LinkedA2ATaskID: i.LinkedA2ATaskID, LinkedTodoID: i.LinkedTodoID, UpdatedAt: i.UpdatedAt.UTC().Format("2006-01-02T15:04Z")}
}

func strict(raw json.RawMessage, out any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// Tool runs one of the Inbox tools for the main conversation.
func (d *Domain) Tool(ctx context.Context, name string, args json.RawMessage) (proto.ToolResult, error) {
	out, err := d.tool(ctx, name, args)
	if err != nil {
		return proto.TextResult(i18n.English(err), true), nil
	}
	raw, err := json.Marshal(out)
	return proto.TextResult(string(raw), false), err
}

func (d *Domain) tool(ctx context.Context, name string, args json.RawMessage) (any, error) {
	switch name {
	case "inbox_list":
		var in struct {
			State       string `json:"state"`
			Source      string `json:"source"`
			AddressedTo string `json:"addressed_to"`
			Limit       int    `json:"limit"`
		}
		if err := strict(args, &in); err != nil {
			return nil, err
		}
		q := Query{State: cmpOr(in.State, StateOpen), Source: in.Source, AddressedTo: in.AddressedTo, Limit: min(max(in.Limit, 0), 50)}
		if q.Limit == 0 {
			q.Limit = 20
		}
		if q.State != StateOpen && q.State != StateHandled && q.State != StateArchived && q.State != StateAll {
			return nil, errors.New("state must be open, handled, archived or all")
		}
		page, err := d.List(ctx, q)
		if err != nil {
			return nil, err
		}
		items := make([]toolItem, 0, len(page.Items))
		for _, it := range page.Items {
			items = append(items, compact(it))
		}
		return map[string]any{"items": items, "counts": page.Counts, "more": page.NextBefore != ""}, nil
	case "inbox_get":
		var in struct {
			ItemID string `json:"item_id"`
		}
		if err := strict(args, &in); err != nil {
			return nil, err
		}
		v, ok := d.Get(ctx, in.ItemID)
		if !ok {
			return nil, errors.New("no inbox item " + in.ItemID + ": list them with inbox_list")
		}
		return v, nil
	case "inbox_mark":
		var in struct {
			ItemID  string   `json:"item_id"`
			ItemIDs []string `json:"item_ids"`
			Mark
		}
		if err := strict(args, &in); err != nil {
			return nil, err
		}
		if in.ItemIDs != nil || in.ItemID == "" {
			return d.markMany(ctx, append([]string{in.ItemID}, in.ItemIDs...), in.Mark)
		}
		v, err := d.Mark(ctx, in.ItemID, in.Mark, "assistant")
		if errors.Is(err, errNoItem) {
			return nil, errors.New("no inbox item " + in.ItemID + ": list them with inbox_list")
		}
		if err != nil {
			return nil, err
		}
		return compact(v.Item), nil
	}
	return nil, fmt.Errorf("unknown inbox tool %s", name)
}

// maxMarkBatch is the most items one inbox_mark call marks.
const maxMarkBatch = 50

// markFailure is an item a batch inbox_mark could not mark, and why.
type markFailure struct {
	ID     string `json:"item_id"`
	Reason string `json:"reason"`
}

// markMany is inbox_mark with item_ids: the same mark on each distinct id given ("" ones left out), answered with how
// many were marked and, only when some were not, which and why; never the items themselves.
func (d *Domain) markMany(ctx context.Context, given []string, m Mark) (any, error) {
	var ids []string
	seen := map[string]bool{"": true}
	for _, id := range given {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	switch {
	case len(ids) == 0:
		return nil, errors.New("give item_id or item_ids: the items to mark")
	case len(ids) > maxMarkBatch:
		return nil, fmt.Errorf("%d items in one call; mark at most %d at a time", len(ids), maxMarkBatch)
	}
	out := struct {
		Updated int           `json:"updated_count"`
		Failed  []markFailure `json:"failed,omitempty"`
	}{}
	for _, id := range ids {
		_, err := d.Mark(ctx, id, m, "assistant")
		switch {
		case err == nil:
			out.Updated++
		case errors.Is(err, errInvalidMark): // the same for every item, and checked before any write
			return nil, err
		case errors.Is(err, errNoItem):
			out.Failed = append(out.Failed, markFailure{id, "no such item"})
		default:
			out.Failed = append(out.Failed, markFailure{id, textfmt.Clip(textfmt.OneLine(err.Error()), 120)})
		}
	}
	return out, nil
}
