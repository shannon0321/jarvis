package userlang

import (
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

var at = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// Only the devices whose language was said or changed last are kept.
func TestPrune(t *testing.T) {
	t.Parallel()
	var b Book
	for i := range DevicesMost + 6 {
		b.Apply(i18n.En, true, []Report{{Key: fmt.Sprintf("dev_%02d", i), Lang: i18n.En, At: at.Add(time.Duration(i) * time.Minute)}})
	}
	m := b.Snapshot()
	if len(m) != DevicesMost {
		t.Fatalf("kept %d", len(m))
	}
	if _, ok := m["dev_05"]; ok {
		t.Fatal("the oldest must go")
	}
	if _, ok := m[fmt.Sprintf("dev_%02d", DevicesMost+5)]; !ok {
		t.Fatal("the newest must stay")
	}
}

// A device of an app from before the scopes moves the user's language by changing its own; one that follows the account
// or keeps its own language never does, whatever it shows, but the first language is still taken from it; the owner's
// explicit choice moves it at once, and a device reconnecting afterwards in the old language leaves it.
func TestApplyScopes(t *testing.T) {
	t.Parallel()
	var b Book
	user, changed, devices := b.Apply("", false, []Report{{Key: "dev_phone", Lang: i18n.ZhHans, Scope: ScopeAccount, At: at}})
	if user != i18n.ZhHans || !changed || !devices {
		t.Fatalf("first language: %s %v %v", user, changed, devices)
	}
	for _, r := range []Report{
		{Key: "dev_phone", Lang: i18n.En, Scope: ScopeAccount, At: at},
		{Key: "dev_mac", Lang: i18n.En, Scope: ScopeDevice, At: at},
		{Key: "dev_mac", Lang: i18n.ZhHans, Scope: ScopeDevice, At: at},
	} {
		if user, changed, _ = b.Apply(user, true, []Report{r}); user != i18n.ZhHans || changed {
			t.Fatalf("%+v moved the user's language to %s", r, user)
		}
	}
	if user, changed, _ = b.Apply(user, true, []Report{{Key: "dev_old", Lang: i18n.ZhHans, At: at}, {Key: "dev_old", Lang: i18n.En, At: at}}); user != i18n.En || !changed {
		t.Fatalf("an app from before the scopes changed its language: %s %v", user, changed)
	}
	// the owner picks Chinese on the Mac for every device: the Mac still shows English when it says so
	user, changed, _ = b.Apply(user, true, []Report{{Key: "dev_mac", Lang: i18n.En, Scope: ScopeAccount, Choice: i18n.ZhHans, At: at}})
	if user != i18n.ZhHans || !changed {
		t.Fatalf("the owner's choice: %s %v", user, changed)
	}
	// the old app reconnects in the language it said before: nothing changes
	if user, changed, _ = b.Apply(user, true, []Report{{Key: "dev_old", Lang: i18n.En, At: at}}); user != i18n.ZhHans || changed {
		t.Fatalf("a reconnect in the old language: %s %v", user, changed)
	}
	// the same choice again is no change; an unknown one is ignored
	if _, changed, _ = b.Apply(user, true, []Report{{Choice: i18n.ZhHans}, {Choice: "fr"}}); changed {
		t.Fatal("the same choice again changed it")
	}
}

func TestKey(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ credential, hello, want string }{
		{"dev_a", "web-1", "dev_a"},
		{"pair_x", "web-1", "hello:web-1"},
		{"", " web-1 ", "hello:web-1"},
		{"", "", ""},
		{"pair_x", fmt.Sprintf("%0129d", 0), ""},
	} {
		if got := Key(c.credential, c.hello); got != c.want {
			t.Errorf("Key(%q, %q) = %q, want %q", c.credential, c.hello, got, c.want)
		}
	}
}
