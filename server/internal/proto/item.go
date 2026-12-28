package proto

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif" // image sizes for lazy placeholders
	_ "image/jpeg"
	_ "image/png"
	"slices"
	"strings"
	"time"
)

// Item kinds.
const (
	KindText         = "text"
	KindThinking     = "thinking"
	KindToolUse      = "tool_use"
	KindToolResult   = "tool_result"
	KindNotice       = "notice"
	KindImage        = "image"
	KindRecap        = "recap" // Claude Code's "while you were away" summary
	KindTurnDuration = "turn_duration"
	// KindVisualization is a Codex visualize reference: a self-contained HTML fragment on the node's disk that the
	// Codex client draws inline. The item carries the node-side path, never the bytes; clients fetch them through the
	// session visualization route.
	KindVisualization = "visualization"
	// KindFold stands for a run of the agent's work left out of a page (Item.Fold); only for callers that ask
	// (fold_work).
	KindFold = "fold"
)

// Fold is what a KindFold item stands for: a run of tool calls with their results and thoughts, from the item it is
// named after ("fold:" + its id, at its seq and time) through ThroughID. A chat shows the run folded into counts;
// opening it fetches the run (session.items with from_seq / through_seq), which replaces the fold.
type Fold struct {
	Items    int `json:"items"`
	Tools    int `json:"tools"`
	Thoughts int `json:"thoughts"` // thoughts with words (blank ones are not shown)
	// Errors: how many of the run's tool results were errors, and ToolNames the tools it called, each once in the
	// order first called, at most FoldToolNamesMax: what a reader needs to tell a run that went wrong without opening
	// it (AGENTS/protocol/protocol.md "Folded work"). ToolNames is always a list: a fold without it (an older node) says
	// neither.
	Errors    int      `json:"errors"`
	ToolNames []string `json:"tool_names"`
	// Command is the only call of a run when that call is a command, so that a line about the run can name it. Absent for
	// any other run, and from a producer that does not send it.
	Command    *FoldCommand       `json:"command,omitempty"`
	Until      time.Time          `json:"until"`
	ThroughSeq int                `json:"through_seq"`
	ThroughID  string             `json:"through_id"`
	Tasks      []FoldTaskSnapshot `json:"tasks,omitempty"`
	// Images: the images the run's calls looked at, in order (FoldImage): a chat shows its turn's under the answer
	// without opening the run.
	Images []FoldImage `json:"images,omitempty"`
	// LatestThinking is a bounded preview of the run's newest thought with words. The original item stays in the fold.
	LatestThinking *Item `json:"latest_thinking,omitempty"`
	// SupervisionUser preserves an explicit user-visible action hidden inside this work range.
	SupervisionUser bool `json:"supervision_user,omitempty"`
	// Changes: the files the run's successful edits changed, in the order first edited (FoldChange), so a chat shows its
	// turn's changed-files card without opening the run. Always a list, empty when the run edited nothing: a fold
	// without it (an older node) leaves the edits unknown.
	Changes []FoldChange `json:"changes"`
	// Usage: the tokens of the model requests the folded items stood for, summed per model and speed (TokenUsage), so
	// a chat counts its turn's usage without opening the run. Absent when they carried none and from older nodes.
	Usage []TokenUsage `json:"usage,omitempty"`
	// Sources: the web pages the run's successful web calls used (FoldSource), so a chat shows its reply's sources
	// without opening the run. Absent when it used none, and from older nodes.
	Sources []FoldSource `json:"sources,omitempty"`
	// Activity is the compact summary for readers that ask for folded work. Older producers omit it.
	Activity *FoldActivity `json:"activity,omitempty"`
}

// FoldActivity counts distinct files identified by successful calls in this run. The optional path lists let
// readers deduplicate between folds and raw rows. Truncation of a path list does not change its count.
type FoldActivity struct {
	ReadFiles            int       `json:"read_files"`
	EditedFiles          int       `json:"edited_files"`
	ReadPaths            []string  `json:"read_paths,omitempty"`
	EditedPaths          []string  `json:"edited_paths,omitempty"`
	ReadPathsTruncated   bool      `json:"read_paths_truncated,omitempty"`
	EditedPathsTruncated bool      `json:"edited_paths_truncated,omitempty"`
	Latest               *FoldStep `json:"latest,omitempty"`
}

// FoldStep is a compact label for a tool call or a thought. Kind is an open ToolKind or "thinking".
type FoldStep struct {
	Kind  string `json:"kind"`
	Tool  string `json:"tool,omitempty"`
	Label string `json:"label,omitempty"`
}

// FoldSourcesMax bounds Fold.Sources.
const FoldSourcesMax = 10

// FoldSource is one web page a folded run used (AGENTS/protocol/protocol.md "Folded work"): a page it opened (WebFetch,
// Codex's open page) or a result its web search returned, with the result's title when one was given.
type FoldSource struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
}

// FoldToolNamesMax bounds Fold.ToolNames.
const FoldToolNamesMax = 10

// FoldCommand is what the only call of a folded run ran: the first FoldCommandMax characters of its command, and the
// status and duration of its outcome. Without a reported duration it is the time from the call to its result.
type FoldCommand struct {
	Line       string `json:"line"`
	Status     string `json:"status,omitempty"`
	DurationMS *int64 `json:"duration_ms,omitempty"`
}

// FoldCommandMax bounds FoldCommand.Line. The page reads no more of a command than this either
// (web/src/lib/command-name.ts), so a run reads the same folded and open.
const FoldCommandMax = 1000

// FoldChange is one file a folded run's successful edits changed (AGENTS/protocol/protocol.md "Folded work"): the lines
// they added and removed, counted as the apps count an edit's diff and summed over the run's edits of that path.
// Exact is false when an edit's input was clipped for good: its counts would be a guess, which the apps do not show.
type FoldChange struct {
	Path  string `json:"path"`
	Add   int    `json:"add"`
	Del   int    `json:"del"`
	Exact bool   `json:"exact"`
}

// FoldImage is an image a tool call of a folded run looked at (AGENTS/protocol/protocol.md "Images viewed this turn"): one its result
// carried (ItemID, fetched from GET …/items/{item id}/image), or a picture file Read opened whose result carried none
// (only Path; the file's thumbnail is GET /machines/{mid}/file/thumb).
type FoldImage struct {
	ItemID    string `json:"item_id,omitempty"`
	ToolUseID string `json:"tool_use_id"`
	Tool      string `json:"tool"`              // the call's tool as written (Read, mcp__persona__computer_state)
	Source    string `json:"source"`            // read, screenshot (computer_*), browser (browser_*), mcp (another MCP tool), tool
	Path      string `json:"path,omitempty"`    // the picture file Read opened (a Codex view_image too)
	Machine   string `json:"machine,omitempty"` // screenshot / browser: the machine the call named (an id or a name)
	Mime      string `json:"mime,omitempty"`
	Size      int    `json:"size,omitempty"` // bytes, about (the base64's length × 3 / 4, like Image.Placeholder)
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
}

// FoldTaskSnapshot preserves a successful task result without its raw tool payload.
// Replacement boundaries stay ordered so partial updates can inherit older loaded tasks.
type FoldTaskSnapshot struct {
	Replace         string     `json:"replace,omitempty"`
	FallbackStatus  string     `json:"fallback_status,omitempty"`
	Entries         []FoldTask `json:"entries"`
	SourceItemID    string     `json:"source_item_id"`
	SourceToolUseID string     `json:"source_tool_use_id"`
	SourceSeq       int        `json:"source_seq"`
}

type FoldTask struct {
	ID          string  `json:"id"`
	Subject     *string `json:"subject,omitempty"`
	Description *string `json:"description,omitempty"`
	Status      *string `json:"status,omitempty"`
}

type Image struct {
	Mime string `json:"mime"`
	Data string `json:"data"`
	// Lazy: the hub left Data out (clients that asked for lazy_images); fetch it from
	// GET /api/v1/sessions/{mid}/{sid}/items/{item id}/image when the image is shown. Size is the byte count.
	// Width / Height (pixels) let the app reserve the image's space before the bytes arrive.
	Lazy   bool `json:"lazy,omitempty"`
	Size   int  `json:"size,omitempty"`
	Width  int  `json:"width,omitempty"`
	Height int  `json:"height,omitempty"`
}

// Placeholder is the image without its data: what a page carries, fetched on demand when shown.
func (img *Image) Placeholder() *Image {
	if img.Data == "" {
		return img
	}
	lazy := &Image{Mime: img.Mime, Lazy: true, Size: len(img.Data) * 3 / 4}
	// Only the header is read: the decoder stops once it knows the size.
	if c, _, err := image.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(img.Data))); err == nil {
		lazy.Width, lazy.Height = c.Width, c.Height
	}
	return lazy
}

// WithoutImageData returns items whose images carry no data, only a placeholder to fetch on demand: chat pages
// with screenshots inline ran to megabytes.
func WithoutImageData(items []Item) []Item {
	var out []Item
	for i, it := range items {
		if it.Image == nil || it.Image.Data == "" {
			continue
		}
		if out == nil {
			out = append([]Item(nil), items...)
		}
		out[i].Image = it.Image.Placeholder()
	}
	if out == nil {
		return items
	}
	return out
}

// ExchangeStart finds a bounded suffix, keeping each native sequence together.
func ExchangeStart(items []Item, turns, limit int, boundary func(Item) bool) (start, seen int) {
	start = len(items)
	var lastSeq int
	for start > 0 && seen < turns && len(items)-start < limit {
		start--
		item := items[start]
		if (seen == 0 || item.Seq != lastSeq) && boundary(item) {
			lastSeq = item.Seq
			seen++
		}
	}
	for start > 0 && start < len(items) && items[start].Seq == items[start-1].Seq {
		start--
	}
	return start, seen
}

// PositionalItemID identifies the fallback IDs assigned to JSONL records that lack a runtime ID.
func PositionalItemID(id string) bool {
	if _, source, ok := ParseSegmentItemID(id); ok {
		id = source
	}
	suffix, ok := strings.CutPrefix(id, "line")
	if !ok {
		return false
	}
	line, block, ok := strings.Cut(suffix, "#")
	return ok && decimalItemPart(line) && decimalItemPart(block)
}

// SegmentItemID namespaces only later segments. The first segment retains its
// existing identifiers, including positional IDs used by client caches.
func SegmentItemID(segment, source string) string { return "segment:" + segment + ":" + source }

func ParseSegmentItemID(id string) (segment, source string, ok bool) {
	rest, ok := strings.CutPrefix(id, "segment:")
	if !ok {
		return "", "", false
	}
	segment, source, ok = strings.Cut(rest, ":")
	return segment, source, ok && segment != "" && source != ""
}

func decimalItemPart(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// Item is one content block of a Claude Code transcript.
type Item struct {
	// Receipt is the Manager's immutable projection for this delivery, independent of clipped prompt bytes.
	Receipt *TranscriptReceipt `json:"receipt,omitempty"`
	// Stored identifies an incomplete durable copy. Its source can be requested from
	// the existing full-item/image routes; availability still depends on the runtime.
	Stored    *StoredItem     `json:"stored,omitempty"`
	ID        string          `json:"id"`
	Seq       int             `json:"seq"`
	TS        time.Time       `json:"ts"`
	Role      string          `json:"role"`
	Kind      string          `json:"kind"`
	Text      string          `json:"text,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	ToolName  string          `json:"tool_name,omitempty"`
	ToolInput json.RawMessage `json:"tool_input,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Image     *Image          `json:"image,omitempty"`
	Queued    bool            `json:"queued,omitempty"` // user input typed while the agent worked, absorbed mid-turn
	// Outcome: what a tool_result's call came to (status, exit code, patch, git…), set by the node from the
	// runtime's record; absent on other items and from older nodes (ToolOutcome).
	Outcome *ToolOutcome `json:"outcome,omitempty"`
	// WorkReceipt comes from a tool result's structured payload. ToolUseID names
	// the invoking call, while the receipt identifies its delivery or recorded plan.
	WorkReceipt   *WorkReceipt   `json:"work_receipt,omitempty"`
	WorkOperation *WorkOperation `json:"work_operation,omitempty"`
	// ClientMsgID: this item came from the message an app sent with this client_msg_id (session.send): its words,
	// its pictures, or the notice it became (/compact). Set by the node, which ties the transcript's line to the send
	// (node/echo.go); absent for anything else and from older nodes. AGENTS/protocol/protocol.md "Matching pending messages".
	ClientMsgID string `json:"client_msg_id,omitempty"`
	// FullSize: Text was cut for pages and pushes (it ends in a "truncated, open for the full text" line, in Chinese); the whole of it, this many
	// bytes, comes from GET /api/v1/sessions/{mid}/{sid}/items/{item id}/full.
	FullSize int `json:"full_size,omitempty"`
	// SourceFingerprint identifies the original text record behind a positional item ID. Unlike the line
	// number, it does not match different content that reuses that position after a rewrite.
	SourceFingerprint string `json:"source_fingerprint,omitempty"`
	// Wake marks a background task's notice that started new work after the agent had finished its turn
	// (not one absorbed mid-turn): the exchange before it is over and its last words are an answer.
	Wake bool `json:"wake,omitempty"`
	// Narration marks assistant text belonging to the work summary (Codex commentary), even if sent unfolded.
	Narration bool `json:"narration,omitempty"`
	// From names the Claude session that sent this message (cross-session messaging), not the user.
	From string `json:"from,omitempty"`
	// Injected: this user line is a message Persona put into the conversation for the model (a task's notice, a
	// scheduled run, a wake-up…), not something the user wrote. Set by the hub from the line's text
	// (prompts.ParseInjected) on its way to the apps; AGENTS/protocol/protocol.md "Messages injected by Persona".
	Injected *Injected `json:"injected,omitempty"`
	// Source is the author of an automated input, independent of its model role.
	// Unknown nonempty kinds are still not user-authored input.
	Source *MessageSource `json:"source,omitempty"`
	Fold   *Fold          `json:"fold,omitempty"`
	// SupervisionUser is a user's visible action folded into this work item. Ordinary items retain it across pages
	// and cache restores, matching the iOS model; old items without the field stay unmarked.
	SupervisionUser bool `json:"supervision_user,omitempty"`
	// TurnVisibility is what Persona stamped on the turn this item starts: "shown" or "archived" (assistant/quietturn,
	// the TurnLedger). Set by the hub from the assistant's snapshot on the items it sends to the apps; "" for an item
	// of a turn that was not stamped, whose visibility the reader derives from the turn's tool calls.
	TurnVisibility string `json:"turn_visibility,omitempty"`
	// Task: a background task notice, or a subagent tool result associated with its launching call.
	Task         *TaskNote     `json:"task,omitempty"`
	TurnDuration *TurnDuration `json:"turn_duration,omitempty"`
	// TurnTelemetry is the observed execution of the turn started by this item.
	TurnTelemetry *TurnTelemetry `json:"turn_telemetry,omitempty"`
	// TurnEndedAt records a native close attached to an existing item. A zero time
	// means the runtime confirmed closure without reporting a timestamp.
	TurnEndedAt *time.Time `json:"turn_ended_at,omitempty"`
	// Compact: this notice is where the context was compacted (Claude Code's compact_boundary).
	Compact *Compact `json:"compact,omitempty"`
	// ModelRefusal preserves Claude Code's refusal record on a notice.
	ModelRefusal *ModelRefusal `json:"model_refusal,omitempty"`
	// CodexHeartbeatQuiet identifies a generated answer from a DONT_NOTIFY envelope, not model-written prose.
	// It travels from the node to the hub so the hub can localize Text without guessing from its wording.
	CodexHeartbeatQuiet bool `json:"codex_heartbeat_quiet,omitempty"`
	// Model is the model that wrote this assistant item as the transcript records it: Claude Code's message.model
	// (never its "<synthetic>" placeholder), a Codex turn's turn_context model. Absent when the transcript does not
	// say, on other roles, and from older nodes. Clients draw a divider where the model of the replies changes.
	Model string `json:"model,omitempty"`
	// Usage: the tokens of the model requests this item stands for, one entry per model and speed (TokenUsage, #5426).
	// Claude Code: a request's usage once, on the first item its lines made. Codex: the turn's total, on its
	// turn_duration item (on its interrupted notice when the user stopped it). A finished subagent's result or
	// completion notice: what its own transcript used and what each of its nested subagents used (in-process teammates
	// never), each agent under its own ID "agent:<agent id>"; a finished workflow's report: each of its run's agents the
	// same way. An agent reported on several items counts once in the chat. Absent on anything else and from older
	// nodes. A chat sums a turn's items (folds' Fold.Usage included) into the turn's usage
	// (AGENTS/protocol/protocol.md "Token usage on items").
	Usage []TokenUsage `json:"usage,omitempty"`
	// Visualization is set on KindVisualization items: a Codex visualize marker's reference to an HTML fragment on
	// the node. The bytes are not carried here; the session visualization route serves them after path checks.
	Visualization *Visualization `json:"visualization,omitempty"`
	// TTFTMS is the observed time-to-first-token in milliseconds from turn send/request start to the first
	// assistant token/chunk during live streaming execution. Nil when not observed (such as historical replays).
	TTFTMS *int64 `json:"ttft_ms,omitempty"`
	// Facets are the canonical turn-model annotations (AGENTS/protocol/protocol.md "Turn model").
	Facets *ItemFacets `json:"facets,omitempty"`
}

type StoredItem struct {
	Complete    bool   `json:"complete"`
	SourceBytes int    `json:"source_bytes"`
	MachineID   string `json:"machine_id"`
	SessionID   string `json:"session_id"`
	History     string `json:"history"`
	ItemID      string `json:"item_id"`
}

// Visualization is one Codex visualize reference (the visualize plugin's in-conversation HTML contract): the
// fragment's absolute path on the node, its display mode ("" for the regular 736 px surface, "wide" for up to
// 1024 px) and an optional title.
type Visualization struct {
	Path  string `json:"path"`
	Mode  string `json:"mode,omitempty"`
	Title string `json:"title,omitempty"`
}

// TokenUsage is what model requests used, as the transcript records it (#5426): tokens by kind, the way the usage
// meter counts them (UsageBucket: Input excludes the cache). Model is the model the transcript names (never Claude
// Code's "<synthetic>"); empty when it does not say.
type TokenUsage struct {
	// ID: entries with the same ID (and model) are one report, counted once; empty: count it as it is.
	ID         string `json:"id,omitempty"`
	Model      string `json:"model,omitempty"`
	Input      int64  `json:"in,omitempty"`  // input not read from the cache
	Output     int64  `json:"out,omitempty"` // Codex: reasoning included
	CacheRead  int64  `json:"cache_read,omitempty"`
	CacheWrite int64  `json:"cache_write,omitempty"` // every cache write, the 1-hour ones included
	// CacheWrite1h: of CacheWrite, what was written for an hour (priced higher than the 5-minute writes).
	CacheWrite1h int64 `json:"cache_write_1h,omitempty"`
	// Fast: the requests ran at Claude Code's fast speed (usage.speed "fast"), priced higher than the standard rate.
	Fast bool `json:"fast,omitempty"`
	// ReportedFields is set by adapters whose usage records may omit individual counters.
	ReportedFields *TokenUsageFields `json:"reported_fields,omitempty"`
}

type TokenUsageFields struct {
	Input  bool `json:"input,omitempty"`
	Cached bool `json:"cached,omitempty"`
	Output bool `json:"output,omitempty"`
}

// TurnTelemetry holds the foreground turn's normalized measurements. An absent
// counter means the source did not report it. Input excludes cache reads and
// includes cache creation, so InputTokens + CachedTokens is total prompt input.
type TurnTelemetry struct {
	Turns        int    `json:"turns"`
	WallMS       *int64 `json:"wall_ms,omitempty"`
	WallSource   string `json:"wall_source,omitempty"` // native | transcript
	ToolCalls    int    `json:"tool_calls"`
	InputTokens  *int64 `json:"input_tokens,omitempty"`
	CachedTokens *int64 `json:"cached_tokens,omitempty"`
	OutputTokens *int64 `json:"output_tokens,omitempty"`
	OutputBytes  int64  `json:"output_bytes"`
	TokenUsage   string `json:"token_usage"` // reported | partial | unavailable
}

// ModelRefusal is a Claude Code model_refusal_* record as clients see it: its known fields, values kept as recorded
// (unknown subtypes, categories and scopes included), and Text, the refusal's own words (the record's string
// content). Nothing else of the record leaves the node (#2528): the line may carry fields no one reviewed.
type ModelRefusal struct {
	Subtype       string `json:"subtype"`
	OriginalModel string `json:"original_model,omitempty"`
	FallbackModel string `json:"fallback_model,omitempty"`
	Category      string `json:"category,omitempty"`
	Scope         string `json:"scope,omitempty"`
	Explanation   string `json:"explanation,omitempty"`
	Text          string `json:"text,omitempty"`
	// Raw is the whole JSONL line, for the node's own use only (telling one record from another): never encoded, so
	// no RPC, REST answer, push or snapshot carries it. Older builds sent it as "raw"; clients must not show that.
	Raw string `json:"-"`
	// The following fields are present only when the node projects its own bounded recovery onto this fallback shape
	// (#7824): a runtime record never sets them, so older clients ignore them safely. RecoveryReset says when the
	// configured model is available again; RecoveryExhausted marks an exhausted chain; RecoveryReturning that the
	// configured model answered a probe and the next request runs on it again; RecoveryTried lists every model tried,
	// in order, joined by " → " (a string, not a slice, so ModelRefusal stays comparable with ==).
	RecoveryReset     *time.Time `json:"recovery_reset,omitempty"`
	RecoveryExhausted bool       `json:"recovery_exhausted,omitempty"`
	RecoveryReturning bool       `json:"recovery_returning,omitempty"`
	RecoveryTried     string     `json:"recovery_tried,omitempty"`
}

// ModelRestore is a pending "back to the configured model" (node session.restore_model, #2528): State
// ModelRestoreNextStart says the session's idle headless process was closed (or none ran), so its next start asks for
// To, the model the conversation is configured with as the node read it at At. Empty To means the launcher default.
// Nothing about which model runs.
type ModelRestore struct {
	State string    `json:"state"`
	To    string    `json:"to,omitempty"`
	At    time.Time `json:"at"`
}

// ModelRestoreNextStart: the next start of the session's process uses the configured model.
const ModelRestoreNextStart = "next_start"

// ModelRecoveryChoice is the non-secret execution identity the conversation asked for before a recovery switch.
// A pointer keeps records written by older nodes distinguishable: nil means no recorded choice, not a zero-valued one.
type ModelRecoveryChoice struct {
	Effort      string `json:"effort,omitempty"`
	UseEffort   bool   `json:"use_effort,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Launcher    string `json:"launcher,omitempty"`
}

// ModelRecovery records the node's own bounded recovery moving a conversation off its configured model (#7824).
// It is node-owned state persisted through session state, not a transcript record: the runtime's own refusal fallback
// has ModelRefusal, while a switch the node drives by restarting the runtime on the next launcher model had no
// client-visible evidence before this. Main and leader/supervisor conversations recover automatically and return to
// the configured model as soon as it is available again; worker Agents keep their own behavior.
type ModelRecovery struct {
	// From is the configured model the conversation asked for; empty and "default" both mean the launcher default.
	// To is the model that answers after the switch.
	From string `json:"from"`
	To   string `json:"to"`
	// Choice is the execution identity From had when this chain began, preserved independently of the session's
	// current model and effort, which recovery sends can overwrite. Nil on records written before this field existed.
	Choice *ModelRecoveryChoice `json:"choice,omitempty"`
	// ProbeFrom is the concrete configured default used only for availability probes and unavailable-cache cleanup.
	// It never replaces From in the execution request, so returning does not pin a launcher default to a concrete model.
	ProbeFrom string `json:"probe_from,omitempty"`
	// Reason is one of the ModelRecoveryReason* values: why From could not answer.
	Reason string `json:"reason"`
	// At is when the node committed the switch to To.
	At time.Time `json:"at"`
	// ResetsAt is when the upstream said From becomes available again (a gateway quota's "available again at …"),
	// when it named one. Nil when the upstream gave no time; clients then offer a manual retry without a countdown.
	ResetsAt *time.Time `json:"resets_at,omitempty"`
	// Tried lists every model the recovery chain attempted, in order, including the configured model first.
	Tried []string `json:"tried,omitempty"`
	// ChainExhausted marks the final record when every model in the chain failed: the turn ends on the failure card,
	// which offers Retry and names the cause and ResetsAt. A later successful switch replaces it.
	ChainExhausted bool `json:"chain_exhausted,omitempty"`
	// Returning says From answered an availability probe: the conversation stays on To only until its next request,
	// which runs on From again. It makes the automatic return visible before the model actually changes.
	Returning bool `json:"returning,omitempty"`
}

// ModelRecovery Reason values.
const (
	// ModelRecoveryReasonSafeguards: the upstream answered with a safety-classifier refusal (stop_reason "refusal").
	ModelRecoveryReasonSafeguards = "safeguards_refusal"
	// ModelRecoveryReasonQuota: the gateway's account quota is exhausted (its quota_exhausted 429).
	ModelRecoveryReasonQuota = "quota_exhausted"
	// ModelRecoveryReasonRateLimit: ordinary throttling, not a quota window.
	ModelRecoveryReasonRateLimit = "rate_limited"
	// ModelRecoveryReasonServer: a 5xx/529 or another transient server failure.
	ModelRecoveryReasonServer = "server_error"
	// ModelRecoveryReasonUnavailable: the model is not served (a 404/model_not_found on a recovery-picked model).
	ModelRecoveryReasonUnavailable = "model_unavailable"
)

// MessageSource preserves an input's provenance without changing the model's role.
// ConversationID is a stable session id, never a peer's display name (Item.From).
type MessageSource struct {
	Origin         MessageOrigin `json:"origin,omitzero"`
	Kind           string        `json:"kind"`
	ConversationID string        `json:"conversation_id,omitempty"`
	MachineID      string        `json:"machine_id,omitempty"`
	Title          string        `json:"title,omitempty"`
	// Push is a scheduled input's delivery mode, persisted with the input so a queued user message cannot change it.
	// "asked" suppresses that run's normal completion; absent keeps the existing every-answer behavior.
	Push string `json:"push,omitempty"`
	// TurnID is the intent id Persona gave this message (assistant/turnctx): the turn it starts or joins is known by it,
	// and that turn's visibility stamp names it.
	TurnID string `json:"turn_id,omitempty"`
	// ScheduleRunID identifies the schedule run that sent this input or prompted its relay.
	ScheduleRunID string `json:"schedule_run_id,omitempty"`
}

// MessageOrigin keeps authorship, transport, visibility, and notification independent.
type MessageOrigin struct {
	Kind       string `json:"kind"`
	Transport  string `json:"transport"`
	Visibility string `json:"visibility"`
	Notify     string `json:"notify"`
}

const (
	A2ADeliveryPrefix   = "persona-a2a-" // Manager-assigned client message IDs for A2A deliveries.
	SourceConversation  = "conversation"
	SourcePatrol        = "patrol"
	SourceFollowup      = "followup"
	SourceSupervision   = "supervision"
	SourceRollover      = "rollover"
	SourceScheduledTask = "scheduled_task" // a scheduler outside Persona, e.g. a Codex heartbeat
	// SourceMeeting is a batch of a recorded meeting the session attends (docs/assistant/meeting-minutes.md "Feeding
	// the attending session"): other people's words, never the user's; Title is the meeting's name.
	SourceMeeting = "meeting"
	// SourceInbox is an external message delivered from the Inbox (for example via HTTP ingest); never the owner's words.
	SourceInbox = "inbox"
	// SourceRoom is what Persona brings into the conversation of a chat shared with a colleague: its new lines, the
	// colleague's among them; Title is the colleague's name.
	SourceRoom = "room"
)

// IsRollover recognizes both explicit brief requests and the source used by
// older nodes, which only enforce between-turn admission for supervision.
func (s *MessageSource) IsRollover() bool {
	if s == nil {
		return false
	}
	id, prefixed := strings.CutPrefix(s.TurnID, "rov_")
	return s.Kind == SourceRollover || s.Kind == SourceSupervision && prefixed && len(id) == 16 && strings.Trim(id, "0123456789abcdef") == ""
}

// SourceFromInjected upgrades existing metadata without guessing from ordinary text.
func SourceFromInjected(in *Injected) *MessageSource {
	if in == nil {
		return nil
	}
	kind := ""
	switch {
	case in.Kind == InjectedFollowup && (in.State == "daily" || in.State == "interval"):
		kind = SourcePatrol
	case in.Kind == InjectedFollowup:
		kind = SourceFollowup
	case in.Kind == InjectedSystem && in.State == "supervise":
		kind = SourceSupervision
	}
	if kind == "" {
		return nil
	}
	return &MessageSource{Kind: kind, Title: in.Title}
}

// Injected says what a message Persona wrote for the model is, for the apps to show one line instead of it.
type Injected struct {
	Decisions []ResumedDecision `json:"decisions,omitempty"`
	// Level classifies supervision: info updates only, triage folds the turn, user is visible.
	Level   string `json:"level,omitempty"`
	Kind    string `json:"kind"`              // InjectedTaskNotice | InjectedFollowup | InjectedSystem
	State   string `json:"state,omitempty"`   // task_notice: done|needs|interrupted|failed; followup: once|daily|interval|wake; system: lost_tasks|supervise|inbox|ask_answered|ask_expired|ask_closed
	Title   string `json:"title,omitempty"`   // the task's, the scheduled task's, the inbox item's, what a woken agent waits for, or a question's answers
	Machine string `json:"machine,omitempty"` // task_notice: where its agent runs (a name)
	TodoID  string `json:"todo_id,omitempty"` // task_notice: the task, when the hub can tell
	Line    string `json:"line"`              // the one line to show
	Detail  string `json:"detail,omitempty"`  // followup once|daily|interval: what the task asks, as the user wrote it
}

// Injected kinds.
const (
	InjectedTaskNotice = "task_notice"
	InjectedFollowup   = "followup"
	InjectedSystem     = "system"
)

// Compact says how a compaction came about: Trigger "manual" (/compact) or "auto", and the context's size before it.
type Compact struct {
	Trigger   string `json:"trigger,omitempty"`
	PreTokens int    `json:"pre_tokens,omitempty"`
}

// Compaction states.
const (
	CompactionRunning = "running"
	CompactionDone    = "done"
	CompactionFailed  = "failed"
)

// Compaction is a compaction the user asked for: State running, done or failed (Error says why).
type Compaction struct {
	State      string     `json:"state"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// TurnDuration preserves a recorded whole-turn duration and its native association.
type TurnDuration struct {
	DurationMS int64  `json:"duration_ms"`
	Source     string `json:"source"`
	TurnID     string `json:"turn_id,omitempty"`
	ParentUUID string `json:"parent_uuid,omitempty"`
	UserItemID string `json:"user_item_id,omitempty"`
}

// TaskNote is what a <task-notification> says, read from the notification alone (the call it came from is found by
// the app, through TaskID / ToolUseID): a command run in the background finishing, a Monitor's event or its end, a
// subagent finishing. Title, Detail and Text come decoded (Claude Code writes &gt; &lt; &amp; in them).
type TaskNote struct {
	Kind   string `json:"kind"`             // shell | monitor | agent | workflow | task (anything else)
	Status string `json:"status,omitempty"` // running | completed | failed | killed | stopped | event | ended | waiting
	// Title: the call's description, or the first line of its command when it had none.
	Title      string `json:"title"`
	TaskID     string `json:"task_id,omitempty"`
	ToolUseID  string `json:"tool_use_id,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	OutputFile string `json:"output_file,omitempty"`
	// Detail: a Monitor's event, a subagent's result, or a command's whole text when the title is only its first line.
	Detail string `json:"detail,omitempty"`
}

// WorkReceipt is the result of a Persona dispatch. The outer MCP
// structuredContent object carries it under persona_work_receipt. A refused
// call's error result carries only V, Tool, ErrorCode and Reason (WorkRefusal): Reason is the refusal in the owner's
// words, for the apps to show, and may stand alone when the refusal has no code.
type WorkReceipt struct {
	V            int    `json:"v"`
	Tool         string `json:"tool"`
	MachineID    string `json:"machine_id,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	SessionTitle string `json:"session_title,omitempty"`
	InputID      string `json:"input_id,omitempty"`
	// InteractionID identifies an answer that did not enqueue a conversation input.
	InteractionID string          `json:"interaction_id,omitempty"`
	At            string          `json:"at,omitempty"`
	Delivery      string          `json:"delivery,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	TodoID        string          `json:"todo_id,omitempty"`
	PlanID        string          `json:"plan_id,omitempty"`
	TodoIDs       []string        `json:"todo_ids,omitempty"`
	Count         int             `json:"count,omitempty"`
	ErrorCode     string          `json:"error_code,omitempty"`
	ErrorDetails  json.RawMessage `json:"error_details,omitempty"`
	// QueuedBehind: a task queued for a busy Agent waits behind this to-do; its message goes by itself once that closes.
	// Delivery reads accepted. Absent from older managers, and dropped by older nodes.
	QueuedBehind string `json:"queued_behind,omitempty"`
}

// WorkOperation is the outcome of a tool call at its stable native identity.
type WorkOperation struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Outcome  string   `json:"outcome"`
	Evidence string   `json:"evidence"`
	InputID  string   `json:"input_id,omitempty"`
	PlanID   string   `json:"plan_id,omitempty"`
	TodoIDs  []string `json:"todo_ids,omitempty"`
	// A send's resolved target comes from the delivery receipt, independently of the call's original address.
	MachineID    string    `json:"machine_id,omitempty"`
	SessionID    SessionID `json:"session_id,omitempty"`
	SessionTitle string    `json:"session_title,omitempty"`
}

// WorkReceipt.ErrorCode values: what a refused agent_send or task_plan call is about, for the apps' own words. A
// newer manager may send others; a reader shows the refusal's text for a code it does not know.
const (
	WorkErrorLeaderBusy       = "leader_busy"          // older managers: the to-do's current leader still runs or has queued messages
	WorkErrorLeaderChanged    = "leader_changed"       // older managers: replace_leader names another Agent than the current leader
	WorkErrorSupervision      = "supervision_conflict" // the call's supervision differs from the to-do's
	WorkErrorTodoClosed       = "todo_closed"          // the to-do, or the request a piece joins, is closed
	WorkErrorQueueUncleared   = "queue_uncleared"      // a stop could not cancel the Agent's queued messages
	WorkErrorTooLong          = "too_long"             // an argument is over its length or count
	WorkErrorDependencyCycle  = "dependency_cycle"     // tasks would wait for each other: by their after links, or for the Agents they name
	WorkErrorComputer         = "computer_unavailable" // the named computer is not one the assistant can use
	WorkErrorInvalidArguments = "invalid_arguments"    // an argument is missing, of the wrong kind or not allowed
	WorkErrorAgentBusy        = "agent_busy"           // the Agent is on another task it cannot take this one beside
	WorkErrorAgentOffered     = "agent_offered"        // somebody already knows a task's subject: the caller chooses who does it
	WorkErrorViewOnly         = "view_only"            // Persona cannot send to the Agent
	WorkErrorResumeRefused    = "resume_refused"       // the stopped Agent is not the caller's to resume
	// WorkErrorRoleEscalation: the derived role would give the new Agent more than the caller holds.
	WorkErrorRoleEscalation = "role_escalation_refused"
)

// WorkRefusal is a refusal of agent_send or task_plan with the code its error receipt carries.
type WorkRefusal struct {
	Code string
	Err  error
}

func (e *WorkRefusal) Error() string { return e.Err.Error() }
func (e *WorkRefusal) Unwrap() error { return e.Err }

// RefuseWork gives err the code of its refusal; a nil err stays nil.
func RefuseWork(code string, err error) error {
	if err == nil {
		return nil
	}
	return &WorkRefusal{Code: code, Err: err}
}

// workRefusalRank orders the codes of a refusal with several problems (a plan's): the one to say first.
var workRefusalRank = []string{WorkErrorTooLong, WorkErrorDependencyCycle, WorkErrorComputer, WorkErrorInvalidArguments}

// WorkRefusalCode is the code of err's refusal; "" when it has none. Of several, the first by workRefusalRank, else the
// first found.
func WorkRefusalCode(err error) string {
	best, rank := "", len(workRefusalRank)+1
	var walk func(error)
	walk = func(err error) {
		switch e := err.(type) {
		case nil:
		case *WorkRefusal:
			r := slices.Index(workRefusalRank, e.Code)
			if r < 0 {
				r = len(workRefusalRank)
			}
			if r < rank {
				best, rank = e.Code, r
			}
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				walk(child)
			}
		default:
			walk(errors.Unwrap(err))
		}
	}
	walk(err)
	return best
}

// ToolOutcome is what a tool call came to, on its tool_result item (Item.Outcome; AGENTS/protocol/protocol.md "Tool
// outcomes"): read by the node from the runtime's own record of the call (Claude Code's toolUseResult, a Codex
// command's exit code and duration) and from the fixed words a result starts with, so the apps need not guess from
// the text. Every field is optional: absent means the record did not say. It stays small: Tail and Patch are capped
// (transcript/outcome.go) and nothing big the runtime keeps (a file's whole text, a command's whole output) is copied.
type ToolOutcome struct {
	Status string `json:"status,omitempty"` // OutcomeOK, OutcomeFailed…
	// ExitCode: the command's exit code, as recorded (Codex, 0 included) or as a failed Claude Bash result opens with
	// it ("Exit code 2").
	ExitCode *int `json:"exit_code,omitempty"`
	// DurationMS: how long the call ran, when the runtime recorded it (a Codex command, Claude's WebFetch).
	DurationMS *int64 `json:"duration_ms,omitempty"`
	// Tail: the output's last lines, only when the page cut Text (it keeps the first 4 KB): where a build or a test
	// run says what failed. At most 30 lines and 2 KB, starting on a whole line, none of it inside the page's head.
	Tail string `json:"tail,omitempty"`
	// Persisted: Claude Code saved an output too big for the model to a file; Text has only its preview.
	Persisted *OutcomePersisted `json:"persisted,omitempty"`
	// Patch: an edit's change as unified diff hunks ("@@ -12,7 +12,8 @@" headers, the file's real line numbers) for
	// Files[0], at most 8 KB of whole lines; PatchCut says lines were left out past that (each hunk's header counts
	// the lines it kept).
	Patch    string        `json:"patch,omitempty"`
	PatchCut bool          `json:"patch_cut,omitempty"`
	Files    []OutcomeFile `json:"files,omitempty"`
	Git      *OutcomeGit   `json:"git,omitempty"`
	Read     *OutcomeRead  `json:"read,omitempty"`
	// Answers: AskUserQuestion's answers, question → answer as the runtime recorded them (each cut to 1 KB).
	Answers map[string]string `json:"answers,omitempty"`
}

// Outcome statuses. A call that did not run is denied (a permission said no: the user, a rule, a hook, auto mode) or
// blocked (the runtime refused it: bad input, a guard); one that ran is ok, failed, no_match (a search that found
// nothing, not an error), interrupted (stopped mid-way), timed_out (it outran its timeout; Claude Code then moves it
// to the background) or background (it goes on in the background, its task's notice reports the end).
const (
	OutcomeOK          = "ok"
	OutcomeFailed      = "failed"
	OutcomeNoMatch     = "no_match"
	OutcomeDenied      = "denied"
	OutcomeBlocked     = "blocked"
	OutcomeInterrupted = "interrupted"
	OutcomeTimedOut    = "timed_out"
	OutcomeBackground  = "background"
)

// OutcomePersisted is where Claude Code saved a tool's whole output (on the machine the agent runs on) and its size
// in bytes when recorded.
type OutcomePersisted struct {
	Path string `json:"path"`
	Size int64  `json:"size,omitempty"`
}

// OutcomeFile is a file an edit changed: lines added and deleted, counted over the whole change (not only the part
// Patch kept); Created for a file the call wrote new.
type OutcomeFile struct {
	Path    string `json:"path"`
	Adds    int    `json:"adds,omitempty"`
	Dels    int    `json:"dels,omitempty"`
	Created bool   `json:"created,omitempty"`
}

// OutcomeGit is what a command did in git, as Claude Code recorded it (gitOperation).
type OutcomeGit struct {
	Commit *OutcomeCommit `json:"commit,omitempty"`
	Push   *OutcomePush   `json:"push,omitempty"`
	PR     *OutcomePR     `json:"pr,omitempty"`
	Branch *OutcomeBranch `json:"branch,omitempty"`
}

type OutcomeCommit struct {
	SHA    string `json:"sha"`
	Branch string `json:"branch,omitempty"`
	Kind   string `json:"kind,omitempty"` // committed | amended | cherry-picked, as recorded
}

type OutcomePush struct {
	Branch string `json:"branch,omitempty"`
}

type OutcomePR struct {
	Number int    `json:"number,omitempty"`
	URL    string `json:"url,omitempty"`
	Action string `json:"action,omitempty"` // created | edited | closed…, as recorded
}

type OutcomeBranch struct {
	Ref    string `json:"ref,omitempty"`
	Action string `json:"action,omitempty"` // merged | rebased, as recorded
}

// OutcomeRead is the part of a file a Read returned: from line Start, Lines lines of Total; Unchanged when the
// runtime returned nothing because the file had not changed since the agent last read it.
type OutcomeRead struct {
	Start     int  `json:"start,omitempty"`
	Lines     int  `json:"lines,omitempty"`
	Total     int  `json:"total,omitempty"`
	Unchanged bool `json:"unchanged,omitempty"`
}
