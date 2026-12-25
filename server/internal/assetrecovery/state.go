package assetrecovery

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const maxPromptRunes = 16384

// Strategy identifies how the polluted turn was isolated before retrying.
const (
	StrategyNone        = "none"
	StrategyRollback    = "thread_rollback"
	StrategyCleanThread = "clean_thread"
)

// Outcome describes the terminal state of one recovery attempt or budget check.
const (
	OutcomeRetrying  = "retrying"
	OutcomeExhausted = "exhausted"
	OutcomeFailed    = "failed"
	OutcomeCancelled = "cancelled"
)

// Event reports sanitized observability metadata for restricted-asset recovery.
// It never carries raw gateway error bodies, credentials, or user prompts.
type Event struct {
	SessionID   string
	Launcher    string
	Model       string
	Effort      string
	ThreadID    string
	NewThreadID string
	FailedTurn  string
	Strategy    string
	Outcome     string
	Attempt     int
	MaxRetries  int
	EntityCount int
	Reason      string
}

// Decision captures the outcome of evaluating a failed turn against a Matcher.
type Decision struct {
	Matched    bool
	Retry      bool
	Exhausted  bool
	Attempt    int
	MaxRetries int
	Entities   []string
}

type rawRedaction struct {
	raw      string
	defanged string
	isURL    bool
}

// Tracker maintains per-session prompt context and retry budgets for
// restricted-asset recovery. Callers serialize access under their session mutex.
type Tracker struct {
	initialPrompt   string
	activePrompt    string
	activeImages    []proto.Image
	attempts        int
	blocked         []string
	rawRedactions   []rawRedaction
	lastErrorDetail string
}

// RecordUserInput captures a new user turn prompt and resets the per-request
// retry counter and accumulated skip list.
func (t *Tracker) RecordUserInput(prompt string, images []proto.Image) {
	cleaned := clipPrompt(prompt)
	if cleaned != "" && t.initialPrompt == "" {
		t.initialPrompt = cleaned
	}
	t.activePrompt = cleaned
	t.activeImages = slices.Clone(images)
	t.attempts = 0
	t.blocked = nil
	t.rawRedactions = nil
	t.lastErrorDetail = ""
}

// AppendUserInput incorporates steered user text into the active turn context
// so a subsequent rollback preserves the user's follow-up instruction.
func (t *Tracker) AppendUserInput(prompt string, images []proto.Image) {
	cleaned := clipPrompt(prompt)
	if cleaned != "" {
		if t.initialPrompt == "" {
			t.initialPrompt = cleaned
		}
		if t.activePrompt == "" {
			t.activePrompt = cleaned
		} else {
			t.activePrompt = clipPrompt(t.activePrompt + "\n\n" + cleaned)
		}
	}
	if len(images) > 0 {
		t.activeImages = append(slices.Clone(t.activeImages), images...)
	}
}

// NoteInitialPrompt records the earliest user prompt loaded from thread history
// when a session is resumed before receiving a new user input.
func (t *Tracker) NoteInitialPrompt(prompt string) {
	if t.initialPrompt != "" {
		return
	}
	if cleaned := clipPrompt(prompt); cleaned != "" {
		t.initialPrompt = cleaned
	}
}

// NoteTurnStarted clears per-turn transient error details when a new turn begins.
func (t *Tracker) NoteTurnStarted() {
	t.lastErrorDetail = ""
}

// NoteTurnErrorDetail records unretried error details emitted before turn completion.
func (t *Tracker) NoteTurnErrorDetail(parts ...string) {
	combined := CombineErrorText(append([]string{t.lastErrorDetail}, parts...)...)
	if combined != "" {
		t.lastErrorDetail = combined
	}
}

// NoteTurnSucceeded clears retry state once a turn completes cleanly.
func (t *Tracker) NoteTurnSucceeded() {
	t.attempts = 0
	t.blocked = nil
	t.rawRedactions = nil
	t.lastErrorDetail = ""
}

// ActiveImages returns a copy of any images attached to the failing user turn.
func (t *Tracker) ActiveImages() []proto.Image {
	return slices.Clone(t.activeImages)
}

// EvaluateFailure checks whether a failed turn matches matcher and advances the
// retry budget if a retry is permitted.
func (t *Tracker) EvaluateFailure(matcher *Matcher, turnErrorParts ...string) Decision {
	if matcher == nil {
		return Decision{}
	}
	parts := make([]string, 0, len(turnErrorParts)+1)
	parts = append(parts, turnErrorParts...)
	if t.lastErrorDetail != "" {
		parts = append(parts, t.lastErrorDetail)
	}
	combined := CombineErrorText(parts...)
	extracted, matched := matcher.matchDetailed(combined)
	if !matched {
		return Decision{}
	}
	maxRetries := matcher.MaxRetries()
	if t.attempts >= maxRetries {
		return Decision{
			Matched:    true,
			Exhausted:  true,
			Attempt:    t.attempts,
			MaxRetries: maxRetries,
			Entities:   slices.Clone(t.blocked),
		}
	}
	t.attempts++
	t.mergeExtracted(extracted)
	return Decision{
		Matched:    true,
		Retry:      true,
		Attempt:    t.attempts,
		MaxRetries: maxRetries,
		Entities:   slices.Clone(t.blocked),
	}
}

// BuildRetryPrompt renders the English retry prompt with cumulative redacted
// skip summaries and clean user task context. Any raw URLs or full identifiers
// passed in entities or echoed inside user task context are redacted so the
// retry turn never re-triggers upstream policy filters.
func (t *Tracker) BuildRetryPrompt(cleanThread bool, entities []string) string {
	sanitized := make([]string, 0, len(entities))
	seen := make(map[string]bool, len(entities))
	redactions := slices.Clone(t.rawRedactions)
	for _, entity := range entities {
		if len(sanitized) >= maxEntities {
			break
		}
		ent, ok := defangCandidate(entity)
		if !ok || ent.defanged == "" {
			continue
		}
		if ent.raw != "" {
			redactions = appendRedaction(redactions, ent)
		}
		if seen[ent.defanged] {
			continue
		}
		seen[ent.defanged] = true
		sanitized = append(sanitized, ent.defanged)
	}
	data := prompts.CodexRestrictedAssetRetry{
		Entities:    sanitized,
		CleanThread: cleanThread,
	}
	if cleanThread {
		data.InitialTask = redactPromptText(t.initialPrompt, redactions)
		if t.activePrompt != "" && t.activePrompt != t.initialPrompt {
			data.CurrentRequest = redactPromptText(t.activePrompt, redactions)
		}
	} else {
		data.CurrentRequest = redactPromptText(t.activePrompt, redactions)
	}
	return prompts.RenderCodexRestrictedAssetRetry(data)
}

// NoticeItem constructs a sanitized system notice item for session transcripts.
func NoticeItem(at time.Time, dialect, strategy string, attempt, maxRetries, entityCount int) proto.Item {
	return proto.Item{
		TS:   at.UTC(),
		Role: "system",
		Kind: proto.KindNotice,
		Facets: &proto.ItemFacets{
			Native: &proto.NativeRef{Agent: dialect, Type: "restricted_asset_recovery"},
			Notice: &proto.NoticeFacet{
				Code:     proto.NoticeCodeRetrying,
				Severity: proto.NoticeSeverityInfo,
				Args: map[string]string{
					"reason":        "restricted_asset_recovery",
					"strategy":      strategy,
					"attempt":       strconv.Itoa(attempt),
					"max_retries":   strconv.Itoa(maxRetries),
					"skipped_count": strconv.Itoa(entityCount),
				},
			},
		},
	}
}

func (t *Tracker) mergeExtracted(extracted []extractedEntity) {
	for _, ent := range extracted {
		if ent.defanged == "" {
			continue
		}
		if !slices.Contains(t.blocked, ent.defanged) {
			if len(t.blocked) >= maxEntities {
				continue
			}
			t.blocked = append(t.blocked, ent.defanged)
		}
		t.rawRedactions = appendRedaction(t.rawRedactions, ent)
	}
}

func appendRedaction(dst []rawRedaction, ent extractedEntity) []rawRedaction {
	add := func(raw string, isURL bool) {
		if raw == "" || ent.defanged == "" {
			return
		}
		for _, existing := range dst {
			if existing.raw == raw {
				return
			}
		}
		dst = append(dst, rawRedaction{raw: raw, defanged: ent.defanged, isURL: isURL})
	}
	add(ent.raw, ent.isURL)
	if ent.baseURL != "" && ent.baseURL != ent.raw {
		add(ent.baseURL, ent.isURL)
	}
	return dst
}

func redactPromptText(text string, redactions []rawRedaction) string {
	if text == "" || len(redactions) == 0 {
		return text
	}
	ordered := slices.Clone(redactions)
	slices.SortFunc(ordered, func(a, b rawRedaction) int {
		return cmp.Compare(len(b.raw), len(a.raw))
	})
	out := text
	for _, r := range ordered {
		if r.raw == "" || r.defanged == "" {
			continue
		}
		if r.isURL {
			out = replaceURLToken(out, r.raw, r.defanged)
			continue
		}
		if len([]rune(r.raw)) < 6 {
			continue
		}
		out = strings.ReplaceAll(out, r.raw, r.defanged)
	}
	return out
}

func clipPrompt(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	return textfmt.Clip(trimmed, maxPromptRunes)
}
