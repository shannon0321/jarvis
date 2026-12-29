package wiring

import (
	"encoding/json"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/builtinmcp"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// overflowNames is how many of the owner-pinned up-front tool names a cap keeps behind persona_call the role summary shows.
const overflowNames = 10

// toolsSection is the selected kind's budget and one page of where its tools come from.
func (d *Domain) toolsSection(out *assistantwire.Wiring, s snapshot, q Query) {
	c := s.kinds[q.Kind]
	rows := d.sourceRows(s, q.Kind)
	page, list := paginate(assistantwire.WiringListSources, rows, q.paging(q.Kind))
	out.List = list
	if q.List != assistantwire.WiringListSources {
		page = []assistantwire.WiringRow{}
	}
	lazy := 0
	for _, t := range c.Tools {
		if !t.Off && !t.Eager {
			lazy++
		}
	}
	pinned := c.pinnedOverflow()
	overflow := pinned[:min(len(pinned), overflowNames)]
	if overflow == nil {
		overflow = []string{}
	}
	role := assistantwire.WiringRole{Kind: q.Kind, Role: c.Role, Launcher: c.Launcher, Scope: "discovery",
		EagerBytes: c.EagerBytes, LazyCount: lazy, BudgetBytes: budget, BudgetKind: "agy_declarations",
		BudgetApplies: c.BudgetApplies, Overflow: overflow, OverflowCount: len(c.Overflow), TokenStatus: coverageUnobserved,
		ServerSummaries: page}
	options := make([]assistantwire.WiringRoleOption, len(Kinds))
	for i, kind := range Kinds {
		options[i] = assistantwire.WiringRoleOption{Kind: kind}
	}
	out.Tools = &assistantwire.WiringToolSection{Kind: q.Kind, Role: c.Role, RoleOptions: options,
		Roles: []assistantwire.WiringRole{role}}
}

// sourceRows are every source that gives the kind a tool, is down, is configured, or is a disabled machine extension.
func (d *Domain) sourceRows(s snapshot, kind string) []assistantwire.WiringRow {
	c := s.kinds[kind]
	facts := map[string]*assistantwire.WiringSourceFacts{}
	bytes := map[string]int{}
	of := func(id string) *assistantwire.WiringSourceFacts {
		f := facts[id]
		if f == nil {
			f = &assistantwire.WiringSourceFacts{ServerID: id}
			facts[id] = f
		}
		return f
	}
	of(PersonaSource)
	for _, t := range c.Tools {
		f := of(t.Source)
		switch {
		case t.Off:
			f.Off++
		case t.Eager:
			f.Eager++
			bytes[t.Source] += t.Bytes
		default:
			f.Lazy++
		}
		if t.Asks && !t.Off {
			f.Ask++
		}
		if t.Override {
			f.Overrides++
		}
	}
	sources := map[string]Source{PersonaSource: {ID: PersonaSource, Name: "Persona", Transport: "builtin", RunOn: "manager",
		Origin: "builtin", Health: "ready", Coverage: coverageObserved}}
	for _, src := range c.Sources {
		sources[src.ID] = src
	}
	machineSources := map[string]assistantwire.MCPSourceMachines{}
	if reader, ok := d.deps.Catalog.(interface {
		WiringMachineSources() map[string]assistantwire.MCPSourceMachines
	}); ok {
		machineSources = reader.WiringMachineSources()
	}
	sources[builtinmcp.Android] = androidSource()
	type configuredSource struct {
		brick     managerstore.ExtensionBrick
		placement assistantwire.MCPSourceMachines
	}
	bricks := map[string]configuredSource{}
	for _, b := range s.sources {
		src, placement := brickSource(b)
		bricks[b.ID] = configuredSource{b, placement}
		sources[b.ID] = src
	}
	var rows []assistantwire.WiringRow
	for id, src := range sources {
		f := facts[id]
		_, configured := bricks[id]
		disabledExtension := src.Disabled && src.Transport == "extension"
		builtin := id == builtinmcp.Android && src.Origin == "builtin"
		if f == nil && !configured && !builtin && !disabledExtension && !sourceDown(src.Health) {
			continue
		}
		if f == nil {
			f = &assistantwire.WiringSourceFacts{ServerID: id}
		}
		f.Transport, f.RunOn, f.Health = src.Transport, src.RunOn, src.Health
		if placement, ok := machineSources[id]; ok {
			f.Machines, f.MachineScope, f.ConfigurableByMachine = placement.IDs(), placement.Scope(), true
		}
		if builtin {
			f.MachineScope, f.ConfigurableByMachine = assistantwire.MCPSourceMachine, true
		}
		row := assistantwire.WiringRow{ID: rowID(sourceRow, id), Kind: "tool_source", Title: src.Name, Name: src.Name,
			Enabled: !src.Disabled, State: src.Health, Origin: src.Origin, Coverage: src.Coverage, LastObservedAt: src.LastObservedAt,
			EagerBytes: bytes[id], Partition: assistantwire.WiringRegular, WiringSourceFacts: f}
		switch {
		case sourceDown(src.Health):
			row.Partition, row.ExceptionReason = assistantwire.WiringException, assistantwire.WiringAlertSourceDown
		case src.Disabled:
			row.Partition = assistantwire.WiringInactive
		}
		if b, ok := bricks[id]; ok {
			f.Machines, f.MachineScope = b.placement.IDs(), b.placement.Scope()
			d.applyBrick(&row, b.brick)
			f.SecretIsolated = b.brick.SealedEnv != "" || b.brick.SealedHeaders != ""
			row.Pausable = !builtin || len(f.Machines) > 0
		}
		rows = append(rows, row)
	}
	return rows
}

// applyBrick puts a configured definition's activation and pause on its row.
func (d *Domain) applyBrick(row *assistantwire.WiringRow, b managerstore.ExtensionBrick) {
	a := d.activation(b)
	row.ActivationState, row.ActiveRevision, row.PendingRevision = a.ActivationState, a.ActiveRevision, a.PendingRevision
	row.Paused = b.Paused
	switch {
	case b.Paused && b.PausedBy == pausedByBreaker:
		row.State, row.ExceptionReason, row.Partition = "tripped", assistantwire.WiringAlertTripped, assistantwire.WiringException
	case a.ActivationState == managerstore.BrickAwaitingApproval:
		row.State, row.ExceptionReason, row.Partition = managerstore.BrickAwaitingApproval, assistantwire.WiringAlertAwaiting, assistantwire.WiringException
	case a.ActivationState == managerstore.BrickDefinitionChanged:
		row.State, row.ExceptionReason, row.Partition = managerstore.BrickDefinitionChanged, assistantwire.WiringAlertChanged, assistantwire.WiringException
	case b.Paused:
		row.State = "paused"
	}
}

func androidSource() Source {
	return Source{ID: builtinmcp.Android, Name: builtinmcp.AndroidName, RunOn: "computers", Origin: "builtin",
		Transport: "builtin", Health: "disabled", Coverage: coverageObserved, Disabled: true}
}

// brickSource is what a source definition says of itself; nothing runs it here yet, so its health is unobserved.
func brickSource(b managerstore.ExtensionBrick) (Source, assistantwire.MCPSourceMachines) {
	body := b.Body
	if body == "" {
		body = b.PendingBody
	}
	var def struct {
		assistantwire.MCPSourceMachines
		Transport string `json:"transport"`
		Meta      struct {
			Title  string `json:"title"`
			Author string `json:"author"`
		} `json:"meta"`
	}
	_ = json.Unmarshal([]byte(body), &def)
	src := Source{ID: b.ID, Name: clip(def.Meta.Title, 80), Transport: def.Transport, RunOn: "manager", Origin: "store",
		Health: coverageUnobserved, Coverage: coverageUnobserved}
	if len(def.IDs()) > 0 {
		src.RunOn = "computers"
	}
	if b.ID == builtinmcp.Android && def.Transport == "builtin" {
		src = androidSource()
		def.MachineScope = assistantwire.MCPSourceMachine
		if b.Approved() && len(def.IDs()) > 0 {
			src.Disabled, src.Health, src.Coverage = false, coverageUnobserved, coverageUnobserved
		}
	}
	if src.Name == "" {
		src.Name = b.ID
	}
	return src, def.MCPSourceMachines
}

// sourceDown: a source in this health gives nothing until it is looked at.
func sourceDown(health string) bool {
	switch health {
	case "error", "unauthenticated", "limited", "tripped":
		return true
	}
	return false
}

// detailPage is how many tools one page of a source's detail has.
const detailPage = 20

// sourceTools are a source's tools in one kind: what the floor, the kind or the owner declare, ask about or turn off,
// and with lazy all the others too, a page at a time.
func sourceTools(c KindCatalog, id string, lazy bool, kind string, page int) *assistantwire.WiringSourceTools {
	var shown []assistantwire.WiringTool
	folded := 0
	for _, t := range c.Tools {
		if t.Source != id {
			continue
		}
		plain := !t.Eager && !t.Off && !t.Asks && !t.Override && !t.Floor
		if plain && !lazy {
			folded++
			continue
		}
		w := assistantwire.WiringTool{Name: t.Name, Exposure: "lazy", Approval: "allow", Floor: t.Floor, Override: t.Override,
			Overflow: t.Eager && !t.Off && slices.Contains(c.Overflow, t.Name), Bytes: t.Bytes}
		switch {
		case t.Off:
			w.Exposure = "off"
		case t.Eager:
			w.Exposure = "eager"
		}
		if t.Asks {
			w.Approval = "ask"
		}
		shown = append(shown, w)
	}
	rank := func(w assistantwire.WiringTool) int {
		switch {
		case w.Floor:
			return 0
		case w.Overflow && w.Override && w.Exposure == "eager":
			return 1
		case w.Exposure == "eager":
			return 2
		case w.Exposure == "off":
			return 4
		}
		return 3
	}
	slices.SortStableFunc(shown, func(a, b assistantwire.WiringTool) int { return rank(a) - rank(b) })
	out := &assistantwire.WiringSourceTools{Kind: kind, Total: len(shown), FoldedLazyCount: folded,
		TotalPages: max(1, (len(shown)+detailPage-1)/detailPage)}
	out.Page = min(out.TotalPages, max(1, page))
	start := (out.Page - 1) * detailPage
	out.Items = shown[start:min(len(shown), start+detailPage)]
	if out.Items == nil {
		out.Items = []assistantwire.WiringTool{}
	}
	return out
}
