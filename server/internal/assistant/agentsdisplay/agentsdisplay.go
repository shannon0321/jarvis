// Package agentsdisplay keeps how the apps list Agents (GET / PUT /api/v1/agents/display-settings, persona_settings
// agents.display): whether botmux's sessions are listed with the others, and whether a session in a herdr tab is named
// after the tab. The default manager keeps the paired hub's choice, like navigation and triage. Display only: it never
// changes the devices' list of a computer or its own botmux switch.
package agentsdisplay

import (
	"context"
	"errors"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bodyjson"
)

// The settings keys the choices are kept under.
const (
	ShowBotmuxKey      = "agents.show_botmux"
	UseHerdrTabNameKey = "agents.use_herdr_tab_name"
)

// Store is what the choices are kept in.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, value any) error
}

// ifUnset is a store that writes a setting only while there is none, in one statement (only_if_unset).
type ifUnset interface {
	PutSettingIfUnset(ctx context.Context, key string, value any) error
}

var (
	errNoStore = errors.New("Agents display settings need a database")
	// ErrInvalid is a change that is not one of the two choices.
	ErrInvalid = errors.New("send one of show_botmux or use_herdr_tab_name, with only_if_unset allowed for show_botmux")
)

// Domain reads and changes the choices in the manager's store.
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

// Read is the choices in force: botmux's sessions are listed until the user says otherwise.
func (d *Domain) Read(ctx context.Context) (assistantwire.AgentsDisplay, error) {
	out := assistantwire.AgentsDisplay{ShowBotmux: true}
	st, err := d.settings()
	if err != nil {
		return out, err
	}
	out.Configured, err = st.Setting(ctx, ShowBotmuxKey, &out.ShowBotmux)
	if err == nil {
		_, err = st.Setting(ctx, UseHerdrTabNameKey, &out.UseHerdrTabName)
	}
	return out, err
}

// Put saves one choice (ErrInvalid for anything else) and answers the choices in force.
func (d *Domain) Put(ctx context.Context, in assistantwire.AgentsDisplayPut) (assistantwire.AgentsDisplay, error) {
	if (in.ShowBotmux == nil) == (in.UseHerdrTabName == nil) || in.OnlyIfUnset && in.ShowBotmux == nil {
		return assistantwire.AgentsDisplay{}, ErrInvalid
	}
	st, err := d.settings()
	if err != nil {
		return assistantwire.AgentsDisplay{}, err
	}
	switch {
	case in.OnlyIfUnset:
		atomic, ok := st.(ifUnset)
		if !ok {
			return assistantwire.AgentsDisplay{}, errors.New("atomic settings migration unavailable")
		}
		err = atomic.PutSettingIfUnset(ctx, ShowBotmuxKey, *in.ShowBotmux)
	case in.ShowBotmux != nil:
		err = st.PutSetting(ctx, ShowBotmuxKey, *in.ShowBotmux)
	default:
		err = st.PutSetting(ctx, UseHerdrTabNameKey, *in.UseHerdrTabName)
	}
	if err != nil {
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
