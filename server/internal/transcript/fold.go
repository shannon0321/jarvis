package transcript

import (
	"cmp"
	"slices"
	"sort"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// A run of work shorter than this (and lighter than foldMinBytes) stays on the page: opening it would cost a round
// trip for a few hundred bytes.
const (
	foldMinItems             = 3
	foldMinBytes             = 4 * 1024
	foldThinkingPreviewChars = 512
)

// FoldWork replaces each run of the agent's work in a page — tool calls with their results and images, and thoughts —
// with one KindFold item that counts it (proto.Fold). The prompts, everything the agent said (Codex commentary
// included: the chat keeps every piece of an answer in the open, in order) and notices stay as they are, and a run
// ends at each of them. A long Codex exchange made the phone's first page 1400 rows and a megabyte of it
// (AGENTS/protocol/protocol.md "Folded work").
//
// A call whose result is not in the page (still running) and a result whose call is not (on an older page) are not
// folded: the app pairs them with what comes later or earlier, and a fold hides them from that.
func FoldWork(items []proto.Item) []proto.Item {
	results, cards := map[string]*proto.Item{}, map[string]bool{}
	taskUses := map[string]proto.Item{}
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case proto.KindToolUse:
			taskUses[it.ToolUseID] = *it
			agent := it.ToolName == "Agent" || it.ToolName == "Task"
			if it.Facets != nil {
				agent = it.Facets.Subagent != nil || turnmodel.ToolKind(*it) == proto.ToolKindAgent
			}
			if agent || it.Facets != nil && it.Facets.Collaboration != nil ||
				turnmodel.HasWorkProcessCard(it) {
				cards[it.ToolUseID] = true
			}
		case proto.KindToolResult:
			results[it.ToolUseID] = it
			if it.WorkReceipt != nil && it.ToolUseID != "" {
				cards[it.ToolUseID] = true
			}
		}
	}
	inFold := func(index int) bool {
		it := items[index]
		if it.TurnEndedAt != nil || it.Facets != nil && it.Facets.Plan != nil {
			return false
		}
		switch it.Kind {
		case proto.KindThinking:
			return true
		case proto.KindToolUse, proto.KindToolResult, proto.KindImage: // a tool's image goes with its call
			// Keep card calls and results on the page so a work summary can describe them before opening.
			use, hasUse := taskUses[it.ToolUseID]
			result, hasResult := results[it.ToolUseID]
			return it.ToolUseID != "" && hasUse && hasResult && !cards[it.ToolUseID] &&
				!(use.Facets != nil && use.Facets.Plan != nil) &&
				!(result.Facets != nil && (result.Facets.Artifact != nil || result.Facets.Plan != nil || result.Facets.Collaboration != nil))
		}
		return false
	}
	out := make([]proto.Item, 0, len(items))
	for i := 0; i < len(items); {
		if !inFold(i) {
			out = append(out, items[i])
			i++
			continue
		}
		j, size := i, 0
		for j < len(items) && inFold(j) {
			size += len(items[j].Text) + len(items[j].ToolInput)
			j++
		}
		if j-i < foldMinItems && size < foldMinBytes {
			out = append(out, items[i:j]...)
		} else {
			it := fold(items[i:j])
			it.Fold.Tasks = foldTaskSnapshots(items[i:j], taskUses)
			it.Fold.Images = ViewedImages(items[i:j], taskUses)
			it.Fold.SupervisionUser = supervisionUserAction(items[i:j], taskUses)
			it.Fold.Activity = foldActivity(items[i:j], results)
			out = append(out, it)
		}
		i = j
	}
	return out
}

func fold(run []proto.Item) proto.Item {
	first, last := run[0], run[len(run)-1]
	fo := &proto.Fold{Items: len(run), Until: last.TS, ThroughSeq: last.Seq, ThroughID: last.ID, ToolNames: []string{}}
	latestThought := -1
	var firstTTFT *int64
	for i, it := range run {
		if firstTTFT == nil && it.TTFTMS != nil {
			firstTTFT = it.TTFTMS
		}
		switch {
		case it.Kind == proto.KindToolUse:
			fo.Tools++
			if it.ToolName != "" && len(fo.ToolNames) < proto.FoldToolNamesMax && !slices.Contains(fo.ToolNames, it.ToolName) {
				fo.ToolNames = append(fo.ToolNames, it.ToolName)
			}
		case it.Kind == proto.KindToolResult && it.IsError:
			fo.Errors++
		case it.Kind == proto.KindThinking && strings.TrimSpace(it.Text) != "":
			fo.Thoughts++
			latestThought = i
		}
		if it.TS.After(fo.Until) {
			fo.Until = it.TS
		}
	}
	if latestThought >= 0 {
		fo.LatestThinking = thinkingPreview(run[latestThought])
	}
	if fo.Tools == 1 {
		fo.Command = foldCommand(run)
	}
	fo.Changes = foldChanges(run)
	fo.Usage = foldUsage(run)
	fo.Sources = foldSources(run)
	return proto.Item{ID: "fold:" + first.ID, Seq: first.Seq, TS: first.TS, Role: "assistant", Kind: proto.KindFold, Fold: fo, TTFTMS: proto.CloneTTFTMS(firstTTFT)}
}

// foldCommand returns the only call of a run when that call is a command, else nil.
func foldCommand(run []proto.Item) *proto.FoldCommand {
	use := run[slices.IndexFunc(run, func(it proto.Item) bool { return it.Kind == proto.KindToolUse })]
	line := []rune(turnmodel.ToolInputField(use, "command"))
	if len(line) == 0 || turnmodel.ToolKind(use) != proto.ToolKindExecute {
		return nil
	}
	command := &proto.FoldCommand{Line: string(line[:min(len(line), proto.FoldCommandMax)])}
	for _, it := range run {
		if it.Kind != proto.KindToolResult || it.ToolUseID != use.ToolUseID {
			continue
		}
		if !use.TS.IsZero() && !it.TS.Before(use.TS) {
			command.DurationMS = new(it.TS.Sub(use.TS).Milliseconds())
		}
		if o := it.Outcome; o != nil {
			command.Status, command.DurationMS = o.Status, cmp.Or(o.DurationMS, command.DurationMS)
		}
	}
	return command
}

func thinkingPreview(it proto.Item) *proto.Item {
	preview := &proto.Item{ID: it.ID, Seq: it.Seq, TS: it.TS, Role: it.Role, Kind: it.Kind, Text: it.Text, FullSize: it.FullSize}
	text := []rune(it.Text)
	if len(text) > foldThinkingPreviewChars {
		preview.Text = string(text[:foldThinkingPreviewChars-1]) + "…"
		preview.FullSize = max(preview.FullSize, len(it.Text))
	}
	return preview
}

// FoldWorkRange optionally isolates the original edge blocks before folding their source range.
func FoldWorkRange(items []proto.Item, fromSeq, throughSeq int, more bool, fromID, throughID string) ([]proto.Item, bool) {
	if fromID != "" {
		i := slices.IndexFunc(items, func(item proto.Item) bool { return item.Seq == fromSeq && item.ID == fromID })
		if i < 0 {
			return nil, false
		}
		items = items[i:]
	}
	if throughID != "" && !more {
		i := slices.IndexFunc(items, func(item proto.Item) bool { return item.Seq == throughSeq && item.ID == throughID })
		if i < 0 {
			return nil, false
		}
		items = items[:i+1]
	}
	return FoldWork(items), true
}

// Range returns the items of lines fromSeq through throughSeq, at most about limit of them (whole lines); more says
// the range goes on after the last one. It is how a fold is opened.
func (f *File) Range(fromSeq, throughSeq, limit int) ([]proto.Item, bool) {
	items, more, _ := f.RangeSpan(fromSeq, throughSeq, limit)
	return items, more
}

// RangeSpan also returns the history and last line covered by this read.
func (f *File) RangeSpan(fromSeq, throughSeq, limit int) ([]proto.Item, bool, Span) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureAfter(fromSeq - 1)
	i := sort.Search(len(f.items), func(k int) bool { return f.items[k].Seq >= fromSeq })
	end := i
	for end < len(f.items) && f.items[end].Seq <= throughSeq && end-i < limit {
		end++
	}
	for end > i && end < len(f.items) && f.items[end].Seq == f.items[end-1].Seq { // never split a line
		end++
	}
	more := end < len(f.items) && f.items[end].Seq <= throughSeq
	span := Span{History: f.history(), From: fromSeq - 1, To: throughSeq}
	if more && end > i {
		span.To = f.items[end-1].Seq
	}
	return append([]proto.Item(nil), f.items[i:end]...), more, span
}

// ConsumedResults pairs calls within a single exchange. Only a final answer
// followed by a later input proves consumption. A split, duplicate, attachment
// or ambiguous outcome leaves the original pair intact.
func ConsumedResults(items []proto.Item, source, history string) map[int]string {
	if source == "" {
		return nil
	}
	type pair struct {
		call, result, turn int
		skip               bool
	}
	calls := map[string]*pair{}
	answers := map[int]int{}
	turn := 0
	for i, it := range items {
		if it.Kind == proto.KindText {
			if it.Role == "user" && !it.Queued {
				turn++
			}
			if it.Role == "assistant" && !it.Narration && strings.TrimSpace(it.Text) != "" {
				answers[turn] = i
			}
		}
		id := it.ToolUseID
		if id == "" {
			continue
		}
		p := calls[id]
		if p == nil {
			p = &pair{call: -1, result: -1, turn: turn}
			calls[id] = p
		}
		if p.turn != turn || it.Image != nil || it.Task != nil || it.Visualization != nil || it.Stored != nil && !it.Stored.Complete || it.Facets != nil && (it.Facets.Artifact != nil || it.Facets.Plan != nil || it.Facets.Collaboration != nil || it.Facets.Interaction != nil || it.Facets.Subagent != nil) {
			p.skip = true
		}
		switch it.Kind {
		case proto.KindToolUse:
			if p.call >= 0 || it.Role != "assistant" {
				p.skip = true
			}
			p.call = i
		case proto.KindToolResult:
			if p.call < 0 || p.result >= 0 {
				p.skip = true
			}
			p.result = i
		default:
			p.skip = true
		}
	}
	refs := map[int]string{}
	for id, p := range calls {
		if p.skip || p.call < 0 || p.result <= p.call || p.turn >= turn || answers[p.turn] <= p.result {
			continue
		}
		call, it := items[p.call], items[p.result]
		if it.ID == "" || it.IsError || max(len(it.Text), it.FullSize) <= foldMinBytes || it.Outcome == nil {
			continue
		}
		o := it.Outcome
		if o.Status != proto.OutcomeOK || o.ExitCode != nil && *o.ExitCode != 0 || o.Persisted != nil || o.Patch != "" {
			continue
		}
		if call.Stored != nil && it.Stored != nil && (call.Stored.History != it.Stored.History || call.Stored.SessionID != it.Stored.SessionID || call.Stored.MachineID != it.Stored.MachineID) {
			continue
		}
		if ref := resultReference(source, history, id, call.ToolName, it); len(ref) < len(it.Text) {
			refs[p.result] = ref
		}
	}
	return refs
}

// AgeResults is a presentation copy only. Full reads use the original item ID.
func AgeResults(items []proto.Item, source, history string) []proto.Item {
	refs := ConsumedResults(items, source, history)
	if len(refs) == 0 {
		return items
	}
	out := slices.Clone(items)
	for i, ref := range refs {
		out[i].FullSize = max(out[i].FullSize, len(out[i].Text))
		out[i].Text = ref
	}
	return out
}
