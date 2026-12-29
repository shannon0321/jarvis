// Package owner keeps what the person the assistant serves says of themselves: their name, their team, both photos and
// the colour the two of them share. GET /api/v1/assistant says them as owner and PUT /api/v1/assistant/owner changes
// them. They are a setting of their own: the `assistant` setting is read all the time and has no room for a photo.
package owner

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"hash/fnv"
	"image/jpeg"
	"net/http"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	wire "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bodyjson"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
)

const (
	settingKey = "assistant.owner"

	// A photo's bounds: a square JPEG of sideLeast to sideMost pixels a side, in at most photoMost bytes.
	sideLeast, sideMost = 64, 512
	photoMost           = 32 << 10
	photoPrefix         = "data:image/jpeg;base64,"

	// bodyMost is far over a photo's bound, so that a photo too large is refused as a photo.
	bodyMost = 1 << 20
)

// hues are the colours a person and their assistant are told apart by.
var hues = [...]string{"red", "orange", "amber", "green", "teal", "blue", "purple", "pink"}

var (
	// ErrBadPhoto refuses what is not a photo as the apps upload one.
	ErrBadPhoto = errors.New("the photo is not a square JPEG of 64 to 512 px in at most 32 KB, as a data URL")
	// ErrBadTeam refuses a team that could not be shown beside a name.
	ErrBadTeam = errors.New("the team has more than 40 characters, or a control or text-direction character")
	errNoStore = errors.New("the owner's name, team and photo need a database")
)

// Store is the manager's settings table.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, value any) error
}

type Dependencies struct {
	// Store is the settings table; nil when there is no database (nothing is saved then).
	Store func() Store
	// Configured is the name manager.json gives the owner (assistant.owner), "" for none: in effect until one is saved.
	Configured func(ctx context.Context) string
	// Event tells every app that what the owner says changed.
	Event func(ctx context.Context, ev map[string]any)
	// Handle adds one of the routes the hub relays; New adds this package's with it.
	Handle func(pattern string, fn http.HandlerFunc)
	// Full says whether the request came from a device that may do everything.
	Full func(r *http.Request) bool
}

type Domain struct {
	deps Dependencies
	mu   sync.Mutex // one change at a time, each read and written whole
}

// saved is the setting. Name and Hue stay "" until a name is saved; the hue a name then gets stays through renames.
type saved struct {
	Name           string `json:"name,omitempty"`
	Team           string `json:"team,omitempty"`
	Photo          string `json:"photo,omitempty"`
	AssistantPhoto string `json:"assistant_photo,omitempty"`
	Hue            string `json:"hue,omitempty"`
}

func New(deps Dependencies) *Domain {
	if deps.Store == nil {
		deps.Store = func() Store { return nil }
	}
	if deps.Configured == nil {
		deps.Configured = func(context.Context) string { return "" }
	}
	if deps.Event == nil {
		deps.Event = func(context.Context, map[string]any) {}
	}
	if deps.Full == nil {
		deps.Full = func(*http.Request) bool { return true }
	}
	d := &Domain{deps: deps}
	if deps.Handle != nil {
		deps.Handle(wire.OwnerRoute, d.put)
	}
	return d
}

// Now is the owner in effect.
func (d *Domain) Now(ctx context.Context) (wire.Owner, error) {
	s, err := d.read(ctx)
	if err != nil {
		return wire.Owner{}, err
	}
	return d.view(ctx, s), nil
}

// Set makes change and says who the owner is then. A name is refused with an *identity.NameError, a team with
// ErrBadTeam and a photo with ErrBadPhoto, and a refused change changes nothing; a change that changes nothing tells
// nobody.
func (d *Domain) Set(ctx context.Context, change wire.OwnerPut) (wire.Owner, error) {
	var name string
	if change.Name != nil {
		var err error
		if name, err = identity.Name(*change.Name); err != nil {
			return wire.Owner{}, err
		}
	}
	var team string
	if change.Team != nil {
		var err error
		if team, err = identity.Label(*change.Team); err != nil {
			return wire.Owner{}, ErrBadTeam
		}
	}
	for _, photo := range []*string{change.Photo, change.AssistantPhoto} {
		if photo != nil && !validPhoto(*photo) {
			return wire.Owner{}, ErrBadPhoto
		}
	}
	st := d.deps.Store()
	if st == nil {
		return wire.Owner{}, errNoStore
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	was, err := d.read(ctx)
	if err != nil {
		return wire.Owner{}, err
	}
	next := was
	if change.Name != nil {
		next.Name, next.Hue = name, cmp.Or(was.Hue, hueOf(name))
	}
	if change.Team != nil {
		next.Team = team
	}
	if change.Photo != nil {
		next.Photo = *change.Photo
	}
	if change.AssistantPhoto != nil {
		next.AssistantPhoto = *change.AssistantPhoto
	}
	out := d.view(ctx, next)
	if next == was {
		return out, nil
	}
	if err := st.PutSetting(ctx, settingKey, next); err != nil {
		return wire.Owner{}, err
	}
	d.deps.Event(ctx, map[string]any{"type": wire.OwnerEvent, "owner": out})
	return out, nil
}

func (d *Domain) read(ctx context.Context) (saved, error) {
	var s saved
	if st := d.deps.Store(); st != nil {
		if _, err := st.Setting(ctx, settingKey, &s); err != nil {
			return saved{}, err
		}
	}
	return s, nil
}

func (d *Domain) view(ctx context.Context, s saved) wire.Owner {
	name := s.Name
	if name == "" {
		name = d.deps.Configured(ctx)
	}
	return wire.Owner{Name: name, Team: s.Team, Photo: s.Photo, AssistantPhoto: s.AssistantPhoto,
		Hue: cmp.Or(s.Hue, hueOf(name)), Chosen: s.Name != ""}
}

// hueOf is the colour a name gets: the same for a name everywhere.
func hueOf(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return hues[h.Sum32()%uint32(len(hues))]
}

// validPhoto checks the size and JPEG header of either profile picture.
// "" is no photo.
func validPhoto(url string) bool {
	if url == "" {
		return true
	}
	data, ok := strings.CutPrefix(url, photoPrefix)
	if !ok {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(raw) > photoMost {
		return false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	return err == nil && cfg.Width == cfg.Height && cfg.Width >= sideLeast && cfg.Width <= sideMost
}

func (d *Domain) put(w http.ResponseWriter, r *http.Request) {
	if !d.deps.Full(r) {
		apierr.Write(w, http.StatusForbidden, errors.New("only a device with full access may change the owner's name, team and photo"))
		return
	}
	var body wire.OwnerPut
	if err := bodyjson.Decode(w, r, &body, bodyMost); err != nil {
		apierr.WriteBodyError(w, err, err)
		return
	}
	out, err := d.Set(r.Context(), body)
	var name *identity.NameError
	switch {
	case errors.As(err, &name):
		refusal := i18n.Err("assistant-owner.bad_name")
		if name.Code == identity.CodeReservedName {
			refusal = i18n.Err("assistant-owner.reserved_name", i18n.Args{"name": name.Name})
		}
		apierr.WriteCode(w, http.StatusBadRequest, name.Code, refusal)
	case errors.Is(err, ErrBadPhoto):
		apierr.WriteCode(w, http.StatusBadRequest, wire.CodeBadPhoto, i18n.Err("assistant-owner.bad_photo"))
	case errors.Is(err, ErrBadTeam):
		apierr.WriteCode(w, http.StatusBadRequest, wire.CodeBadTeam, i18n.Err("assistant-owner.bad_team"))
	case err != nil:
		apierr.Write(w, http.StatusServiceUnavailable, err)
	default:
		apierr.WriteJSON(w, out)
	}
}
