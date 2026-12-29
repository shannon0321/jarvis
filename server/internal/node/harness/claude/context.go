package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"path"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/claudeplugin"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var overviewControlVersion = [3]int{2, 1, 330}

type contextInventory struct {
	count int64
	names []string
}

func (i *contextInventory) add(name string) {
	i.count++
	// Keep the live snapshot small even when a server registers hundreds of tools.
	if len(i.names) < 50 && name != "" {
		i.names = append(i.names, name)
	}
}

// ContextUsage is Claude Code's own summary of its context. Used is exact between replies; while one is under way it is
// an estimate, and the reply's own usage the count.
type ContextUsage struct {
	Used             *int64 `json:"totalTokens"`
	RawWindow        int64  `json:"rawMaxTokens"`
	Window           int64  `json:"maxTokens"`
	CompactAt        int64  `json:"autoCompactThreshold"`
	CompactionActive *bool  `json:"isAutoCompactEnabled"`
	MCPTools         []struct {
		Name   string `json:"name"`
		Loaded *bool  `json:"isLoaded"`
	} `json:"mcpTools"`
	MemoryFiles []struct {
		Path string `json:"path"`
		Type string `json:"type"`
	} `json:"memoryFiles"`
	Skills *struct {
		Included    int64 `json:"includedSkills"`
		Frontmatter []struct {
			Name string `json:"name"`
		} `json:"skillFrontmatter"`
	} `json:"skills"`
	Categories []struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Tokens int64  `json:"tokens"`
	} `json:"categories"`
}

func (u ContextUsage) apply(t *proto.ContextTelemetry) {
	if u.Window > 0 {
		t.ContextWindow = u.Window
	}
	t.CompactThresholdTokens = 0
	if u.CompactionActive != nil && *u.CompactionActive {
		t.CompactThresholdTokens = u.CompactAt
	}
	inventory := map[string]*contextInventory{
		"mcp_tools": {}, "mcp_tools_deferred": {}, "memory_files": {}, "skills": {},
	}
	for _, tool := range u.MCPTools {
		category := "mcp_tools"
		if tool.Loaded != nil && !*tool.Loaded {
			category = "mcp_tools_deferred"
		}
		inventory[category].add(tool.Name)
	}
	for _, file := range u.MemoryFiles {
		inventory["memory_files"].add(path.Base(strings.ReplaceAll(file.Path, `\`, "/")))
	}
	if u.Skills != nil {
		for _, skill := range u.Skills.Frontmatter {
			inventory["skills"].add(skill.Name)
		}
		inventory["skills"].count = max(inventory["skills"].count, u.Skills.Included)
	}

	t.Segments = nil
	for _, part := range u.Categories {
		id := part.ID
		switch id {
		case "system_prompt", "system_tools", "mcp_tools", "mcp_instructions", "memory_files", "messages", "skills",
			"custom_agents", "mcp_tools_deferred", "system_tools_deferred", "autocompact_buffer", "compact_buffer", "free_space":
		default:
			continue
		}
		switch part.Kind {
		case "used", "free", "buffer", "deferred":
		default:
			continue
		}
		detail := inventory[id]
		if part.Tokens < 0 || (part.Tokens == 0 && (detail == nil || detail.count == 0)) {
			continue
		}
		// Categories describe a local diagnostic estimate. Provider usage stays independent.
		segment := proto.ContextSegment{Key: id, LabelKind: id, Tokens: part.Tokens, Allocation: part.Kind}
		if detail != nil && detail.count > 0 {
			segment.ItemCount = proto.Int64(detail.count)
			segment.Items = detail.names
		}
		t.Segments = append(t.Segments, segment)
	}
}

// InstructionFiles are the instruction files the summary lists as loaded, each by its own path. Claude Code's memory and
// the file of imports Persona keeps below state (ProjectInstructions) are none. nil when it lists nothing.
func (u ContextUsage) InstructionFiles(state string) []string {
	if u.MemoryFiles == nil {
		return nil
	}
	own, files := filepath.Join(pathutil.Real(state), projectInstructions), []string{}
	for _, file := range u.MemoryFiles {
		path := file.Path
		if pathutil.Within(own, path) {
			if path = pathutil.Real(path); filepath.Join(own, filepath.Base(filepath.Dir(path)), "CLAUDE.md") == path {
				continue
			}
		}
		switch file.Type {
		case "Managed", "User", "Project", "Local":
			files = append(files, path)
		}
	}
	return files
}

func HasContextUsage(version string) bool {
	return claudeplugin.VersionAtLeast(version, overviewControlVersion)
}

// contextAsk is the id of every ContextAsk: nobody waits for one answer in particular.
const contextAsk = "persona-context"

// ContextAsk is the request for Claude Code's own summary of its context, the only place that says how much of the
// window it uses and where it compacts. Claude Code answers at any moment from what it holds ("summary": no model or
// token-count request), and its automatic window can move between two requests of one turn. It is asked wherever the
// context starts anew or moves, and the answer holds from its place in the stream (IsContextAnswer).
func ContextAsk() map[string]any {
	return map[string]any{"type": "control_request", "request_id": contextAsk,
		"request": map[string]any{"subtype": "get_context_usage", "detail": "summary"}}
}

// IsContextAnswer reports whether the control response with this request id answers a ContextAsk.
func IsContextAnswer(id string) bool { return id == contextAsk }

// DecodeContextUsage reads an answer to ContextAsk. A refusal is none.
func DecodeContextUsage(answer json.RawMessage) (usage ContextUsage, ok bool) {
	err := json.Unmarshal(answer, &usage)
	return usage, err == nil && usage.Window > 0
}

// Observe applies the summary to the row's native context and reports whether it says anything new.
func (u ContextUsage) Observe(row *proto.Session) bool {
	before := contextpolicy.Native(*row)
	if !harness.ObserveContext(row, harness.ContextPositionOf(*row), u.observation()) {
		return false
	}
	after := *contextpolicy.Native(*row)
	after.Sequence = before.Sequence
	return !reflect.DeepEqual(*before, after)
}

const summaryEvidence = "get_context_usage"

func (u ContextUsage) observation() proto.NativeObservation {
	var threshold int64
	if u.CompactionActive != nil && *u.CompactionActive {
		threshold = u.CompactAt
	}
	return proto.NativeObservation{Basis: contextpolicy.BasisTotal,
		UsedTokens: u.Used, UsableWindowTokens: u.Window, NominalWindowTokens: u.RawWindow,
		AutoCompactAtTokens: threshold, AutoCompactEnabled: u.CompactionActive, Evidence: summaryEvidence}
}

// ModelUsageFor prefers the active model's exact key, then an unambiguous
// equivalent spelling. Result usage can also contain other models' entries.
func ModelUsageFor[T any](model string, models map[string]T) T {
	var match T
	matches := 0
	for id, usage := range models {
		if proto.SameLauncherModel(id, model) {
			if id == model {
				return usage
			}
			match = usage
			matches++
		}
	}
	if matches == 1 {
		return match
	}
	var zero T
	return zero
}

// ContextModel keeps observations on the same model when Claude changes its
// spelling between the stream and the result.
func ContextModel(row proto.Session, model string) string {
	if prior := contextpolicy.Native(row); prior != nil && proto.SameLauncherModel(model, prior.NativeModel) {
		return prior.NativeModel
	}
	return model
}

const resultEvidence = "result.modelUsage"

// ResultContextSample reads the active model's own window from modelUsage. How much of it is usable is the summary's to
// say; only a Claude Code that gives none has the whole of it here.
func ResultContextSample(row proto.Session, model string, window int64) proto.NativeObservation {
	sample := proto.NativeObservation{NativeModel: ContextModel(row, model), SelectedWindowTokens: window}
	if prior := contextpolicy.Native(row); prior == nil || prior.UsableWindowTokens == 0 || prior.Evidence == resultEvidence {
		sample.UsableWindowTokens, sample.Evidence = window, resultEvidence
	}
	return sample
}

// startReading starts a fresh observation with the window declared by this launch.
func (s *session) startReading() {
	harness.StartContext(&s.row, s.transcript(), s.launch.Binding)
	window := s.worker.limits.ContextWindow
	if b := s.launch.Binding; b != nil && b.LegacyContext != nil {
		window = cmp.Or(b.LegacyContext.MaxContext, window)
	}
	s.row.ContextWindow = proto.Tokens32(window)
	harness.DeclareContextWindow(&s.row, window)
	s.setFacets(func(f *proto.SessionFacets) { f.InstructionFiles = []string{} })
}

// askContext requests a summary at initialization and as the conversation changes. The caller holds the session lock.
func (c *connection) askContext(s *session, w *worker) bool {
	if w == nil || !s.overviewControl || s.modelResult != nil {
		return false
	}
	go func() {
		ctx, cancel := context.WithTimeout(c.ctx, c.cfg.ControlTimeout)
		defer cancel()
		_ = w.write(ctx, ContextAsk())
	}()
	return true
}

func (d *decoder) contextAnswer(answer json.RawMessage) bool {
	usage, ok := DecodeContextUsage(answer)
	if !ok {
		return false
	}
	s := d.s
	if reply := d.streams[""]; reply != nil && reply.counted {
		usage.Used = nil
	}
	if usage.Observe(&s.row) && s.turn == "" {
		d.saveState = true // no turn's end will
	}
	if usage.Used != nil {
		s.row.ContextTokens = proto.Tokens32(int(*usage.Used))
	}
	d.setContext(0, int(usage.Window), nil)
	s.setFacets(func(f *proto.SessionFacets) {
		var telemetry proto.ContextTelemetry
		if f.ContextTelemetry != nil {
			telemetry = *f.ContextTelemetry
		}
		usage.apply(&telemetry)
		f.ContextTelemetry = &telemetry
		if loaded := usage.InstructionFiles(d.policyRoot()); loaded != nil {
			f.InstructionFiles = loaded
		}
	})
	return true
}
