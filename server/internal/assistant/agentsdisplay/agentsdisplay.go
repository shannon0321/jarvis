// Package agentsdisplay stores the paired hub's preference for naming Agents after their herdr tabs.
package agentsdisplay

import (
	"context"
	"errors"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bodyjson"
)

const UseHerdrTabNameKey = "agents.use_herdr_tab_name"

// Store holds the display preference.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, value any) error
}

var (
	errNoStore = errors.New("Agents display settings need a database")
	// ErrInvalid means the request omitted the required preference.
	ErrInvalid = errors.New("send use_herdr_tab_name as true or false")
)

// Domain reads and changes the preference in the manager's store.
type Domain struct {
	store func() any
}

// New takes the manager's store as it is now (nil, or one without settings: no store).
func New(store func() any) *Domain { return &Domain{store: store} }

func (d *Domain) settings() (Store, error) {
	st, ok := d.store().(Store)
	if !ok || st == nil {
		return nil, errNoStore
	}
	return st, nil
}

// Read returns the saved preference, which defaults to false.
func (d *Domain) Read(ctx context.Context) (assistantwire.AgentsDisplay, error) {
	var out assistantwire.AgentsDisplay
	st, err := d.settings()
	if err != nil {
		return out, err
	}
	_, err = st.Setting(ctx, UseHerdrTabNameKey, &out.UseHerdrTabName)
	return out, err
}

// Put saves the preference and returns the current value.
func (d *Domain) Put(ctx context.Context, in assistantwire.AgentsDisplayPut) (assistantwire.AgentsDisplay, error) {
	if in.UseHerdrTabName == nil {
		return assistantwire.AgentsDisplay{}, ErrInvalid
	}
	st, err := d.settings()
	if err != nil {
		return assistantwire.AgentsDisplay{}, err
	}
	if err := st.PutSetting(ctx, UseHerdrTabNameKey, *in.UseHerdrTabName); err != nil {
		return assistantwire.AgentsDisplay{}, err
	}
	return d.Read(ctx)
}

// Register serves the routes: anyone signed in reads, a request full says may change everything writes.
func (d *Domain) Register(handle func(string, http.HandlerFunc), full func(*http.Request) bool) {
	handle("GET /api/v1/agents/display-settings", func(w http.ResponseWriter, r *http.Request) {
		out, err := d.Read(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, out)
	})
	handle("PUT /api/v1/agents/display-settings", func(w http.ResponseWriter, r *http.Request) {
		if !full(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("only full access may change Agents display settings"))
			return
		}
		var in assistantwire.AgentsDisplayPut
		if err := bodyjson.Decode(w, r, &in, 1<<16); err != nil {
			apierr.WriteBodyError(w, err, ErrInvalid)
			return
		}
		out, err := d.Put(r.Context(), in)
		switch {
		case errors.Is(err, ErrInvalid):
			apierr.Write(w, http.StatusBadRequest, err)
		case err != nil:
			apierr.Write(w, http.StatusServiceUnavailable, err)
		default:
			apierr.WriteJSON(w, out)
		}
	})
}
