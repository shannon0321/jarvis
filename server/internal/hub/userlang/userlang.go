// Package userlang decides the user's language (AGENTS/protocol/i18n.md "Protocol: telling hub the language") from
// what each full-role device says in client_hello, and from the owner's explicit choice.
//
// A device's own interface language changing is the user choosing another one; another device connecting in its own
// language, or the user picking up another device, is not. So each device's last language is kept (Book), and only a
// device that says a different language than it did before moves the user's: a Mac in English and an iPhone in Chinese
// used to flip it at every reconnect, and the Inbox summaries with it.
//
// An app that knows the user's language as an account setting says so (Report.Scope): one that follows the account
// shows the user's language and one set to "this device only" shows its own, so neither moves it by changing what it
// shows. Such an app sends the owner's choice of language for every device explicitly (Report.Choice), as persona_settings
// ui.language does; a device that reconnects later in the old language then changes nothing.
package userlang

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const (
	// DevicesMost: the devices whose language changed last (or which were seen first last) are kept.
	DevicesMost = 64
	keyMost     = 128 // a hello's device_id longer than this is not a device to remember
)

// Feature is the hello's flag of all this: the locale event on every change of the user's language, client_hello's
// locale_scope and user_locale, and persona_settings ui.language. Without it an app keeps its language to itself.
const Feature = "ui_language_v1"

// Scopes of a hello's language (client_hello.locale_scope). None: an app from before them, whose change of language is
// the user's.
const (
	ScopeAccount = "account" // the app shows the user's language and follows it
	ScopeDevice  = "device"  // the app shows a language of its own ("this device only")
)

// Device is what one device last said in client_hello.locale, and when that changed (or was first said).
type Device struct {
	Locale i18n.Lang `json:"locale"`
	At     time.Time `json:"at"`
}

// Report is one client_hello: the device it speaks for (Key; "" names none), the language it shows (Lang), its Scope,
// and the language the owner chose on it for every device (Choice, client_hello.user_locale), said At.
type Report struct {
	Key    string
	Lang   i18n.Lang
	Scope  string
	Choice i18n.Lang
	At     time.Time
}

// Key is the device a hello speaks for: its device credential, else (the main token, or a pairing token about to be
// traded for a credential) the device_id its hello gave; "" when it names neither.
func Key(credential, helloDeviceID string) string {
	if credential != "" && !strings.HasPrefix(credential, "pair_") {
		return credential
	}
	if id := strings.TrimSpace(helloDeviceID); id != "" && len(id) <= keyMost {
		return "hello:" + id
	}
	return ""
}

// Book is each device's last language. Its zero value is ready; the caller serializes its use.
type Book struct {
	byDevice map[string]Device
}

// Load replaces what the book holds with what was saved, but the languages this build does not know.
func (b *Book) Load(stored map[string]Device) {
	b.byDevice = make(map[string]Device, len(stored))
	for k, v := range stored {
		if i18n.Valid(v.Locale) {
			b.byDevice[k] = v
		}
	}
}

// Snapshot is a copy of what the book holds, to save.
func (b *Book) Snapshot() map[string]Device { return maps.Clone(b.byDevice) }

// Apply takes reports in order, starting from the user's language cur (set: one is saved), and says the user's language
// after them, whether that changed (the first language is taken and counts as a change even when it is cur, so the next
// device does not take its place), and whether what the book holds changed.
func (b *Book) Apply(cur i18n.Lang, set bool, reports []Report) (user i18n.Lang, userChanged, devicesChanged bool) {
	take := func(l i18n.Lang) {
		if !set || cur != l {
			cur, set, userChanged = l, true, true
		}
	}
	for _, r := range reports {
		if i18n.Valid(r.Lang) {
			known, same := false, false
			if r.Key != "" {
				var prev Device
				prev, known = b.byDevice[r.Key]
				same = known && prev.Locale == r.Lang
				if !same {
					if b.byDevice == nil {
						b.byDevice = map[string]Device{}
					}
					b.byDevice[r.Key] = Device{Locale: r.Lang, At: r.At}
					prune(b.byDevice)
					devicesChanged = true
				}
			}
			if !set || known && !same && r.Scope == "" {
				take(r.Lang)
			}
		}
		if i18n.Valid(r.Choice) {
			take(r.Choice)
		}
	}
	return cur, userChanged, devicesChanged
}

// prune keeps the DevicesMost devices whose language was said or changed last.
func prune(m map[string]Device) {
	if len(m) <= DevicesMost {
		return
	}
	keys := slices.Collect(maps.Keys(m))
	slices.SortFunc(keys, func(a, b string) int {
		if c := m[b].At.Compare(m[a].At); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	for _, k := range keys[DevicesMost:] {
		delete(m, k)
	}
}

// Codes are the languages the user's may be, as persona_settings ui.language takes them.
func Codes() []string {
	out := make([]string, 0, len(i18n.Langs))
	for _, l := range i18n.Langs {
		out = append(out, string(l))
	}
	return out
}
