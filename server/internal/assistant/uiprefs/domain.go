// Package uiprefs keeps the owner's interface choices that every app follows: Overview's arrangement (GET / PUT
// /api/v1/navigation) and the browser preferences (GET / PUT /api/v1/ui/prefs: theme, terminal, layout, diff, list views,
// model favourites). Both are keys of the manager's settings table, and every change is told to every app at once.
//
// The preferences are one document with a revision. A change is made on the revision it was read at, so two apps
// changing at once never lose one another's change: the later one is refused (409 ui_prefs_stale), reads the document
// again and makes its change on it. persona_settings changes one leaf ("ui." + its path) through the same checks.
package uiprefs

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	wire "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bodyjson"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

const (
	prefsKey  = "ui.prefs"
	prefsBody = 64 << 10
)

// Store is the manager's settings table.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, value any) error
}

type Dependencies struct {
	// Store is the settings table; nil when there is no database (nothing is kept then).
	Store func() Store
	// Event tells every app.
	Event func(ctx context.Context, ev map[string]any)
	// Handle adds one of the routes the hub relays; New adds this package's with it.
	Handle func(pattern string, fn http.HandlerFunc)
	// Full says whether the request came from a device that may do everything.
	Full func(r *http.Request) bool
	Now  func() time.Time
}

type Domain struct {
	deps Dependencies
	// mu: one change of the preferences at a time, each read and written whole; navMu the same for Overview.
	mu, navMu sync.Mutex
}

var (
	errNoStore = errors.New("the preferences need a database")
	errStale   = errors.New("the preferences changed since they were read: read them again and make the change on them")
)

func New(deps Dependencies) *Domain {
	if deps.Store == nil {
		deps.Store = func() Store { return nil }
	}
	if deps.Event == nil {
		deps.Event = func(context.Context, map[string]any) {}
	}
	if deps.Full == nil {
		deps.Full = func(*http.Request) bool { return true }
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	d := &Domain{deps: deps}
	if deps.Handle != nil {
		deps.Handle("GET /api/v1/navigation", d.getNavigation)
		deps.Handle("PUT /api/v1/navigation", d.putNavigation)
		deps.Handle("GET /api/v1/ui/prefs", d.getPrefs)
		deps.Handle("PUT /api/v1/ui/prefs", d.putPrefs)
	}
	return d
}

// Prefs is the stored document: revision 0 and nothing set until one is saved, or without a database.
func (d *Domain) Prefs(ctx context.Context) (wire.UIPrefsDoc, error) {
	var doc wire.UIPrefsDoc
	if st := d.deps.Store(); st != nil {
		if _, err := st.Setting(ctx, prefsKey, &doc); err != nil {
			return wire.UIPrefsDoc{}, err
		}
	}
	doc.Prefs = normalize(doc.Prefs)
	return doc, nil
}

// update saves change(the stored prefs) at the next revision and tells every app. revision is the one the change was
// made on (errStale when it is not the stored one); -1 makes it on whatever is stored. A change that changes nothing
// keeps the revision and tells no one.
func (d *Domain) update(ctx context.Context, revision int64, change func(wire.UIPrefs) wire.UIPrefs) (wire.UIPrefsDoc, error) {
	st := d.deps.Store()
	if st == nil {
		return wire.UIPrefsDoc{}, errNoStore
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	doc, err := d.Prefs(ctx)
	if err != nil {
		return wire.UIPrefsDoc{}, err
	}
	if revision >= 0 && revision != doc.Revision {
		return doc, errStale
	}
	next := normalize(change(clone(doc.Prefs)))
	if err := check(next); err != nil {
		return doc, invalid{err}
	}
	if same(next, doc.Prefs) {
		return doc, nil
	}
	at := d.deps.Now().UTC()
	doc = wire.UIPrefsDoc{Revision: doc.Revision + 1, Prefs: next, UpdatedAt: &at}
	if err := st.PutSetting(ctx, prefsKey, doc); err != nil {
		return wire.UIPrefsDoc{}, err
	}
	d.deps.Event(ctx, map[string]any{"type": wire.UIPrefsEvent, "revision": doc.Revision, "prefs": doc.Prefs})
	return doc, nil
}

// invalid is a document that is not of its shape: the route answers it with 400.
type invalid struct{ error }

func (e invalid) Unwrap() error { return e.error }

func (d *Domain) getPrefs(w http.ResponseWriter, r *http.Request) {
	doc, err := d.Prefs(r.Context())
	if err != nil {
		apierr.Write(w, http.StatusServiceUnavailable, err)
		return
	}
	apierr.WriteJSON(w, doc)
}

func (d *Domain) putPrefs(w http.ResponseWriter, r *http.Request) {
	if !d.deps.Full(r) {
		apierr.Write(w, http.StatusForbidden, errors.New("only a device with full access may change the preferences"))
		return
	}
	var body wire.UIPrefsPut
	if err := bodyjson.Decode(w, r, &body, prefsBody); err != nil || body.Prefs == nil {
		if err == nil {
			err = errors.New("prefs is required")
		}
		apierr.WriteBodyError(w, err, err)
		return
	}
	doc, err := d.update(r.Context(), body.Revision, func(previous wire.UIPrefs) wire.UIPrefs {
		next := *body.Prefs
		keepFavoriteSpeeds(previous.ModelFavorites, next.ModelFavorites)
		return next
	})
	var bad invalid
	switch {
	case errors.Is(err, errStale):
		apierr.WriteCode(w, http.StatusConflict, wire.UIPrefsStale, err)
	case errors.As(err, &bad):
		apierr.WriteCode(w, http.StatusBadRequest, wire.UIPrefsInvalid, err)
	case err != nil:
		apierr.Write(w, http.StatusServiceUnavailable, err)
	default:
		apierr.WriteJSON(w, doc)
	}
}

// Setting is one leaf as persona_settings offers it ("ui." + its path): its value is the leaf's or null (not set: each
// app's default), and a change is the route's, at the next revision, told to every app.
type Setting struct {
	Key, About, Value, Applies string
	Schema                     json.RawMessage
	Title                      func(i18n.Lang) string
	Decode                     func(json.RawMessage) (any, error)
	Get                        func(context.Context) (any, error)
	Write                      func(context.Context, any) error
}

func (d *Domain) Settings() []Setting {
	var out []Setting
	for _, l := range leaves() {
		text := prompts.UIPrefsKey{Path: l.path, Enum: l.enum, Min: l.min, Max: l.max, Bool: l.kind == kindBool, Int: l.kind == kindInt}
		slug := strings.ReplaceAll(l.path, ".", "_")
		out = append(out, Setting{Key: "ui." + l.path, About: prompts.UIPrefsAbout(text), Value: prompts.UIPrefsValue(text),
			Applies: prompts.UIPrefsApplies(), Schema: l.schema(), Decode: l.decode,
			Title: func(lang i18n.Lang) string { return i18n.T(lang, "assistant-uiprefs.title_"+slug) },
			Get: func(ctx context.Context) (any, error) {
				doc, err := d.Prefs(ctx)
				return l.get(doc.Prefs), err
			},
			Write: func(ctx context.Context, v any) error {
				_, err := d.update(ctx, -1, func(p wire.UIPrefs) wire.UIPrefs { return l.set(p, v) })
				return err
			}})
	}
	return out
}
