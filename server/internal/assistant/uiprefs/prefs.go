package uiprefs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	wire "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The document's leaves: each is one choice of the web app, kept under the localStorage key it had there, and one
// persona_settings key ("ui." + path). Every check of a value is here, for the route and the settings alike.

type kind int

const (
	kindEnum kind = iota
	kindInt
	kindBool
	kindFavorites
)

const (
	favoritesMost = 64  // saved setups per scope
	favoriteText  = 200 // bytes of a provider or model id
	favoriteShort = 64  // bytes of a uid or an effort
)

type leaf struct {
	path     string
	kind     kind
	enum     []string
	min, max int
	// at is the address of the leaf's field in p (a **string, **int, **bool or **UIModelFavorites); it adds the group
	// the field is in when p has none, so it is called on a copy (clone) only.
	at func(p *wire.UIPrefs) any
}

func leaves() []leaf {
	term := func(p *wire.UIPrefs) *wire.UITerminalPrefs {
		if p.Terminal == nil {
			p.Terminal = &wire.UITerminalPrefs{}
		}
		return p.Terminal
	}
	layout := func(p *wire.UIPrefs) *wire.UILayoutPrefs {
		if p.Layout == nil {
			p.Layout = &wire.UILayoutPrefs{}
		}
		return p.Layout
	}
	diff := func(p *wire.UIPrefs) *wire.UIDiffPrefs {
		if p.Diff == nil {
			p.Diff = &wire.UIDiffPrefs{}
		}
		return p.Diff
	}
	lists := func(p *wire.UIPrefs) *wire.UIListPrefs {
		if p.Lists == nil {
			p.Lists = &wire.UIListPrefs{}
		}
		return p.Lists
	}
	return []leaf{
		{path: "theme", kind: kindEnum, enum: []string{"system", "light", "dark"}, at: func(p *wire.UIPrefs) any { return &p.Theme }},
		{path: "terminal.font_size", kind: kindInt, min: 9, max: 20, at: func(p *wire.UIPrefs) any { return &term(p).FontSize }},
		{path: "terminal.cursor_style", kind: kindEnum, enum: []string{"block", "bar", "underline"}, at: func(p *wire.UIPrefs) any { return &term(p).CursorStyle }},
		{path: "terminal.cursor_blink", kind: kindBool, at: func(p *wire.UIPrefs) any { return &term(p).CursorBlink }},
		{path: "terminal.wrap", kind: kindBool, at: func(p *wire.UIPrefs) any { return &term(p).Wrap }},
		{path: "terminal.appearance", kind: kindEnum, enum: []string{"page", "light", "dark"}, at: func(p *wire.UIPrefs) any { return &term(p).Appearance }},
		{path: "terminal.key_bar", kind: kindBool, at: func(p *wire.UIPrefs) any { return &term(p).KeyBar }},
		{path: "layout.sidebar_collapsed", kind: kindBool, at: func(p *wire.UIPrefs) any { return &layout(p).SidebarCollapsed }},
		{path: "layout.sidebar_width", kind: kindInt, min: 240, max: 480, at: func(p *wire.UIPrefs) any { return &layout(p).SidebarWidth }},
		{path: "layout.panel_width", kind: kindInt, min: 360, max: 3840, at: func(p *wire.UIPrefs) any { return &layout(p).PanelWidth }},
		{path: "diff.mode", kind: kindEnum, enum: []string{"unified", "split"}, at: func(p *wire.UIPrefs) any { return &diff(p).Mode }},
		{path: "diff.whitespace", kind: kindBool, at: func(p *wire.UIPrefs) any { return &diff(p).Whitespace }},
		{path: "diff.code_wrap", kind: kindBool, at: func(p *wire.UIPrefs) any { return &diff(p).CodeWrap }},
		{path: "lists.todos_grouping", kind: kindEnum, enum: []string{"status", "folder", "request"}, at: func(p *wire.UIPrefs) any { return &lists(p).TodosGrouping }},
		{path: "lists.machines_view", kind: kindEnum, enum: []string{"cards", "capabilities", "toolchain", "services", "files", "storage"},
			at: func(p *wire.UIPrefs) any { return &lists(p).MachinesView }},
		{path: "model_favorites", kind: kindFavorites, at: func(p *wire.UIPrefs) any { return &p.ModelFavorites }},
	}
}

// clone is a deep copy of p.
func clone(p wire.UIPrefs) wire.UIPrefs {
	raw, _ := json.Marshal(p)
	var out wire.UIPrefs
	_ = json.Unmarshal(raw, &out)
	return out
}

// get is the leaf's value in p: nil when not set, else a string, an int, a bool or a wire.UIModelFavorites.
func (l leaf) get(p wire.UIPrefs) any {
	c := clone(p)
	switch f := l.at(&c).(type) {
	case **string:
		if *f != nil {
			return **f
		}
	case **int:
		if *f != nil {
			return **f
		}
	case **bool:
		if *f != nil {
			return **f
		}
	case **wire.UIModelFavorites:
		if *f != nil {
			return **f
		}
	}
	return nil
}

// set is p with the leaf at v (as get gives it; nil: not set).
func (l leaf) set(p wire.UIPrefs, v any) wire.UIPrefs {
	c := clone(p)
	switch f := l.at(&c).(type) {
	case **string:
		*f = nil
		if s, ok := v.(string); ok {
			*f = &s
		}
	case **int:
		*f = nil
		if n, ok := v.(int); ok {
			*f = &n
		}
	case **bool:
		*f = nil
		if b, ok := v.(bool); ok {
			*f = &b
		}
	case **wire.UIModelFavorites:
		*f = nil
		if m, ok := v.(wire.UIModelFavorites); ok {
			*f = &m
		}
	}
	return normalize(c)
}

// check says what is wrong with v (as get gives it) for the leaf; nil is always right (not set).
func (l leaf) check(v any) error {
	if v == nil {
		return nil
	}
	switch l.kind {
	case kindEnum:
		if s, ok := v.(string); !ok || !slices.Contains(l.enum, s) {
			return fmt.Errorf("%s is one of %s", l.path, strings.Join(l.enum, ", "))
		}
	case kindInt:
		if n, ok := v.(int); !ok || n < l.min || n > l.max {
			return fmt.Errorf("%s is a whole number from %d to %d", l.path, l.min, l.max)
		}
	case kindBool:
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s is true or false", l.path)
		}
	case kindFavorites:
		m, ok := v.(wire.UIModelFavorites)
		if !ok {
			return fmt.Errorf("%s is {agent: [...], assistant: [...]}", l.path)
		}
		for scope, list := range map[string][]wire.UIModelFavorite{"agent": m.Agent, "assistant": m.Assistant} {
			if err := checkFavorites(list); err != nil {
				return fmt.Errorf("%s.%s: %w", l.path, scope, err)
			}
		}
	}
	return nil
}

// A legacy browser writes the whole list without speed. Keep a speed on the same favorite unless the browser changed
// its model or legacy Fast choice. An explicit Standard from a current browser clears the faster choice.
func keepFavoriteSpeeds(previous, next *wire.UIModelFavorites) {
	if previous == nil || next == nil {
		return
	}
	for _, scope := range [...]struct{ old, current []wire.UIModelFavorite }{
		{previous.Agent, next.Agent}, {previous.Assistant, next.Assistant},
	} {
		for i := range scope.current {
			row := &scope.current[i]
			if row.Speed != "" {
				continue
			}
			match := slices.IndexFunc(scope.old, func(old wire.UIModelFavorite) bool {
				return old.UID == row.UID && old.Provider == row.Provider && old.Model == row.Model && old.Fast == row.Fast
			})
			if match >= 0 {
				row.Speed = scope.old[match].Speed
			}
		}
	}
}

func checkFavorites(list []wire.UIModelFavorite) error {
	if len(list) > favoritesMost {
		return fmt.Errorf("at most %d saved setups", favoritesMost)
	}
	seen := make(map[string]bool, len(list))
	for _, f := range list {
		switch {
		case !plainText(f.UID, favoriteShort) || !plainText(f.Provider, favoriteText) || !plainText(f.Model, favoriteText):
			return errors.New("a saved setup has a uid, a provider and a model, each one line")
		case f.Effort != "" && !plainText(f.Effort, favoriteShort):
			return errors.New("a saved setup's effort is one word")
		case !proto.ValidSpeed(f.Speed):
			return i18n.Err("assistant-models.err_speed")
		case seen[f.UID]:
			return fmt.Errorf("uid %q more than once", f.UID)
		}
		seen[f.UID] = true
	}
	return nil
}

// plainText: s is set, at most most bytes, without control characters or surrounding space.
func plainText(s string, most int) bool {
	return s != "" && len(s) <= most && s == strings.TrimSpace(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

// check says what in p is not of its leaf's shape.
func check(p wire.UIPrefs) error {
	for _, l := range leaves() {
		if err := l.check(l.get(p)); err != nil {
			return err
		}
	}
	return nil
}

// normalize drops the groups with nothing set and favourites with no setup, so a document has one spelling.
func normalize(p wire.UIPrefs) wire.UIPrefs {
	if t := p.Terminal; t != nil && *t == (wire.UITerminalPrefs{}) {
		p.Terminal = nil
	}
	if l := p.Layout; l != nil && *l == (wire.UILayoutPrefs{}) {
		p.Layout = nil
	}
	if d := p.Diff; d != nil && *d == (wire.UIDiffPrefs{}) {
		p.Diff = nil
	}
	if l := p.Lists; l != nil && *l == (wire.UIListPrefs{}) {
		p.Lists = nil
	}
	if m := p.ModelFavorites; m != nil {
		if len(m.Agent) == 0 && len(m.Assistant) == 0 {
			p.ModelFavorites = nil
		} else {
			fav := wire.UIModelFavorites{Agent: m.Agent, Assistant: m.Assistant}
			if fav.Agent == nil {
				fav.Agent = []wire.UIModelFavorite{}
			}
			if fav.Assistant == nil {
				fav.Assistant = []wire.UIModelFavorite{}
			}
			p.ModelFavorites = &fav
		}
	}
	return p
}

func same(a, b wire.UIPrefs) bool {
	x, _ := json.Marshal(normalize(a))
	y, _ := json.Marshal(normalize(b))
	return bytes.Equal(x, y)
}

// decode reads a persona_settings value of the leaf: null unsets it; anything else is checked as the route checks it.
func (l leaf) decode(raw json.RawMessage) (any, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var v any
	var err error
	switch l.kind {
	case kindEnum:
		var s string
		err, v = json.Unmarshal(raw, &s), s
	case kindInt:
		var n int
		err, v = json.Unmarshal(raw, &n), n
	case kindBool:
		var b bool
		err, v = json.Unmarshal(raw, &b), b
	case kindFavorites:
		var m wire.UIModelFavorites
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		err, v = dec.Decode(&m), m
	}
	if err != nil { // what a value of the leaf is, as check says it for a value of no kind; null unsets it
		return nil, fmt.Errorf("%w, or null", l.check(struct{}{}))
	}
	if err := l.check(v); err != nil {
		return nil, err
	}
	return v, nil
}

// schema is the JSON Schema of a persona_settings value of the leaf.
func (l leaf) schema() json.RawMessage {
	var s map[string]any
	switch l.kind {
	case kindEnum:
		enum := make([]any, 0, len(l.enum)+1)
		for _, e := range l.enum {
			enum = append(enum, e)
		}
		s = map[string]any{"type": []string{"string", "null"}, "enum": append(enum, nil)}
	case kindInt:
		s = map[string]any{"type": []string{"integer", "null"}, "minimum": l.min, "maximum": l.max}
	case kindBool:
		s = map[string]any{"type": []string{"boolean", "null"}}
	case kindFavorites:
		setup := map[string]any{"type": "object", "required": []string{"uid", "provider", "model"}, "additionalProperties": false,
			"properties": map[string]any{"uid": map[string]any{"type": "string"}, "provider": map[string]any{"type": "string"},
				"model": map[string]any{"type": "string"}, "effort": map[string]any{"type": "string"}, "fast": map[string]any{"type": "boolean"}, "speed": map[string]any{"type": "string", "enum": proto.Speeds}}}
		list := map[string]any{"type": "array", "maxItems": favoritesMost, "items": setup}
		s = map[string]any{"type": []string{"object", "null"}, "additionalProperties": false,
			"properties": map[string]any{"agent": list, "assistant": list}}
	}
	raw, _ := json.Marshal(s)
	return raw
}
