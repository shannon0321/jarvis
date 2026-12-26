package wiring

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/wiringstore"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// Kinds are the kinds of conversation a tools page can show, as the owner's tool policy names them.
var Kinds = []string{"main", "assistant", "scheduled", "supervisor", "worker", "guest"}

// kernelInvariants are what no configuration turns off: core control tools stay declared, what comes in from outside is
// untrusted, a change that gives more waits for the owner's card, and an update interrupts no work.
var kernelInvariants = []string{"floor_tools", "external_untrusted", "widening_needs_card", "hooks_end_turns", "updates_keep_work"}

// Query is what GET /api/v1/assistant/wiring asks for.
type Query struct {
	Section, List  string
	Kind, Role     string
	Phase, Search  string
	Source, Class  string
	Status, Cursor string
	Page, Limit    int
}

// check completes q with its defaults and refuses what names nothing.
func (q *Query) check() error {
	if q.Section == "" {
		q.Section = assistantwire.WiringTools
	}
	lists := map[string][]string{
		assistantwire.WiringTools: {assistantwire.WiringListSources, assistantwire.WiringListRoles, assistantwire.WiringListNodes,
			assistantwire.WiringListRepositories},
		assistantwire.WiringHooks: {assistantwire.WiringListHooks, assistantwire.WiringListNodes, assistantwire.WiringListRepositories},
		assistantwire.WiringInbox: {assistantwire.WiringListFlows, assistantwire.WiringListChannels, assistantwire.WiringListNodes,
			assistantwire.WiringListRepositories},
	}[q.Section]
	if lists == nil {
		return fmt.Errorf("%w: section is tools, hooks or inbox", ErrInvalid)
	}
	if q.List == "" {
		q.List = lists[0]
	}
	if !slices.Contains(lists, q.List) {
		return fmt.Errorf("%w: section %s has no list %q", ErrInvalid, q.Section, q.List)
	}
	if q.Kind == "" {
		q.Kind = "main"
	}
	if !slices.Contains(Kinds, q.Kind) {
		return fmt.Errorf("%w: kind is one of main, assistant, scheduled, supervisor, worker, guest", ErrInvalid)
	}
	if q.Phase == "" {
		q.Phase = phaseAll
	}
	if _, ok := phaseEvents[q.Phase]; !ok && q.Phase != phaseAll {
		return fmt.Errorf("%w: phase is all, tools, session, task, inbox or a2a", ErrInvalid)
	}
	switch q.Class {
	case "", ChatPlugins, Connectors, HTTPPush:
	default:
		return fmt.Errorf("%w: class is chat_plugins, connectors or http_push", ErrInvalid)
	}
	if q.Status != "" && q.Status != assistantwire.WiringInactive {
		return fmt.Errorf("%w: status is inactive", ErrInvalid)
	}
	if len(q.Search) > 120 || len(q.Source) > 160 || len(q.Cursor) > 512 || q.Page < 0 || q.Limit < 0 {
		return ErrInvalid
	}
	return nil
}

func (q Query) paging(filters ...string) pageQuery {
	return pageQuery{Inactive: q.Status == assistantwire.WiringInactive, Page: q.Page, Limit: q.Limit, Cursor: q.Cursor,
		Filters: append([]string{q.Section, q.Status}, filters...)}
}

// snapshot is what one read gathers, once.
type snapshot struct {
	kinds     map[string]KindCatalog
	policy    *db.ExtensionBrick
	sources   []db.ExtensionBrick
	hooks     []db.ExtensionBrick
	rules     []Rule
	computers []Computer
	facts     *wiringstore.InboxFacts
}

func (d *Domain) collect(ctx context.Context) (snapshot, error) {
	s := snapshot{kinds: map[string]KindCatalog{}}
	for _, kind := range Kinds {
		c, err := d.deps.Catalog.Kind(ctx, kind)
		if err != nil {
			return s, fmt.Errorf("%w: %s: %w", ErrUnavailable, kind, err)
		}
		s.kinds[kind] = c
	}
	if st := d.deps.Store(); st != nil {
		b, found, err := st.ExtensionBrick(ctx, db.BrickPolicy, "roles")
		if err != nil {
			return s, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if found {
			s.policy = &b
		}
		if s.sources, err = st.ExtensionBricks(ctx, db.BrickSource); err != nil {
			return s, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		if s.hooks, err = st.ExtensionBricks(ctx, db.BrickHook); err != nil {
			return s, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	}
	s.rules = d.declaredRules(ctx, s.hooks)
	if d.deps.Fleet != nil {
		s.computers = d.deps.Fleet.Computers(ctx)
	}
	if d.deps.Inbox != nil {
		if facts, err := d.deps.Inbox.Facts(ctx, d.deps.Clock.Now().Add(-flowWindow)); err != nil {
			d.deps.Logf("wiring: inbox: %v", err)
		} else {
			s.facts = &facts
		}
	}
	return s, nil
}

// declaredRules are every rule the manager can read, with the store's, by where they are declared, each place's in its
// own order: the order the hooks read them in.
func (d *Domain) declaredRules(ctx context.Context, bricks []db.ExtensionBrick) []Rule {
	rules, err := d.deps.Rules.Rules(ctx)
	if err != nil {
		d.deps.Logf("wiring: hook rules: %v", err)
	}
	rules = append(rules, storeRules(bricks)...)
	for i, r := range rules {
		rules[i].Disabled = r.Disabled || r.Config.Off() // switched off where it is declared
		// a rule says its own name and purpose, wherever it is declared
		if m := r.Config.Meta; m != nil {
			rules[i].Title, rules[i].Summary = cmp.Or(r.Title, clip(m.Title, 120)), cmp.Or(r.Summary, clip(m.Summary, 240))
			rules[i].Author = cmp.Or(r.Author, clip(m.Author, 40))
		}
	}
	slices.SortStableFunc(rules, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.Origin, b.Origin))
	})
	return rules
}

// allHooksPaused: the brake holds every user hook.
func (s snapshot) allHooksPaused() bool {
	b, ok := s.hookBrick(wiringstore.AllHooks)
	return ok && b.Paused
}

func (s snapshot) hookBrick(id string) (db.ExtensionBrick, bool) {
	i := slices.IndexFunc(s.hooks, func(b db.ExtensionBrick) bool { return b.ID == id })
	if i < 0 {
		return db.ExtensionBrick{}, false
	}
	return s.hooks[i], true
}

// Read is one section's page under the common header.
func (d *Domain) Read(ctx context.Context, q Query) (assistantwire.Wiring, error) {
	if err := q.check(); err != nil {
		return assistantwire.Wiring{}, err
	}
	s, err := d.collect(ctx)
	if err != nil {
		return assistantwire.Wiring{}, err
	}
	selected := s.kinds[q.Kind]
	if q.Role != "" && q.Role != selected.Role {
		return assistantwire.Wiring{}, fmt.Errorf("%w: kind %s has no role %q", ErrInvalid, q.Kind, q.Role)
	}
	out := d.header(s, selected)
	out.Section = q.Section
	switch q.Section {
	case assistantwire.WiringTools:
		d.toolsSection(&out, s, q)
	case assistantwire.WiringHooks:
		d.hooksSection(&out, s, q)
	case assistantwire.WiringInbox:
		if err := d.inboxSection(ctx, &out, s, q); err != nil {
			return assistantwire.Wiring{}, err
		}
	}
	switch q.List {
	case assistantwire.WiringListRoles:
		d.rolesList(&out, s, q)
	case assistantwire.WiringListNodes:
		d.nodesList(&out, s, q)
	case assistantwire.WiringListRepositories:
		// Counting the rules by repository may scan the store's checkout, which a read here never does.
		out.List = assistantwire.WiringList{Name: assistantwire.WiringListRepositories, Page: 1, TotalPages: 1}
	}
	return out, nil
}

// header is what every section says: what is configured, which brakes work, and what wants a look.
func (d *Domain) header(s snapshot, selected KindCatalog) assistantwire.Wiring {
	out := assistantwire.Wiring{
		PolicyRevision: selected.PolicyRevision, StartedAt: d.deps.Trace.startedAt(),
		Floor: floorOf(selected), KernelInvariants: kernelInvariants,
		Capabilities: assistantwire.WiringCapabilities{DryRun: true, InboxRetry: d.deps.InboxRetry},
		Exceptions:   []assistantwire.WiringAlertGroup{}, Launchers: []assistantwire.WiringLauncher{},
		Rules: assistantwire.WiringRules{Coverage: coverageUnobserved}, ConfigError: selected.ConfigError,
	}
	if d.deps.Store() != nil {
		out.Capabilities.GlobalHookPause, out.Capabilities.HookPauseScope = true, []string{"manager", "extensions"}
	}
	if selected.Launcher != "" {
		out.Launchers = append(out.Launchers, assistantwire.WiringLauncher{Name: selected.Launcher,
			Capability: "tool_list_refresh", CapabilityStatus: coverageUnobserved})
	}
	out.Nodes = nodeSummary(s.computers)
	if s.policy != nil {
		out.Policy = d.activation(*s.policy)
	}
	out.Revision, out.DeclarationRevision = revisions(s)
	d.alerts(&out, s)
	return out
}

func (d *Domain) activation(b db.ExtensionBrick) *assistantwire.WiringActivation {
	a := &assistantwire.WiringActivation{ActivationState: b.State(d.deps.CardLive(b.Kind, b.PendingCardID)), Paused: b.Paused}
	if b.Approved() {
		a.ActiveRevision = b.Revision
	}
	if b.PendingDigest != "" {
		a.PendingRevision = b.Revision + 1
	}
	return a
}

// alerts counts what wants a look and names where; nil is what nothing has evidence of.
func (d *Domain) alerts(out *assistantwire.Wiring, s snapshot) {
	add := func(kind string, n int, links ...assistantwire.WiringLink) {
		if n > 0 {
			if links == nil {
				links = []assistantwire.WiringLink{}
			}
			out.Exceptions = append(out.Exceptions, assistantwire.WiringAlertGroup{Kind: kind, Count: n, Links: links})
		}
	}
	section := func(id string) assistantwire.WiringLink { return assistantwire.WiringLink{Type: "section", ID: id} }
	a := &out.Alerts
	if d.deps.Store() != nil {
		awaiting, changed := 0, 0
		var trippedIDs []string
		for _, b := range s.hooks {
			if b.Paused && b.PausedBy == pausedByBreaker {
				trippedIDs = append(trippedIDs, b.ID)
			}
		}
		for _, r := range s.rules {
			if b, found := s.hookBrick(r.Config.ID); r.Tripped != "" && trippedWhy(r, b, found) != "" {
				trippedIDs = append(trippedIDs, r.Config.ID)
			}
		}
		slices.Sort(trippedIDs)
		var trippedLinks []assistantwire.WiringLink
		for _, id := range slices.Compact(trippedIDs) {
			trippedLinks = append(trippedLinks, assistantwire.WiringLink{Type: "brick", ID: rowID(hookRow, id)})
		}
		tripped := len(trippedLinks)
		for _, b := range slices.Concat(s.sources, s.hooks, policyBricks(s.policy)) {
			switch b.State(d.deps.CardLive(b.Kind, b.PendingCardID)) {
			case db.BrickAwaitingApproval:
				awaiting++
			case db.BrickDefinitionChanged:
				changed++
			}
		}
		if tripped > 0 { // no breaker reports here yet: none seen is not known to be none tripped
			a.TrippedHooks = &tripped
		}
		paused := s.allHooksPaused()
		a.AllHooksPaused, a.AwaitingApproval, a.DefinitionChanged = &paused, &awaiting, &changed
		if paused {
			add(assistantwire.WiringAlertPaused, 1, section(assistantwire.WiringHooks))
		}
		add(assistantwire.WiringAlertTripped, tripped, trippedLinks...)
		add(assistantwire.WiringAlertAwaiting, awaiting)
		add(assistantwire.WiringAlertChanged, changed)
	}
	if d.deps.Fleet != nil {
		offline := out.Nodes.Offline
		a.OfflineNodes = &offline
		links := []assistantwire.WiringLink{}
		for _, n := range out.Nodes.OfflineList {
			links = append(links, assistantwire.WiringLink{Type: "node", ID: n.ID})
		}
		add(assistantwire.WiringAlertOffline, offline, links...)
	}
	if s.facts != nil {
		n := 0
		for _, c := range s.facts.Open {
			if c.State == assistantwire.InboxDeliveryUncertain {
				n += c.Count
			}
		}
		a.UncertainInbox = &n
		add(assistantwire.WiringAlertUncertain, n, section(assistantwire.WiringInbox))
	}
	overflow := 0
	for _, kind := range Kinds {
		if s.kinds[kind].overflowing() {
			overflow++
		}
	}
	a.OverflowRoles = &overflow
	add(assistantwire.WiringAlertOverflow, overflow, section(assistantwire.WiringTools))
	if out.ConfigError != "" {
		add(assistantwire.WiringAlertConfig, 1, section(assistantwire.WiringTools))
	}
	down := 0
	for _, src := range s.kinds["main"].Sources {
		if sourceDown(src.Health) {
			down++
		}
	}
	add(assistantwire.WiringAlertSourceDown, down, section(assistantwire.WiringTools))
}

func policyBricks(b *db.ExtensionBrick) []db.ExtensionBrick {
	if b == nil {
		return nil
	}
	return []db.ExtensionBrick{*b}
}

// revisions name what is configured (the definitions, their pauses aside) and what is declared, so that neither moves
// with what only runs.
func revisions(s snapshot) (configuration, declarations string) {
	digest := func(v any) string {
		raw, _ := json.Marshal(v)
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:8])
	}
	var config []any
	for _, b := range slices.Concat(policyBricks(s.policy), s.sources, s.hooks) {
		config = append(config, []any{b.Kind, b.ID, b.Digest, b.PendingDigest, b.Revision})
	}
	for _, r := range s.rules {
		config = append(config, []any{r.From, r.Config})
	}
	for _, src := range s.kinds["main"].Sources {
		config = append(config, src.ID)
	}
	var declared []any
	for _, kind := range Kinds {
		for _, t := range s.kinds[kind].Tools {
			declared = append(declared, []any{kind, t.Name, t.Eager, t.Off, t.Asks, t.Bytes})
		}
	}
	return digest(config), digest(declared)
}

// floorOf are the tools no policy takes from a conversation of the catalog's kind.
func floorOf(c KindCatalog) []string {
	out := []string{}
	for _, t := range c.Tools {
		if t.Floor {
			out = append(out, t.Name)
		}
	}
	slices.Sort(out)
	return out
}

func nodeSummary(computers []Computer) assistantwire.WiringNodeSummary {
	out := assistantwire.WiringNodeSummary{Total: len(computers), OfflineList: []assistantwire.WiringNodeRef{}}
	for _, c := range computers {
		if c.Online {
			out.Online++
			continue
		}
		out.Offline++
		if len(out.OfflineList) < 3 {
			out.OfflineList = append(out.OfflineList, nodeRef(c))
		}
	}
	return out
}

func nodeRef(c Computer) assistantwire.WiringNodeRef {
	ref := assistantwire.WiringNodeRef{ID: c.ID, Name: c.Name}
	if !c.Online && !c.LastSeen.IsZero() {
		at := c.LastSeen.UTC()
		ref.LastObservedAt = &at
	}
	return ref
}

// rolesList pages what each kind of conversation declares.
func (d *Domain) rolesList(out *assistantwire.Wiring, s snapshot, q Query) {
	var rows []assistantwire.WiringRow
	for _, kind := range Kinds {
		c := s.kinds[kind]
		lazy := 0
		for _, t := range c.Tools {
			if !t.Off && !t.Eager {
				lazy++
			}
		}
		row := assistantwire.WiringRow{ID: rowID(roleRow, kind), Kind: "role", Title: kind, Enabled: true, State: "active",
			Partition: assistantwire.WiringRegular, EagerBytes: c.EagerBytes,
			WiringRoleFacts: &assistantwire.WiringRoleFacts{LazyCount: lazy, OverflowCount: len(c.Overflow)}}
		if c.overflowing() {
			row.State, row.ExceptionReason, row.Partition = "overflow", assistantwire.WiringAlertOverflow, assistantwire.WiringException
		}
		rows = append(rows, row)
	}
	page, list := paginate(assistantwire.WiringListRoles, rows, q.paging())
	split(&list, page)
	out.List = list
}

// nodesList pages the computers, the ones away first.
func (d *Domain) nodesList(out *assistantwire.Wiring, s snapshot, q Query) {
	var rows []assistantwire.WiringRow
	for _, c := range s.computers {
		row := assistantwire.WiringRow{ID: rowID(nodeRow, c.ID), Kind: "node", Title: c.Name, Enabled: true, State: "online",
			Partition: assistantwire.WiringRegular, Coverage: coverageObserved,
			WiringNodeFacts: &assistantwire.WiringNodeFacts{Online: c.Online}}
		if !c.Online {
			row.State, row.ExceptionReason, row.Partition = "offline", assistantwire.WiringAlertOffline, assistantwire.WiringException
			row.Coverage, row.LastObservedAt = coverageUnobserved, nodeRef(c).LastObservedAt
		}
		rows = append(rows, row)
	}
	page, list := paginate(assistantwire.WiringListNodes, rows, q.paging())
	split(&list, page)
	out.List = list
}

// pinnedOverflow are the tools the owner explicitly pinned up front (Override && Eager) that the budget still pushes
// behind persona_call, in the catalog's overflow order.
func (c KindCatalog) pinnedOverflow() []string {
	if len(c.Overflow) == 0 {
		return nil
	}
	pinned := make(map[string]bool, len(c.Tools))
	for _, t := range c.Tools {
		if t.Override && t.Eager && !t.Off {
			pinned[t.Name] = true
		}
	}
	var out []string
	for _, name := range c.Overflow {
		if pinned[name] {
			out = append(out, name)
		}
	}
	return out
}

// overflowing: tools the owner pinned up front are being kept back now, by the launcher the kind runs on.
func (c KindCatalog) overflowing() bool { return c.BudgetApplies && len(c.pinnedOverflow()) > 0 }

// budget is the tightest cap on what a conversation declares up front, of the runtimes Persona knows: Antigravity's.
const budget = toolpriority.AgyDeclareBytes

const (
	coverageObserved   = "observed"
	coveragePartial    = "partial"
	coverageUnobserved = "unobserved"

	pausedByOwner   = "owner"
	pausedByBreaker = "breaker"
)
