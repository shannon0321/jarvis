package agy

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/tokenuse"
)

// ContextWindow is the default 1M context window for Antigravity models when neither the
// transcript nor the runtime reports a model-specific window.
const (
	ContextWindow       = 1_000_000
	gptOSSContextWindow = 131_072
)

// ContextUsagePolicy supplies the window and measured threshold for the session's usage projection.
type ContextUsagePolicy struct {
	Window       int  // explicit model window (from ACP usage_update or managed launcher), 0 to infer
	WindowNative bool // true when Window came directly from runtime telemetry (ACP usage_update)
	// AutoCompactAt is the auto-compaction threshold the CLI applies, as read back from the ACP runtime; 0 to
	// follow Window. Persona's own configuration (main_compact_window, the launcher, AGY_CLI_AUTO_COMPACT_OVERRIDE,
	// settings.json) is only what it asked for and never fills it.
	AutoCompactAt int
	// AutoCompactConfirmed marks AutoCompactAt as read back; only then is it reported. ACP's usage_update carries
	// only the used tokens and the window, so today nothing sets either, and the context meter reports the window
	// and real usage.
	AutoCompactConfirmed bool
}

// compactAt is the auto-compaction threshold the runtime confirmed, or 0 when none was read back.
func (p ContextUsagePolicy) compactAt() int {
	if !p.AutoCompactConfirmed {
		return 0
	}
	return max(p.AutoCompactAt, 0)
}

type agyTranscriptUsage struct {
	model, first                string
	modelAt                     time.Time
	contextTokens, outputTokens int
	contextWindow               int
	compactions, turns          int
	echoStep                    int // stripped input frame since the last explicit input
	checkpointAt                time.Time
	checkpointPreTokens         int
	hasUsage                    bool
	latest                      proto.TokenUsage
}

// WindowForModel returns the context window for an Antigravity model when recorded > 0 is not provided.
func WindowForModel(model string, recorded int) int {
	if recorded > 0 {
		return recorded
	}
	id := strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(id, "gpt-oss-120b") {
		return gptOSSContextWindow
	}
	return ContextWindow
}

// ParseAutoCompactOverride parses agy's AGY_CLI_AUTO_COMPACT_OVERRIDE format:
// exact tokens ("1000000"), K/M shorthand ("900K", "1M", "0.5M"), or percentage ("80%").
// When maxWindow > 0, values above maxWindow are ignored (matching agy's store.AutoCompactOverride).
func ParseAutoCompactOverride(raw string, maxWindow int) int {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if strings.HasSuffix(s, "%") {
		if maxWindow <= 0 {
			return 0
		}
		pct, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(s, "%")), 64)
		if err != nil || math.IsNaN(pct) || math.IsInf(pct, 0) || pct <= 0 || pct > 100 {
			return 0
		}
		return int(math.Floor(float64(maxWindow) * pct / 100))
	}
	upper := strings.ToUpper(s)
	mult := 1.0
	switch {
	case strings.HasSuffix(upper, "K"):
		upper = strings.TrimSpace(strings.TrimSuffix(upper, "K"))
		mult = 1_000
	case strings.HasSuffix(upper, "M"):
		upper = strings.TrimSpace(strings.TrimSuffix(upper, "M"))
		mult = 1_000_000
	}
	val, err := strconv.ParseFloat(upper, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0
	}
	tokens := int(math.Floor(val * mult))
	if tokens <= 0 || (maxWindow > 0 && tokens > maxWindow) {
		return 0
	}
	return tokens
}

// ContextWindowPreset is the CLI's contextWindow setting for a window of
// tokens: the smallest of its presets that holds the window, at most the
// largest, 900K. The exact window reaches the CLI in AutoCompactOverrideEnv.
// 0 keeps the owner's preset ("").
func ContextWindowPreset(tokens uint32) string {
	switch {
	case tokens == 0:
		return ""
	case tokens <= 256_000:
		return "256K"
	case tokens <= 512_000:
		return "512K"
	default:
		return "900K"
	}
}

// ParseContextWindowPreset parses agy settings.json's contextWindow preset ("256K", "512K", "900K", "1M", or tokens).
func ParseContextWindowPreset(raw string) int {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasSuffix(s, "%") {
		return 0
	}
	return ParseAutoCompactOverride(s, 0)
}

func firstPositive(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func addSaturatingInt(a int, b int64) int {
	if b <= 0 {
		return a
	}
	if b > math.MaxInt-int64(a) {
		return math.MaxInt
	}
	return a + int(b)
}

func (s agyStep) normalizedModel() string {
	m := strings.TrimSpace(s.Model)
	if strings.HasPrefix(m, "<") && strings.HasSuffix(m, ">") {
		return ""
	}
	return m
}

func (s agyStep) tokenUsage() (usage proto.TokenUsage, contextTokens int, ok bool) {
	var u agyStepUsage
	if s.Usage != nil {
		u = *s.Usage
	}
	in, hasInput := tokenCounter(s.InputTokens, u.InputTokens)
	out, hasOutput := tokenCounter(s.OutputTokens, u.OutputTokens)
	cacheRead, hasCacheRead := tokenCounter(s.CacheReadTokens, s.CacheReadInputTokens, u.CacheReadTokens, u.CacheReadInputTokens)
	cacheWrite := firstPositive(s.CacheWriteTokens, s.CacheCreationInputTokens, u.CacheWriteTokens, u.CacheCreationInputTokens)
	cacheWrite1h := firstPositive(s.CacheWrite1hTokens, u.CacheWrite1hTokens)
	cacheWrite = max(cacheWrite, cacheWrite1h)
	if !hasInput && !hasOutput && !hasCacheRead && cacheWrite == 0 {
		return proto.TokenUsage{}, 0, false
	}
	usage = proto.TokenUsage{Model: s.normalizedModel(), Input: in, Output: out, CacheRead: cacheRead, CacheWrite: cacheWrite, CacheWrite1h: cacheWrite1h}
	if !(hasInput && hasOutput && hasCacheRead) {
		usage.ReportedFields = &proto.TokenUsageFields{Input: hasInput, Output: hasOutput, Cached: hasCacheRead}
	}
	return usage, addSaturatingInt(addSaturatingInt(0, in), cacheRead), true
}

func tokenCounter(counts ...*int64) (value int64, present bool) {
	for _, count := range counts {
		if count != nil && *count >= 0 {
			present = true
			if *count > 0 {
				return *count, true
			}
		}
	}
	return 0, present
}

func (u *agyTranscriptUsage) observeCheckpoint(at time.Time) {
	u.compactions++
	if !at.IsZero() {
		u.checkpointAt = at
	}
	u.checkpointPreTokens = u.contextTokens
	u.contextTokens = 0
}

func (u *agyTranscriptUsage) observePlanner(step agyStep) (proto.TokenUsage, bool) {
	if model := step.normalizedModel(); model != "" {
		if u.model != "" && u.model != model {
			u.contextTokens, u.contextWindow = 0, 0
		}
		u.model = model
		if at := nativeTime(step.CreatedAt); !at.IsZero() {
			u.modelAt = at
		}
	}
	var nestedWindow int64
	if step.Usage != nil {
		nestedWindow = step.Usage.ModelContextWindow
	}
	if w := firstPositive(step.ModelContextWindow, nestedWindow); w > 0 {
		u.contextWindow = addSaturatingInt(0, w)
	}
	usage, tokens, ok := step.tokenUsage()
	if ok {
		u.hasUsage = true
		u.latest = usage
		if tokens > 0 {
			u.contextTokens = tokens
		}
		u.outputTokens = addSaturatingInt(u.outputTokens, usage.Output)
	}
	return usage, ok
}

func (h *Projection) Model() (string, time.Time) { return h.usage.model, h.usage.modelAt }

// ContextWindow returns the model context window recorded in the transcript, or 0 if none was recorded.
func (h *Projection) ContextWindow() int { return h.usage.contextWindow }

// EchoStep identifies the reply that needs a correction on the next prompt.
func (h *Projection) EchoStep() int { return h.usage.echoStep }

// ContextSnapshot contains the checkpoint and occupation in one native export.
type ContextSnapshot struct {
	Sequence int
	Cycles   int
	Used     int
	Pre      int
	Model    string
	Window   int
}

func (h *Projection) NativeContext() ContextSnapshot {
	return ContextSnapshot{Sequence: h.seq, Cycles: h.usage.compactions,
		Used: h.usage.contextTokens, Pre: h.usage.checkpointPreTokens, Model: h.usage.model, Window: h.usage.contextWindow}
}

// Apply fills the transcript-owned state, without overwriting the runtime's controls or turn error.
func (h *Projection) Apply(s *proto.Session, pane bool) {
	h.ApplyWithPolicy(s, pane, ContextUsagePolicy{})
}

// ApplyWithPolicy fills the transcript-owned state using policy for the model's context window
// and auto-compaction threshold when supplied.
func (h *Projection) ApplyWithPolicy(s *proto.Session, pane bool, policy ContextUsagePolicy) {
	u := &h.usage
	model := u.model
	if !pane && s.Model != "" {
		model = s.Model
	} else if model == "" {
		model = s.Model
	}
	window := 0
	source := proto.ContextSourceRule
	switch {
	case policy.Window > 0:
		window = policy.Window
		if policy.WindowNative {
			source = proto.ContextSourceReported
		}
	case !pane && s.ContextWindow > 0:
		window = int(s.ContextWindow)
		source = proto.ContextSourceReported
	case u.contextWindow > 0:
		window = u.contextWindow
		source = proto.ContextSourceReported
	default:
		window = WindowForModel(model, 0)
	}
	contextTokens := u.contextTokens
	if !pane && int(s.ContextTokens) > contextTokens {
		// Live ACP usage_update can run ahead of the disk transcript export.
		// Keep the higher runtime reading unless the transcript recorded a checkpoint superseding it.
		checkpointStale := u.compactions > 0 && u.checkpointPreTokens > 0 && int(s.ContextTokens) >= u.checkpointPreTokens &&
			(u.contextTokens == 0 || (!u.checkpointAt.IsZero() && u.checkpointAt.After(s.UpdatedAt)))
		if !checkpointStale {
			contextTokens = int(s.ContextTokens)
		}
	}
	liveContext := contextTokens > u.contextTokens
	s.ContextTokens, s.ContextWindow = proto.Tokens32(contextTokens), proto.Tokens32(window)
	s.OutputTokens, s.Rev = u.outputTokens, h.rev
	liveTasks, liveEnded := h.asRecorded(s.Background), h.asRecorded(s.BackgroundEnded())
	if s.Facets != nil {
		facets := *s.Facets
		s.Facets = &facets
	}
	h.row.Apply(s)
	if h.lastText != "" {
		s.LastText = textfmt.Clip(h.lastText, 240)
	} else {
		s.LastText = textfmt.TranscriptPreview(s.LastText)
	}
	keepLiveActivity := !pane && s.Status == proto.StatusWorking && s.Activity != "" && s.ActivityAt != nil &&
		(h.lastStepAt.IsZero() || !s.ActivityAt.Before(h.lastStepAt))
	if !keepLiveActivity {
		s.Activity, s.ActivityAt = h.doing, nil
		if h.doing != "" && !h.doingAt.IsZero() {
			s.ActivityAt = new(h.doingAt)
		}
	}
	ended := mergeEndedTasks(h.row.BackgroundEnded, liveEnded)
	if len(liveTasks) != 0 || len(ended) != 0 {
		running := slices.Clone(s.Background)
		for _, task := range liveTasks {
			if !slices.ContainsFunc(running, func(t proto.BackgroundTask) bool { return t.ID == task.ID }) {
				running = append(running, task)
			}
		}
		s.Background = slices.DeleteFunc(running, func(task proto.BackgroundTask) bool {
			return h.timerIDs[task.ID] || slices.ContainsFunc(ended, func(t proto.BackgroundTask) bool { return t.ID == task.ID })
		})
		s.BackgroundWorking = len(s.Background) != 0
	}
	for i, task := range ended {
		if task.Status == proto.TaskStatusCancelled {
			ended[i].Status = proto.WorkflowKilled // The legacy background row uses the older status word.
		}
	}
	s.SetBackgroundEnded(ended)
	if s.Facets == nil {
		s.Facets = &proto.SessionFacets{}
	}
	s.Facets.Context = &proto.ContextMeter{
		Used:          int64(contextTokens),
		Window:        int64(window),
		AutoCompactAt: int64(cmp.Or(policy.compactAt(), window)),
		Source:        source,
	}
	if u.hasUsage && !liveContext {
		meter := s.Facets.Context
		fields := u.latest.ReportedFields
		if fields == nil || fields.Input {
			meter.InputTokens = proto.Int64(u.latest.Input)
		}
		if fields == nil || fields.Cached {
			meter.CacheReadTokens = proto.Int64(u.latest.CacheRead)
		}
		if fields == nil || fields.Output {
			meter.OutputTokens = proto.Int64(u.latest.Output)
		}
	}
	s.SetContextBreakdown(nil)
	telemetry := &proto.ContextTelemetry{ContextWindow: int64(u.contextWindow)}
	if source == proto.ContextSourceReported {
		telemetry.ContextWindow = int64(window)
	}
	if at := policy.compactAt(); at > 0 {
		telemetry.CompactThresholdTokens = int64(at)
	}
	if contextTokens > 0 {
		telemetry.UsedTokens = proto.Int64(int64(contextTokens))
	}
	if u.hasUsage && !liveContext {
		meter := s.Facets.Context
		telemetry.InputTokens, telemetry.CachedInputTokens, telemetry.OutputTokens = meter.InputTokens, meter.CacheReadTokens, meter.OutputTokens
	}
	s.Facets.ContextTelemetry = telemetry
	if s.UpdatedAt.IsZero() {
		s.UpdatedAt = h.ModTime().UTC()
	}
	if pane {
		if s.Model == "" {
			s.Model = u.model
		}
		s.TurnError, s.TurnErrorAfterWork = h.turnError, h.turnErrorAfterWork
		s.TurnErrorCode = proto.UnrecoverableTurnErrorCode(s.TurnError)
	} else if s.TurnError == "" && s.Status != proto.StatusWorking && h.turnError != "" {
		s.TurnError, s.TurnErrorAfterWork = h.turnError, h.turnErrorAfterWork
		s.TurnErrorCode = proto.UnrecoverableTurnErrorCode(s.TurnError)
	}
}

// ExpireTimers applies to every row read, including a cached projection with no new transcript writes.
func ExpireTimers(s *proto.Session, now time.Time) {
	if s.Facets == nil || len(s.Facets.Timers) == 0 {
		return
	}
	timers := slices.DeleteFunc(slices.Clone(s.Facets.Timers), func(task proto.TaskFacet) bool {
		return TimerExpired(task.Timer, now)
	})
	if len(timers) == len(s.Facets.Timers) {
		return
	}
	facets := *s.Facets
	facets.Timers = timers
	s.Facets = &facets
	s.Loop = nil
	if len(timers) != 0 {
		if spec := timers[len(timers)-1].Timer; spec != nil {
			kind := "wakeup"
			if spec.Cron != "" {
				kind = "cron"
			}
			s.Loop = &proto.LoopInfo{Kind: kind, Prompt: spec.Prompt, IntervalSeconds: spec.IntervalS, NextAt: spec.NextAt, Cron: spec.Cron}
		}
	}
}

// asRecorded gives the live tasks the names they have in the record. The CLI writes down a background command by a handle
// of its own, the runtime knows it by its tool call: under two names, one command would be listed as two.
func (h *Projection) asRecorded(live []proto.BackgroundTask) []proto.BackgroundTask {
	live = slices.Clone(live)
	recorded := slices.Concat(h.row.Background, h.row.BackgroundEnded)
	for i := range live {
		task := &live[i]
		at := slices.IndexFunc(recorded, func(t proto.BackgroundTask) bool {
			return task.Command != "" && textfmt.Clip(t.Command, 4096) == task.Command &&
				(t.EndedAt == nil || !t.EndedAt.Before(task.StartedAt)) // one that was over by then is an earlier run
		})
		if at >= 0 {
			task.ID, task.OutputFile = recorded[at].ID, cmp.Or(task.OutputFile, recorded[at].OutputFile)
		}
	}
	return live
}

func mergeEndedTasks(history, live []proto.BackgroundTask) []proto.BackgroundTask {
	ended := slices.Clone(history)
	for _, task := range live {
		i := slices.IndexFunc(ended, func(t proto.BackgroundTask) bool { return t.ID == task.ID })
		if i < 0 {
			ended = append(ended, task)
		} else if (ended[i].EndedAt == nil || task.EndedAt != nil && task.EndedAt.After(*ended[i].EndedAt)) && ended[i].ExitCode == nil {
			ended[i] = task
		}
	}
	slices.SortStableFunc(ended, func(a, b proto.BackgroundTask) int {
		if a.EndedAt == nil || b.EndedAt == nil {
			return 0
		}
		return a.EndedAt.Compare(*b.EndedAt)
	})
	return ended[max(0, len(ended)-8):]
}

func (h *Projection) FillInfoWithPolicy(info map[string]any, policy ContextUsagePolicy) {
	var s proto.Session
	if model, _ := info["model"].(string); model != "" {
		s.Model = model
	}
	h.ApplyWithPolicy(&s, false, policy)
	info["context_tokens"], info["context_window"], info["output_tokens"] = h.usage.contextTokens, int(s.ContextWindow), h.usage.outputTokens
	info["compactions"], info["turns"] = h.usage.compactions, h.usage.turns
	if h.usage.hasUsage {
		delete(info, "usage_unknown")
	} else {
		info["usage_unknown"] = true
	}
	info["background"], info["background_ended"], info["plan"], info["loop"], info["facets"] = s.Background, s.BackgroundEnded(), s.Plan, s.Loop, s.Facets
	if bd := s.ContextBreakdown(); bd != nil {
		info["context_breakdown"] = bd
	}
}

// UsageParser reads the model requests in the native compact transcript.
type UsageParser struct{}

func (UsageParser) Line(line []byte) (tokenuse.Record, bool) {
	var row struct {
		Type      string `json:"type"`
		Status    string `json:"status"`
		Index     *int   `json:"step_index"`
		CreatedAt string `json:"created_at"`
		Model     string `json:"model"`
		agyStepUsage
		Usage *agyStepUsage `json:"usage"`
	}
	if json.Unmarshal(line, &row) != nil || row.Type != "PLANNER_RESPONSE" || row.Index == nil || isAgyStepRunning(row.Status) {
		return tokenuse.Record{}, false
	}
	at := nativeTime(row.CreatedAt)
	step := agyStep{Model: row.Model, agyStepUsage: row.agyStepUsage, Usage: row.Usage}
	u, _, ok := step.tokenUsage()
	tokens := tokenuse.Tokens{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, CacheWrite1h: u.CacheWrite1h}
	if at.IsZero() || !ok || tokens.Zero() {
		return tokenuse.Record{}, false
	}
	// The adapter scopes this native step index to its conversation.
	return tokenuse.Record{Agent: tokenuse.Agy, Time: at, Model: u.Model, Key: strconv.Itoa(*row.Index), Tokens: tokens}, true
}
