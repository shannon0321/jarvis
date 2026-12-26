// Package settingslist renders the authorized settings catalog.
package settingslist

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/readview"
)

// indexKeys is how many keys a domain's index line names before "…".
const indexKeys = 3

type Query struct {
	readview.Window
	Prefix string `json:"prefix"`
}

func (q Query) Active() bool { return q.Prefix != "" || q.Window.Active() }

// Render is the domain index without a prefix or window, else the keys under the prefix with their actions (paged),
// marked [dry_run] where set takes dry_run and [card_only] where only the owner's card previews a change. Neither shows
// a value: describe and get read one.
func (q Query) Render(all []assistantwire.Setting, scope readview.Scope, now time.Time) (string, error) {
	sort.Slice(all, func(i, j int) bool { return all[i].Key < all[j].Key })
	if !q.Active() {
		return Index(all), nil
	}
	var b strings.Builder
	for _, st := range all {
		if strings.HasPrefix(st.Key, q.Prefix) {
			fmt.Fprintf(&b, "%s %s%s\n", st.Key, strings.Join(st.Actions, ","), dryRunMarks[st.DryRun])
		}
	}
	return q.Project(b.String(), scope, now)
}

var dryRunMarks = map[string]string{assistantwire.DryRunSupported: " [dry_run]", assistantwire.DryRunCardPreview: " [card_only]"}

// Index groups sorted settings by their key's first segment, each domain with its count and first keys.
func Index(sorted []assistantwire.Setting) string {
	var domains []prompts.SettingsDomain
	for _, st := range sorted {
		name, _, _ := strings.Cut(st.Key, ".")
		if n := len(domains); n == 0 || domains[n-1].Name != name {
			domains = append(domains, prompts.SettingsDomain{Name: name})
		}
		d := &domains[len(domains)-1]
		d.Count++
		if len(d.Keys) < indexKeys {
			d.Keys = append(d.Keys, st.Key)
		} else {
			d.More = true
		}
	}
	return prompts.RenderSettingsIndex(domains)
}
