package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hub/userlang"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// localesSent are the locale events c got so far, in order.
func localesSent(c *client) []string {
	var out []string
	for {
		select {
		case b := <-c.out:
			var e struct{ Type, Locale string }
			if json.Unmarshal(b, &e) == nil && e.Type == "locale" {
				out = append(out, e.Locale)
			}
		default:
			return out
		}
	}
}

// persona_settings ui.language sets the user's language for every device: saved, told to every app ({type: locale})
// and the assistant at once, applied without a card; a device that reconnects afterwards in the old language does not
// take it back, an app that follows the account or keeps its own language never moves it by what it shows, and its
// explicit choice (client_hello.user_locale) moves it like the setting.
func TestUILanguageSetting(t *testing.T) {
	ctx := context.Background()
	store := &settingsStore{vals: map[string][]byte{}}
	h := newTestHub(t)
	h.store = store
	h.loadUserLang(ctx)
	if !slices.Contains(h.features(), userlang.Feature) {
		t.Fatal("the hello does not offer ui_language_v1")
	}
	helloFrom(h, "dev_mac", `{"locale":"zh-Hans"}`)
	helloFrom(h, "dev_phone", `{"locale":"zh-Hans"}`)
	app := wsApp(t, h)
	m := &Machine{cfg: MachineConfig{ID: "box"}, hub: h}
	run := func(args string) string {
		t.Helper()
		out, err := h.toolPersonaSettings(ctx, "assistant", m, "s1", json.RawMessage(args), nil)
		if err != nil {
			out = "error: " + err.Error()
		}
		if pending := h.pendingInteractions(); len(pending) != 0 {
			t.Fatalf("unexpected approval card for %s", args)
		}
		return out
	}
	listed := false
	for _, s := range h.selfSettings("assistant") {
		listed = listed || s.Key == "ui.language" && s.Title != "" && !strings.Contains(s.Title, "title_") && strings.Contains(s.About, "en") && strings.Join(s.Actions(), ",") == "get,set"
	}
	if !listed {
		t.Fatal("ui.language is not among the hub's settings")
	}
	if out := run(`{"action":"get","key":"ui.language"}`); out != "zh-Hans" {
		t.Fatalf("get: %q", out)
	}
	if out := run(`{"action":"set","key":"ui.language","value":"fr"}`); !strings.HasPrefix(out, "error:") || h.userLang() != i18n.ZhHans {
		t.Fatalf("an unknown language: %q", out)
	}
	if out := run(`{"action":"set","key":"ui.language","value":"en"}`); !strings.Contains(out, "ui.language is now en") {
		t.Fatalf("set: %q", out)
	}
	if h.userLang() != i18n.En || string(store.vals[userLocaleSetting]) != `"en"` {
		t.Fatalf("after set: %s, saved %s", h.userLang(), store.vals[userLocaleSetting])
	}
	if got := localesSent(app); !slices.Equal(got, []string{"en"}) {
		t.Fatalf("the apps were told %v", got)
	}

	// the phone comes back still in Chinese, as an older app and as one that follows the account: nothing changes
	helloFrom(h, "dev_phone", `{"locale":"zh-Hans"}`)
	helloFrom(h, "dev_phone", `{"locale":"zh-Hans","locale_scope":"account"}`)
	// it then shows English, the account's; the Mac keeps Chinese for itself and says so
	helloFrom(h, "dev_phone", `{"locale":"en","locale_scope":"account"}`)
	helloFrom(h, "dev_mac", `{"locale":"zh-Hans","locale_scope":"device"}`)
	helloFrom(h, "dev_mac", `{"locale":"en","locale_scope":"device"}`)
	helloFrom(h, "dev_mac", `{"locale":"zh-Hans","locale_scope":"device"}`)
	if h.userLang() != i18n.En || len(localesSent(app)) != 0 {
		t.Fatalf("reconnects and devices' own languages moved it: %s", h.userLang())
	}
	// the owner picks Chinese for every device on the phone, which still shows English when it says so
	helloFrom(h, "dev_phone", `{"locale":"en","locale_scope":"account","user_locale":"zh-Hans"}`)
	if h.userLang() != i18n.ZhHans || string(store.vals[userLocaleSetting]) != `"zh-Hans"` {
		t.Fatalf("the owner's choice on a device: %s", h.userLang())
	}
	if got := localesSent(app); !slices.Equal(got, []string{"zh-Hans"}) {
		t.Fatalf("the apps were told %v", got)
	}
	// the hello every app gets carries it
	if h.hello()["locale"] != "zh-Hans" {
		t.Fatalf("hello: %v", h.hello()["locale"])
	}
}
