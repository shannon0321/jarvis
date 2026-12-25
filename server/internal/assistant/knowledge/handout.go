package knowledge

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// mostMentioned is how many repositories a task's words bring in when neither an argument nor its folder names one.
const mostMentioned = 3

// Place is where a piece of work is: the repositories it names (a repo argument, or those recognized for it before),
// the Git remote of its folder, asked only when nothing is named, and its words.
type Place struct {
	Named  []string
	Origin func(context.Context) string
	Title  string
	Texts  []string
}

// Handout are the owner's rules and L1 catalog pages for a piece of work.
type Handout struct {
	Repos   []string              // the repositories recognized, as repo:<id>
	Rules   []engine.Rule         // in force for them, within one hand-out's budget
	Left    int                   // how many did not fit
	Catalog []prompts.CatalogPage // L1 top-8 pages for this dispatch, <=800 bytes
	Unread  bool                  // the store could not be read
	all     []engine.Rule         // every rule in force for them
}

// Handout is the rules and L1 catalog for work at p; none without a mounted store.
func (d *Domain) Handout(ctx context.Context, p Place) Handout {
	if d == nil || !d.store.Mounted() {
		return Handout{}
	}
	rules, repos, err := d.store.Standing(ctx)
	if err != nil {
		d.logf("knowledge: rules: %v", err)
		return Handout{Unread: true}
	}
	matched := recognize(ctx, repos, p)
	h := d.handout(rules, matched)
	h.Catalog = d.catalog(ctx, matched, p.Title)
	return h
}

// RulesOnly is the owner's standing rules for work at p without building an L1 catalog.
func (d *Domain) RulesOnly(ctx context.Context, p Place) Handout {
	if d == nil || !d.store.Mounted() {
		return Handout{}
	}
	rules, repos, err := d.store.Standing(ctx)
	if err != nil {
		d.logf("knowledge: rules: %v", err)
		return Handout{Unread: true}
	}
	return d.handout(rules, recognize(ctx, repos, p))
}

// handout is the rules in force for work in repos.
func (d *Domain) handout(rules []engine.Rule, repos []string) Handout {
	h := Handout{Repos: repos, all: engine.Select(rules, d.now(), repos...)}
	h.Rules, h.Left = engine.Within(h.all)
	return h
}

// recognize is the repositories of work at p: those it names, else the one its folder's remote is, else the three its
// words mention most, by the names and aliases of the repository pages.
func recognize(ctx context.Context, repos []engine.Repository, p Place) []string {
	var ids []string
	for _, name := range p.Named {
		if id, ok := named(repos, name); ok && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 && p.Origin != nil {
		if id, ok := remote(repos, p.Origin(ctx)); ok {
			ids = []string{id}
		}
	}
	if len(ids) > 0 {
		return ids
	}
	return mentioned(repos, p.Texts)
}

// only is the one repository that knows name; two that do settle nothing.
func only(repos []engine.Repository, name string) (string, int) {
	id, n := "", 0
	for _, r := range repos {
		if slices.Contains(r.Names, name) {
			id, n = r.ID, n+1
		}
	}
	return id, n
}

func named(repos []engine.Repository, name string) (string, bool) {
	id, n := only(repos, strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "repo:")))
	return id, n == 1
}

// remote is the repository a canonical Git remote (host/owner/name) is: by all of it, by owner/name, or by name.
func remote(repos []engine.Repository, origin string) (string, bool) {
	origin = strings.ToLower(origin)
	if local, ok := strings.CutPrefix(origin, "file:"); ok {
		origin = path.Base(local)
	}
	origin = origin[strings.LastIndex(origin, "@")+1:]
	if origin == "" {
		return "", false
	}
	candidates := []string{origin}
	if _, rest, ok := strings.Cut(origin, "/"); ok {
		candidates = append(candidates, rest, path.Base(origin))
	}
	for _, c := range candidates {
		if id, n := only(repos, c); n > 0 {
			return id, n == 1
		}
	}
	return "", false
}

func mentioned(repos []engine.Repository, texts []string) []string {
	text := strings.ToLower(strings.Join(texts, "\n"))
	hits := map[string]int{}
	for _, r := range repos {
		for _, name := range r.Names {
			if utf8.RuneCountInString(name) >= 2 && len(name) >= 3 {
				hits[r.ID] += engine.Mentions(text, name)
			}
		}
	}
	ids := slices.Collect(maps.Keys(hits))
	ids = slices.DeleteFunc(ids, func(id string) bool { return hits[id] == 0 })
	slices.SortFunc(ids, func(a, b string) int { return cmp.Or(cmp.Compare(hits[b], hits[a]), cmp.Compare(a, b)) })
	return ids[:min(len(ids), mostMentioned)]
}

// Scope names what the rules of h are for.
func (h Handout) scope() string {
	if len(h.Repos) == 0 {
		return "global only, no repository recognized"
	}
	return "global and " + strings.Join(h.Repos, ", ")
}

// Names are the short names of the rules of h.
func (h Handout) Names() []string {
	names := make([]string, len(h.Rules))
	for i, r := range h.Rules {
		names[i] = r.Name
	}
	return names
}

// CatalogIDs are the entity IDs of the L1 catalog pages in h.
func (h Handout) CatalogIDs() []string {
	if len(h.Catalog) == 0 {
		return nil
	}
	ids := make([]string, len(h.Catalog))
	for i, c := range h.Catalog {
		ids[i] = c.ID
	}
	return ids
}

// Receipt says which rules and L1 catalog pages went along with a task, for task_plan's answer; "" when none apply.
func (h Handout) Receipt() string {
	if h.Unread {
		return prompts.RenderRulesReceipt(prompts.RulesReceipt{Unread: true})
	}
	if len(h.Rules) == 0 && len(h.Catalog) == 0 {
		return ""
	}
	return prompts.RenderRulesReceipt(prompts.RulesReceipt{
		Count:        len(h.Rules),
		Left:         h.Left,
		Scope:        h.scope(),
		Names:        h.Names(),
		CatalogCount: len(h.Catalog),
		Catalog:      h.CatalogIDs(),
	})
}

// heard is what one conversation or Agent was told of the rules: the repositories of its work and each rule by page.
// Lost marks a context that is gone: it is told in full again.
type heard struct {
	Repos []string        `json:"repos,omitempty"`
	Rules map[string]told `json:"rules,omitempty"`
	Lost  bool            `json:"lost,omitempty"`
}

type told struct {
	Name string `json:"name"`
	Rule string `json:"rule"`
}

func heardOf(h Handout) heard {
	out := heard{Repos: h.Repos, Rules: map[string]told{}}
	for _, r := range h.Rules {
		out.Rules[r.Page] = told{r.Name, r.Text}
	}
	return out
}

// recall is what key was told, kept over restarts, and the generation of its context.
func (d *Domain) recall(ctx context.Context, key string) (heard, bool, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	h, cached := d.heard[key]
	if !cached && d.memory != nil {
		raw, err := d.memory.KnowledgeTold(context.WithoutCancel(ctx), key)
		var kept heard
		if err == nil && raw != nil {
			if err = json.Unmarshal(raw, &kept); err == nil {
				h = &kept
			}
		}
		if err != nil {
			d.logf("knowledge: what %s was told: %v", key, err)
		} else {
			d.heard[key] = h // nil: nothing kept, so it is not asked for again
		}
	}
	if h == nil {
		return heard{}, false, d.lost[key]
	}
	return *h, true, d.lost[key]
}

// record keeps h as what key was told, unless its context was lost since generation.
func (d *Domain) record(ctx context.Context, key string, generation int, h heard) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.lost[key] == generation {
		d.keep(ctx, key, h)
	}
}

func (d *Domain) keep(ctx context.Context, key string, h heard) {
	d.heard[key] = &h
	if d.memory == nil {
		return
	}
	raw, err := json.Marshal(h)
	if err == nil {
		err = d.memory.PutKnowledgeTold(context.WithoutCancel(ctx), key, raw, d.now())
	}
	if err != nil {
		d.logf("knowledge: keep what %s was told: %v", key, err)
	}
}

func listed(rules []engine.Rule) []prompts.StandingRule {
	out := make([]prompts.StandingRule, len(rules))
	for i, r := range rules {
		out[i] = prompts.StandingRule{Rule: r.Text, Name: r.Name}
	}
	return out
}

// Brief is the owner's rules and L1 catalog of work at p as a new conversation or Agent is told them in its first
// message, and told records that the one under key got them.
func (d *Domain) Brief(ctx context.Context, p Place) (block string, told func(key string)) {
	if d == nil || !d.store.Mounted() {
		return "", nil
	}
	h := d.Handout(ctx, p)
	if h.Unread {
		return "", nil
	}
	if len(h.Rules) > 0 || len(h.Catalog) > 0 {
		block = prompts.RenderWorkingKnowledge(prompts.WorkingKnowledge{Rules: listed(h.Rules), Left: h.Left, Catalog: h.Catalog})
	}
	return block, func(key string) {
		_, _, generation := d.recall(ctx, key)
		d.record(ctx, key, generation, heardOf(h))
	}
}

// Tell is what the conversation or Agent under key is to hear of the owner's rules before its next message, and told
// records it once the message arrived; told is nil when there is nothing to record. work is where new work handed to it
// is (nil: a message that hands out nothing). The rules come in full the first time and after its context was lost;
// otherwise only what changed since it was told, and nothing comes to whom was never told and is handed nothing.
func (d *Domain) Tell(ctx context.Context, key string, work *Place) (block string, told func()) {
	if d == nil || !d.store.Mounted() {
		return "", nil
	}
	before, known, generation := d.recall(ctx, key)
	if !known && work == nil {
		return "", nil
	}
	rules, names, err := d.store.Standing(ctx)
	if err != nil {
		d.logf("knowledge: rules: %v", err)
		return "", nil
	}
	repos := before.Repos
	if work != nil { // the new work's repositories come first, so that its rules are within the budget
		repos = recognize(ctx, names, *work)
		for _, id := range before.Repos {
			if !slices.Contains(repos, id) {
				repos = append(repos, id)
			}
		}
	}
	h := d.handout(rules, repos)
	now := heardOf(h)
	if !known || before.Lost {
		wk := prompts.WorkingKnowledge{Rules: listed(h.Rules), Left: h.Left}
		if !known {
			title := ""
			if work != nil {
				title = work.Title
			}
			wk.Catalog = d.catalog(ctx, repos, title)
		} else {
			wk.ReadPages = d.sessionReadPagesByKey(ctx, key)
		}
		if len(wk.Rules) > 0 || len(wk.Catalog) > 0 || len(wk.ReadPages) > 0 {
			block = prompts.RenderWorkingKnowledge(wk)
		}
	} else {
		changes := prompts.StandingRuleChanges{Left: h.Left}
		for _, r := range h.Rules {
			if old, ok := before.Rules[r.Page]; !ok {
				changes.Added = append(changes.Added, prompts.StandingRule{Rule: r.Text, Name: r.Name})
			} else if old.Rule != r.Text {
				changes.Changed = append(changes.Changed, prompts.StandingRule{Rule: r.Text, Name: r.Name})
			}
		}
		for _, page := range slices.Sorted(maps.Keys(before.Rules)) {
			old := before.Rules[page]
			if i := slices.IndexFunc(h.all, func(r engine.Rule) bool { return r.Page == page }); i < 0 {
				changes.Ended = append(changes.Ended, prompts.StandingRule{Rule: old.Rule, Name: old.Name})
			} else if _, kept := now.Rules[page]; !kept {
				now.Rules[page] = old // still in force, past this hand-out's budget
			}
		}
		if len(changes.Added)+len(changes.Changed)+len(changes.Ended) > 0 {
			block = prompts.RenderStandingRuleChanges(changes)
		} else if slices.Equal(now.Repos, before.Repos) && maps.Equal(now.Rules, before.Rules) {
			return "", nil
		}
	}
	return block, func() { d.record(ctx, key, generation, now) }
}

// Heard says whether key was told the rules.
func (d *Domain) Heard(ctx context.Context, key string) bool {
	if d == nil {
		return false
	}
	_, ok, _ := d.recall(ctx, key)
	return ok
}

// Repositories are those of the work key was told the rules of.
func (d *Domain) Repositories(ctx context.Context, key string) []string {
	if d == nil {
		return nil
	}
	h, _, _ := d.recall(ctx, key)
	return slices.Clone(h.Repos)
}

// Show is what todo_get adds for the main conversation under key about work at p: its rules not shown in this context.
func (d *Domain) Show(ctx context.Context, key string, p Place) string {
	h := d.RulesOnly(ctx, p)
	if len(h.Rules) == 0 {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	seen := d.shown[key]
	if seen == nil {
		seen = map[string]string{}
		d.shown[key] = seen
	}
	var fresh []engine.Rule
	for _, r := range h.Rules {
		if seen[r.Page] != r.Text {
			fresh = append(fresh, r)
			seen[r.Page] = r.Text
		}
	}
	if len(fresh) == 0 {
		return ""
	}
	return prompts.RenderRulesToCheck(listed(fresh))
}

// Forget marks the context of key as gone: its next message brings the rules of its work in full.
func (d *Domain) Forget(ctx context.Context, key string) {
	if d == nil {
		return
	}
	h, known, _ := d.recall(ctx, key)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lost[key]++
	delete(d.shown, key)
	if known {
		h.Lost, h.Rules = true, nil
		d.keep(ctx, key, h)
	}
}
