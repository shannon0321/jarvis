package assistantwire

import "time"

// CapabilityUIPrefs: the manager keeps the owner's browser preferences (theme, terminal, layout, diff, list views,
// model favourites) as one versioned document every app follows (UIPrefsRoutes, the ui_prefs event). The hub lists the
// ui_prefs_v1 feature only while the default manager names it; without it the apps keep them in the browser alone.
const CapabilityUIPrefs = "ui_prefs_v1"

// CapabilityUIFavoriteSpeed allows the preferences document to round-trip explicit model speeds.
const CapabilityUIFavoriteSpeed = "ui_model_favorite_speed_v1"

// UIPrefsEvent is the apps' message of a change: {type, revision, prefs}, the whole document.
const UIPrefsEvent = "ui_prefs"

// Error codes of PUT /api/v1/ui/prefs: the document changed since the revision the app read (409; it reads again and
// makes its change on the new one), or a field is not of its shape (400).
const (
	UIPrefsStale   = "ui_prefs_stale"
	UIPrefsInvalid = "ui_prefs_invalid"
)

// uiPrefsRoutes: GET answers UIPrefsDoc, PUT takes UIPrefsPut and answers the document it stored.
var uiPrefsRoutes = []string{
	"GET /api/v1/ui/prefs",
	"PUT /api/v1/ui/prefs",
}

func init() { Routes = append(Routes, uiPrefsRoutes...) }

// UIPrefsDoc is the stored document: revision 0 and no prefs until one is saved.
type UIPrefsDoc struct {
	Revision  int64      `json:"revision"`
	Prefs     UIPrefs    `json:"prefs"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// UIPrefsPut replaces the document made at Revision.
type UIPrefsPut struct {
	Revision int64    `json:"revision"`
	Prefs    *UIPrefs `json:"prefs"`
}

// UIPrefs are the owner's choices; a field left out is not set, and each app uses its own default for it.
type UIPrefs struct {
	Theme          *string           `json:"theme,omitempty"` // system, light or dark
	Terminal       *UITerminalPrefs  `json:"terminal,omitempty"`
	Layout         *UILayoutPrefs    `json:"layout,omitempty"`
	Diff           *UIDiffPrefs      `json:"diff,omitempty"`
	Lists          *UIListPrefs      `json:"lists,omitempty"`
	ModelFavorites *UIModelFavorites `json:"model_favorites,omitempty"`
}

type UITerminalPrefs struct {
	FontSize    *int    `json:"font_size,omitempty"`
	CursorStyle *string `json:"cursor_style,omitempty"` // block, bar or underline
	CursorBlink *bool   `json:"cursor_blink,omitempty"`
	Wrap        *bool   `json:"wrap,omitempty"`
	Appearance  *string `json:"appearance,omitempty"` // page, light or dark
	KeyBar      *bool   `json:"key_bar,omitempty"`
}

type UILayoutPrefs struct {
	SidebarCollapsed *bool `json:"sidebar_collapsed,omitempty"`
	SidebarWidth     *int  `json:"sidebar_width,omitempty"`
	PanelWidth       *int  `json:"panel_width,omitempty"`
}

type UIDiffPrefs struct {
	Mode       *string `json:"mode,omitempty"` // unified or split
	Whitespace *bool   `json:"whitespace,omitempty"`
	CodeWrap   *bool   `json:"code_wrap,omitempty"`
}

type UIListPrefs struct {
	TodosGrouping *string `json:"todos_grouping,omitempty"` // status, folder or request
	MachinesView  *string `json:"machines_view,omitempty"`
}

// UIModelFavorites are the model picker's saved setups, an Agent's apart from a Persona chat's.
type UIModelFavorites struct {
	Agent     []UIModelFavorite `json:"agent"`
	Assistant []UIModelFavorite `json:"assistant"`
}

type UIModelFavorite struct {
	UID      string `json:"uid"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort,omitempty"`
	Fast     bool   `json:"fast,omitempty"`
	Speed    string `json:"speed,omitempty"`
}
