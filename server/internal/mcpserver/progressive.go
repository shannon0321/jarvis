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
	gateway  *declaration // Antigravity's persona_call as first declared (agyDeclarations)
}

const (
	claudeAlwaysLoad = "anthropic/alwaysLoad"
	agyAlwaysLoad    = "antigravity/alwaysLoad"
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

func progressiveDeclaration() declaration {
	tool := prompts.Tool(prompts.PersonaCall)
	return declaration{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema,
		Meta: map[string]bool{claudeAlwaysLoad: true}}
}

func (c *progressiveCatalog) declarations(s toolSnapshot, agy bool) ([]declaration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.project(s, agy)
}

func (c *progressiveCatalog) project(s toolSnapshot, agy bool) ([]declaration, bool) {
	tools := make([]declaration, 0, len(s.Tools)+1)
	lazy := false
	for _, tool := range s.Tools {
		if tool.deferred {
			lazy = true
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
		declared, exposed := agyDeclarations(tools, s.Progressive || lazy, s.Ordered, c.gateway)
		if exposed && c.gateway == nil {
			gateway := declared[len(declared)-1]
			c.gateway = &gateway
		}
		return declared, exposed
	}
	if lazy {
		return append(tools, progressiveDeclaration()), true
	}
	return tools, false
}

type progressiveRequest struct {
	Query     string          `json:"query"`
	Cursor    string          `json:"cursor"`
	Load      []string        `json:"load"`
	Name      string          `json:"name"`
	Describe  bool            `json:"describe"`
	Arguments json.RawMessage `json:"arguments"`
}

func (c *progressiveCatalog) call(ctx context.Context, args json.RawMessage, agy bool) (any, *rpcError) {
	var p progressiveRequest
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		message := err.Error()
		if strings.HasPrefix(message, "json: unknown field ") {
			// Most often the named tool's own parameters sent beside name. Decoding goes on past them, so name is set.
			name := cmp.Or(strings.TrimSpace(p.Name), "<tool>")
			message += `; the named tool's parameters go inside arguments: {"name":` + strconv.Quote(name) + `,"arguments":{...}}`
		}
		return nil, &rpcError{Code: -32602, Message: message}
	}
	p.Name = compat.MCPCallToolName(strings.TrimSpace(p.Name))
	load := len(p.Load) > 0 // structured output sends an unused load as []
	if (p.Name != "" || load) && (p.Query != "" || p.Cursor != "") ||
		load && p.Name != "" || (p.Describe || p.Arguments != nil) && p.Name == "" ||
		p.Describe && p.Arguments != nil {
		return nil, &rpcError{Code: -32602, Message: "Use one operation: list or search, load exact names, describe a name, or call a name with arguments."}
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
	if p.Describe {
		return catalogResult(tool.definition(), false), nil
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
	if agy {
		return catalogResult(struct {
			Tools    []declaration `json:"tools"`
			Unknown  []string      `json:"unknown,omitempty"`
			Disabled []string      `json:"disabled,omitempty"`
		}{Tools: definitions, Unknown: unknown, Disabled: disabled}, len(loaded) == 0)
	}
	var messages []string
	if len(loaded) != 0 {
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
		messages = append(messages, "Loaded: "+strings.Join(loaded, ", ")+". Call them directly.")
	}
	if len(unknown) != 0 {
		messages = append(messages, "Unknown tools: "+strings.Join(unknown, ", ")+".")
	}
	for _, refusal := range disabled {
		messages = append(messages, refusal+".")
	}
	return toolResult(proto.TextResult(strings.Join(messages, " "), len(loaded) == 0))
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
	// Available names every tool of the caller's role when a search matches none, so it can still load one.
	Available []string `json:"available,omitempty"`
}

func progressivePage(s toolSnapshot, declared []declaration, query, cursor string) map[string]any {
	loaded := make(map[string]bool, len(declared))
	for _, tool := range declared {
		loaded[tool.Name] = true
	}
	keywords := strings.Fields(strings.ToLower(query))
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
		if hit.found > 0 || len(keywords) == 0 {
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
			return toolResult(proto.TextResult("Invalid tool catalog cursor. Start from the first page.", true))
		}
		start = offset
	}
	page := catalogPage{Tools: []catalogEntry{}}
	if len(keywords) == 0 && cursor == "" && jsonBytes(catalogPage{Tools: matches}) > catalogPageBytes {
		page.Sources, page.Hint = catalogSources(s.Tools), prompts.RenderCatalogSources()
		return catalogResult(page, false)
	}
	end, size := start, jsonBytes(catalogPage{Tools: []catalogEntry{}, NextCursor: strconv.Itoa(len(matches))})
	for ; end < len(matches); end++ {
		size += jsonBytes(matches[end]) + 1
		if size > catalogPageBytes && end > start {
			break
		}
	}
	page.Tools = matches[start:end]
	if end < len(matches) {
		page.NextCursor = strconv.Itoa(end)
	}
	if len(keywords) != 0 && len(matches) == 0 {
		for _, tool := range s.Tools {
			page.Available = append(page.Available, tool.Name)
		}
		if jsonBytes(page.Available) > catalogPageBytes {
			page.Available, page.Sources, page.Hint = nil, catalogSources(s.Tools), prompts.RenderCatalogSources()
		}
	}
	return catalogResult(page, false)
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
