// Package reactions publishes active message reactions and owns private conversation changes.
// Shared writes go through rooms so only its authenticated members can supply an actor.
package reactions

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Store interface {
	SetConversationReaction(context.Context, string, string, string, bool) (bool, error)
	ActiveReactions(context.Context) ([]managerstore.Reaction, error)
}

type Domain struct {
	store   func() Store
	changed func()
}

func New(store func() Store, changed func()) *Domain { return &Domain{store, changed} }

func (d *Domain) Register(handle func(string, http.HandlerFunc), owner func(http.HandlerFunc) http.HandlerFunc) {
	handle(assistantwire.ConversationReactionRoute, owner(d.put))
}

func (d *Domain) put(w http.ResponseWriter, r *http.Request) {
	var in assistantwire.ReactionPut
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in)
	mid, sid, _ := strings.Cut(in.Chat, "/")
	if err != nil || !in.Valid() || mid == "" || sid == "" || in.TargetID == "" || strings.Contains(in.Chat, "\n") || len(in.Chat)+1+len(in.TargetID) > 512 {
		apierr.Write(w, http.StatusBadRequest, i18n.Err("http-status.bad_request"))
		return
	}
	st := d.store()
	if st == nil {
		apierr.Write(w, http.StatusServiceUnavailable, i18n.Err("http-status.unavailable"))
		return
	}
	changed, err := st.SetConversationReaction(r.Context(), in.Chat, in.TargetID, in.Emoji, in.Action == "add")
	if err != nil {
		apierr.Write(w, http.StatusInternalServerError, i18n.Err("http-status.internal"))
		return
	}
	if changed {
		d.changed()
	}
	apierr.WriteJSON(w, struct{}{})
}

func (d *Domain) Rows(ctx context.Context) ([]proto.Row, time.Time, error) {
	st := d.store()
	if st == nil {
		return nil, time.Time{}, nil
	}
	all, err := st.ActiveReactions(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	var rows []proto.Row
	for len(all) > 0 {
		first := all[0]
		var row assistantwire.ReactionRow
		for len(all) > 0 && all[0].Chat == first.Chat && all[0].Target == first.Target {
			a := all[0]
			n := len(row.Reactions)
			if n == 0 || row.Reactions[n-1].Emoji != a.Emoji {
				row.Reactions = append(row.Reactions, assistantwire.ReactionGroup{Emoji: a.Emoji})
			}
			group := &row.Reactions[len(row.Reactions)-1]
			group.Actors = append(group.Actors, a.Actor)
			all = all[1:]
		}
		raw, _ := json.Marshal(row)
		rows = append(rows, proto.Row{ID: first.Chat + "\n" + first.Target, Row: raw})
	}
	return rows, time.Time{}, nil
}
