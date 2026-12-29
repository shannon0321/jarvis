package mcpserver

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Selections belong to one MCP connection. The current node snapshot still
// decides which tools that connection can discover and call.
type progressiveCatalog struct {
	mu       sync.Mutex
	selected map[string]bool
	notify   func()
}

const (
	claudeAlwaysLoad     = "anthropic/alwaysLoad"
	agyAlwaysLoad        = "antigravity/alwaysLoad"
	maxDeferredHintBytes = 460
)

// declaration is one tool as tools/list sends it, its fields in the order of their wire names. rank places it, 1
// first and 0 after every ranked tool; deferred keeps it behind persona_call. Neither is sent.
type declaration struct {
	Meta        map[string]bool `json:"_meta,omitempty"`
	Description string          `json:"description"`
	InputSchema any             `json:"inputSchema"`
	Name        string          `json:"name"`
	rank        int
	deferred    bool
}

// definition is the tool alone, as persona_call describes it.
func (d declaration) definition() declaration {
	return declaration{Name: d.Name, Description: d.Description, InputSchema: d.InputSchema}
}

func (d declaration) order() int {
	if d.rank == 0 {
		return math.MaxInt
	}
	return d.rank
}

// PersonaCallDeclaration describes the gateway and indexes the session's deferred tools.
func PersonaCallDeclaration(deferredNames []string) proto.Tool {
	tool := prompts.Tool(prompts.PersonaCall)
	return proto.Tool{Name: tool.Name, InputSchema: tool.InputSchema,
		Description: personaCallDescription(tool.Description, formatDeferredEntries(deferredNames, nil))}
}

func personaCallDescription(base string, entries []string) string {
	if len(entries) == 0 {
		return base
	}
	return prompts.RenderAgyDeferred(prompts.AgyDeferred{Description: base, Names: entries})
}

func progressiveDeclaration(tool proto.Tool) declaration {
	return declaration{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema,
		Meta: map[string]bool{claudeAlwaysLoad: true}}
}

func formatDeferredEntries(deferred, overflow []string) []string {
	const sep = ", "
	names := make(map[string]bool, len(deferred)+len(overflow))
	for _, name := range deferred {
		names[name] = false
	}
	for _, name := range overflow {
		names[name] = true
	}
	type entry struct {
		text, folded string
		hasOverflow  bool
	}
	var entries []entry
	size := -len(sep)
	for sorted := slices.Sorted(maps.Keys(names)); len(sorted) > 0; {
		name := sorted[0]
		prefix, _, group := strings.Cut(name, "_")
		prefix += "_"
		n := 1
		for group && n < len(sorted) && strings.HasPrefix(sorted[n], prefix) {
			n++
		}
		e := entry{text: name, hasOverflow: slices.ContainsFunc(sorted[:n], func(name string) bool { return names[name] })}
		if n > 1 {
			e.folded = prefix + "* (" + strconv.Itoa(n) + ")"
			e.text = e.folded
			if n <= 6 {
				suffixes := make([]string, n)
				for i, name := range sorted[:n] {
					suffixes[i] = strings.TrimPrefix(name, prefix)
				}
				e.text = prefix + "{" + strings.Join(suffixes, ",") + "}"
			}
		}
		entries = append(entries, e)
		size += len(e.text) + len(sep)
		sorted = sorted[n:]
	}
	if size > maxDeferredHintBytes {
		var fold []int
		for i, e := range entries {
			if !e.hasOverflow && e.folded != "" && len(e.folded) < len(e.text) {
				fold = append(fold, i)
			}
		}
		saving := func(i int) int { return len(entries[i].text) - len(entries[i].folded) }
		slices.SortStableFunc(fold, func(a, b int) int { return cmp.Compare(saving(b), saving(a)) })
		for _, i := range fold {
			size -= saving(i)
			entries[i].text = entries[i].folded
			if size <= maxDeferredHintBytes {
				break
			}
		}
	}
	if size > maxDeferredHintBytes {
		slices.SortStableFunc(entries, func(a, b entry) int {
			if a.hasOverflow == b.hasOverflow {
				return 0
			}
			if a.hasOverflow {
				return -1
			}
			return 1
		})
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.text)
	}
	if size <= maxDeferredHintBytes {
		return out
	}
	for keep := len(out) - 1; ; keep-- {
		size -= len(out[keep]) + len(sep)
		more := "+" + strconv.Itoa(len(out)-keep) + " more"
		if size+len(sep)+len(more) <= maxDeferredHintBytes {
			return append(out[:keep], more)
		}
	}
}

func (c *progressiveCatalog) declarations(s toolSnapshot, agy bool) ([]declaration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.project(s, agy)
}

func (c *progressiveCatalog) project(s toolSnapshot, agy bool) ([]declaration, bool) {
	tools := make([]declaration, 0, len(s.Tools)+1)
	var deferred []string
	for _, tool := range s.Tools {
		if tool.deferred {
			deferred = append(deferred, tool.Name)
			if agy || !c.selected[tool.Name] {
				continue
			}
			// Claude also loads the selected schema into the model's context.
			tool.Meta = map[string]bool{claudeAlwaysLoad: true}
		}
		tools = append(tools, tool)
	}
	// In the Manager's order; ties keep the order they came in.
	slices.SortStableFunc(tools, func(a, b declaration) int { return cmp.Compare(a.order(), b.order()) })
	if agy {
		return agyDeclarations(tools, s.Progressive || len(deferred) > 0, s.Ordered, deferred)
	}
	if len(deferred) > 0 {
		return append(tools, progressiveDeclaration(PersonaCallDeclaration(deferred))), true
	}
	return tools, false
}

type progressiveRequest struct {
	Query     string          `json:"query"`
	Cursor    string          `json:"cursor"`
	Load      []string        `json:"load"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (c *progressiveCatalog) call(ctx context.Context, args json.RawMessage, agy bool) (any, *rpcError) {
	var p progressiveRequest
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		message := err.Error()
		if strings.HasPrefix(message, "json: unknown field ") {
			name := cmp.Or(strings.TrimSpace(p.Name), "<tool>")
			if strings.Contains(message, `"describe"`) {
				message += `; use tool_info {"name":` + strconv.Quote(name) + `} to inspect a tool's schema and documentation`
			} else {
				// Most often the named tool's own parameters sent beside name. Decoding goes on past them, so name is set.
				message += `; the named tool's parameters go inside arguments: {"name":` + strconv.Quote(name) + `,"arguments":{...}}`
			}
		}
		return nil, &rpcError{Code: -32602, Message: message}
	}
	p.Name = compat.MCPCallToolName(strings.TrimSpace(p.Name))
	load := len(p.Load) > 0 // structured output sends an unused load as []
	if (p.Name != "" || load) && (p.Query != "" || p.Cursor != "") ||
		load && p.Name != "" || p.Arguments != nil && p.Name == "" {
		return nil, &rpcError{Code: -32602, Message: "Use one operation: list or search, load exact names, or call a name with arguments."}
	}
	listCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	s, err := listTools(listCtx)
	cancel()
	if err != nil {
		return toolResult(proto.TextResult(err.Error(), true)), nil
	}
	declared, exposed := c.declarations(s, agy)
	if !exposed {
		return toolResult(proto.TextResult("persona_call is unavailable in this session.", true)), nil
	}
	if load {
		return c.load(s, p.Load, agy), nil
	}
	if p.Name == "" {
		return progressivePage(s, declared, p.Query, p.Cursor), nil
	}
	tool := findTool(s, p.Name)
	if tool == nil {
		if slices.Contains(s.Disabled, p.Name) {
			return toolResult(proto.TextResult(disabledByOwner(p.Name), true)), nil
		}
		return toolResult(proto.TextResult("This tool is unavailable in the current session: "+p.Name, true)), nil
	}
	if err := checkCallParams(&p.Name, &p.Arguments); err != nil {
		return nil, err
	}
	return callTool(ctx, p.Name, p.Arguments), nil
}

// disabledByOwner is the Manager's refusal of a tool the owner's tool policy keeps from a conversation, said here for a
// name its list does not carry.
func disabledByOwner(name string) string { return name + " is disabled by the owner's tool policy" }

func findTool(s toolSnapshot, name string) *declaration {
	if i := slices.IndexFunc(s.Tools, func(t declaration) bool { return t.Name == name }); i >= 0 {
		return &s.Tools[i]
	}
	return nil
}

func (c *progressiveCatalog) load(s toolSnapshot, names []string, agy bool) map[string]any {
	definitions := make([]declaration, 0, len(names))
	var loaded, unknown, selected, disabled []string
	seen := make(map[string]bool)
	for _, name := range names {
		name = compat.MCPCallToolName(name)
		if seen[name] {
			continue
		}
		seen[name] = true
		if tool := findTool(s, name); tool != nil {
			loaded = append(loaded, name)
			definitions = append(definitions, tool.definition())
			if tool.deferred {
				selected = append(selected, name)
			}
		} else if slices.Contains(s.Disabled, name) {
			disabled = append(disabled, disabledByOwner(name))
		} else {
			unknown = append(unknown, name)
		}
	}
	if !agy && len(selected) != 0 {
		changed := false
		c.mu.Lock()
		if c.selected == nil {
			c.selected = make(map[string]bool)
		}
		for _, name := range selected {
			changed = changed || !c.selected[name]
			c.selected[name] = true
		}
		c.mu.Unlock()
		if changed && c.notify != nil {
			c.notify()
		}
	}
	callHint := ""
	if len(loaded) != 0 {
		callHint = `persona_call {"name":"<tool>","arguments":{...}}`
	}
	return catalogResult(struct {
		Tools    []declaration `json:"tools"`
		Call     string        `json:"call,omitempty"`
		Unknown  []string      `json:"unknown,omitempty"`
		Disabled []string      `json:"disabled,omitempty"`
	}{Tools: definitions, Call: callHint, Unknown: unknown, Disabled: disabled}, len(loaded) == 0)
}

// catalogPageBytes bounds a page of persona_call's listing, as JSON.
const catalogPageBytes = 8 << 10

type catalogEntry struct {
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Loaded  bool   `json:"loaded"`
}

// catalogSource is where tools come from, the part of their names before the first "_", with how many it has.
type catalogSource struct {
	Source string `json:"source"`
	Tools  int    `json:"tools"`
}

type catalogPage struct {
	Tools      []catalogEntry `json:"tools"`
	NextCursor string         `json:"next_cursor,omitempty"`
	// Sources stands for a listing of everything, or the names of everything, too long for one page.
	Sources []catalogSource `json:"sources,omitempty"`
	Hint    string          `json:"hint,omitempty"`
	// Available names every tool of the caller's role for an unfiltered listing or a search with no matches.
	Available []string `json:"available,omitempty"`
}

func progressivePage(s toolSnapshot, declared []declaration, query, cursor string) map[string]any {
	const invalidCursor = "Invalid tool catalog cursor. Start from the first page."
	keywords := strings.Fields(strings.ToLower(query))
	if len(keywords) == 0 {
		if cursor != "" {
			return toolResult(proto.TextResult(invalidCursor, true))
		}
		return catalogNames(s.Tools)
	}
	loaded := make(map[string]bool, len(declared))
	for _, tool := range declared {
		loaded[tool.Name] = true
	}
	type match struct {
		catalogEntry
		found, inName int // how many keywords the tool has, and how many of them in its name
	}
	hits := make([]match, 0, len(s.Tools))
	for _, tool := range s.Tools {
		sentence := firstSentence(tool.Description)
		hit := match{catalogEntry: catalogEntry{Name: tool.Name, Summary: toolSummary(sentence), Loaded: loaded[tool.Name]}}
		for _, word := range keywords {
			if strings.Contains(strings.ToLower(tool.Name), word) {
				hit.found, hit.inName = hit.found+1, hit.inName+1
			} else if strings.Contains(strings.ToLower(sentence), word) {
				hit.found++
			}
		}
		if hit.found > 0 {
			hits = append(hits, hit)
		}
	}
	// The tools with every keyword come first, in catalog order; those with some follow, the closest first.
	slices.SortStableFunc(hits, func(a, b match) int {
		if a.found == b.found && a.found == len(keywords) {
			return 0
		}
		return cmp.Or(cmp.Compare(b.found, a.found), cmp.Compare(b.inName, a.inName))
	})
	matches := make([]catalogEntry, 0, len(hits))
	for _, hit := range hits {
		matches = append(matches, hit.catalogEntry)
	}
	start := 0
	if cursor != "" {
		offset, err := strconv.Atoi(cursor)
		if err != nil || offset < 0 || offset > len(matches) {
			return toolResult(proto.TextResult(invalidCursor, true))
		}
		start = offset
	}
	if len(matches) == 0 {
		return catalogNames(s.Tools)
	}
	end, size := start, jsonBytes(catalogPage{Tools: []catalogEntry{}, NextCursor: strconv.Itoa(len(matches))})
	for ; end < len(matches); end++ {
		size += jsonBytes(matches[end]) + 1
		if size > catalogPageBytes && end > start {
			break
		}
	}
	page := catalogPage{Tools: matches[start:end]}
	if end < len(matches) {
		page.NextCursor = strconv.Itoa(end)
	}
	return catalogResult(page, false)
}

func catalogNames(tools []declaration) map[string]any {
	page := catalogPage{Tools: []catalogEntry{}, Available: foldCatalogNames(toolNames(tools))}
	if jsonBytes(page) > catalogPageBytes {
		page.Available, page.Sources, page.Hint = nil, catalogSources(tools), prompts.RenderCatalogSources()
	}
	return catalogResult(page, false)
}

// foldCatalogNames collapses large built-in tool families (such as android_*) in persona_call {} listings just like
// PersonaCallDeclaration's description does, while keeping search queries matching every individual tool.
func foldCatalogNames(names []string) []string {
	androidCount := 0
	for _, name := range names {
		if strings.HasPrefix(name, "android_") {
			androidCount++
		}
	}
	if androidCount <= 6 {
		return names
	}
	out := make([]string, 0, len(names)-androidCount+1)
	folded := false
	for _, name := range names {
		if strings.HasPrefix(name, "android_") {
			if !folded {
				out = append(out, "android_* ("+strconv.Itoa(androidCount)+")")
				folded = true
			}
			continue
		}
		out = append(out, name)
	}
	return out
}

func toolNames(tools []declaration) []string {
	names := make([]string, len(tools))
	for i, tool := range tools {
		names[i] = tool.Name
	}
	return names
}

func catalogSources(tools []declaration) []catalogSource {
	count := map[string]int{}
	for _, tool := range tools {
		source, _, _ := strings.Cut(tool.Name, "_")
		count[source]++
	}
	out := make([]catalogSource, 0, len(count))
	for _, source := range slices.Sorted(maps.Keys(count)) {
		out = append(out, catalogSource{Source: source, Tools: count[source]})
	}
	return out
}

// jsonBytes is the size of value as catalogResult sends it.
func jsonBytes(value any) int {
	body, _ := json.Marshal(value)
	return len(body)
}

// summaryRunes bounds a catalog entry's summary, whatever harness reads the catalog; the search still reads the whole
// first sentence, so a short summary loses no match.
const summaryRunes = 40

// toolSummary is a catalog entry's summary: the description's first sentence, cut to its first clause or its words
// within summaryRunes.
func toolSummary(sentence string) string {
	s := []rune(sentence)
	if len(s) <= summaryRunes {
		return sentence
	}
	cut := 0
	for i, c := range s[:summaryRunes] {
		if strings.ContainsRune(":;,(—，：；（", c) && i >= 12 {
			return strings.TrimSpace(string(s[:i]))
		}
		if c == ' ' {
			cut = i
		}
	}
	if cut == 0 {
		cut = summaryRunes - 1
	}
	return strings.TrimRight(string(s[:cut]), " ,") + "…"
}

// firstSentence is the description's first sentence, on one line; an abbreviation does not end it.
func firstSentence(description string) string {
	line := strings.Join(strings.Fields(description), " ")
	start := 0
	for i, char := range line {
		if char == ' ' {
			start = i + 1
		}
		if !strings.ContainsRune(".!?", char) || i+1 < len(line) && line[i+1] != ' ' {
			continue
		}
		word := strings.TrimLeft(strings.ToLower(line[start:i+1]), "([{\"'")
		switch word {
		case "e.g.", "i.e.", "cf.", "vs.", "mr.", "mrs.", "ms.", "dr.", "prof.":
			continue
		}
		return line[:i+1]
	}
	return line
}

func catalogResult(value any, isError bool) map[string]any {
	body, err := json.Marshal(value)
	if err != nil {
		return toolResult(proto.TextResult(err.Error(), true))
	}
	return toolResult(proto.TextResult(string(body), isError))
}
