package agy

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type mappedCall struct {
	name, callID string
	args         toolArgs
	item         int
}

type stepMapping struct {
	turnID                   string
	roomTurn                 bool
	afterWork                bool
	wake                     []int
	calls                    []*mappedCall
	plannerSeq, foreignSlots int
	tasks                    map[string]launch
	subagents                map[string]bool
}

func (h *Projection) continueProjection(before *Projection) {
	if len(before.mapping.calls) == 0 && len(before.mapping.wake) == 0 && before.appendLease.CompareAndSwap(false, true) {
		// Readers see only the published length. One successor may use its spare capacity.
		h.items = before.items
	} else {
		h.items = slices.Clone(before.items)
	}
	h.unhandled = slices.Clone(before.unhandled)
	h.seq, h.usage = before.seq, before.usage
	h.summary, h.summarySeq = before.summary, before.summarySeq
	h.lastText, h.firstAt = before.lastText, before.firstAt
	h.doing, h.doingAt, h.lastStepAt = before.doing, before.doingAt, before.lastStepAt
	h.turnError, h.turnErrorAfterWork = before.turnError, before.turnErrorAfterWork
	h.invokesChild, h.children = before.invokesChild, maps.Clone(before.children)
	h.outputs, h.media = before.outputs.fork(), maps.Clone(before.media)
	h.stepHashes, h.turns = before.stepHashes.fork(), before.turns
	h.appendDelta = projectionDelta{previousRevision: before.rev, previousSeq: before.seq}
	next := *before.mapping
	next.tasks, next.subagents = maps.Clone(next.tasks), maps.Clone(next.subagents)
	next.wake = slices.Clone(next.wake)
	for _, call := range next.calls {
		if call != nil {
			item := &h.items[call.item]
			item.Facets = new(*item.Facets)
			item.Facets.Tool = new(*item.Facets.Tool)
		}
	}
	h.mapping = &next
}

func (h *Projection) addStepHash(seq int, record [32]byte) {
	if h.rowOnly {
		return
	}
	prior, _ := h.stepHashes.get(seq, uint64(seq))
	h.stepHashes.set(seq, uint64(seq), mixHash(prior, record))
	if seq <= h.appendDelta.previousSeq {
		h.appendDelta.changed = append(h.appendDelta.changed, seq)
	}
}

var (
	settingsChange = lazyre.New(`(?s)<USER_SETTINGS_CHANGE>\s*(.*?)\s*</USER_SETTINGS_CHANGE>`)
	embeddedUUID   = lazyre.New(`(?i)\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`)
)

func (h *Projection) mapSteps(steps []agyStep, fallback time.Time) {
	if len(steps) == 0 {
		return
	}
	if h.mapping == nil {
		h.mapping = &stepMapping{tasks: make(map[string]launch), subagents: make(map[string]bool)}
	}
	turnID, afterWork, wake, calls := h.mapping.turnID, h.mapping.afterWork, h.mapping.wake, h.mapping.calls
	roomTurn := h.mapping.roomTurn
	plannerSeq, foreignSlots, tasks, subagents := h.mapping.plannerSeq, h.mapping.foreignSlots, h.mapping.tasks, h.mapping.subagents
	var silentRestarts map[string]bool
	doing := -1 // the latest tool call of these steps with nothing said after it
	said := func() { doing, h.doing, h.doingAt = -1, "", time.Time{} }
	for _, step := range steps {
		h.seq = max(h.seq, step.seq)
		at := nativeTime(step.CreatedAt)
		if !at.IsZero() && at.After(h.lastStepAt) {
			h.lastStepAt = at
		}
		if at.IsZero() {
			h.fallbackTimes = true
			at = fallback
		}
		add := func(suffix, role, kind, text string) *proto.Item {
			h.items = append(h.items, proto.Item{ID: step.key + "#" + suffix, Seq: step.seq, Role: role, Kind: kind, TS: at, Text: text,
				Facets: &proto.ItemFacets{TurnID: turnID, Native: &proto.NativeRef{Agent: "agy", Type: step.Type}}})
			return &h.items[len(h.items)-1]
		}
		inputVia := proto.InputViaTyped
		if step.steer {
			inputVia = proto.InputViaSteer
		}
		addMedia := func(role, toolUseID, clientMsgID string, attached map[string]bool, originalSlots int) {
			if h.rowOnly {
				return
			}
			var entries []json.RawMessage
			if len(step.Media) == 0 || json.Unmarshal(step.Media, &entries) != nil {
				return
			}
			matchedSlots := make(map[int]bool)
			for index, entry := range entries {
				var media agyMedia
				if json.Unmarshal(entry, &media) != nil || !media.isImage() || attached[agyImagePath(media.URI)] {
					continue
				}
				suffix := "media" + strconv.Itoa(index)
				duplicate := false
				if role == "user" {
					path, slot := media.userUpload(h.source, index)
					if attached[path] {
						continue
					}
					if slot >= 0 && slot < originalSlots && !matchedSlots[slot] {
						matchedSlots[slot], duplicate = true, true
					}
				}
				media = media.in(h.source)
				// Keep cached item links readable without publishing a second image.
				if h.media == nil {
					h.media = make(map[string]agyMedia)
				}
				h.media[step.key+"#"+suffix] = media
				if duplicate {
					continue
				}
				image := add(suffix, role, proto.KindImage, "")
				image.ToolUseID, image.ClientMsgID = toolUseID, clientMsgID
				image.Image = media.placeholder(h.source)
				if role == "user" {
					image.Facets.Input = &proto.InputFacet{Via: inputVia}
				}
			}
		}
		h.addStepHash(step.seq, step.record)
		switch StepType(step.Type) {
		case "USER_INPUT":
			said()
			calls, wake = nil, nil
			turnID = "t" + strconv.Itoa(step.seq-1)
			roomTurn = false
			h.turnError, afterWork, h.turnErrorAfterWork = "", false, false
			if step.Source != "" && step.Source != "USER_EXPLICIT" {
				continue
			}
			h.usage.turns++
			if settings := settingsChange.FindStringSubmatch(step.Content); settings != nil {
				it := add("settings", "system", proto.KindNotice, settings[1])
				model, _ := strings.CutPrefix(settings[1], "Model changed to ")
				addNotice(it, proto.NoticeCodeModelSwitched, proto.NoticeSeverityInfo, map[string]string{"model": strings.TrimSuffix(model, ".")})
			}
			text := UserText(settingsChange.ReplaceAllString(step.Content, ""))
			attached := AttachedImagePaths(text)
			originalSlots := len(attached)
			if originalSlots == 0 {
				if paths := userUploadPaths(step.Media, h.source); len(paths) != 0 {
					text = harness.WithAttachedImages(text, paths)
					attached = AttachedImagePaths(text)
				}
			}
			if !harness.CommandOnly(text, len(attached)) {
				h.usage.echoStep = 0
			}
			if text != "" {
				it := add("0", "user", proto.KindText, withRolloverCheckpoint(step.Content, text))
				it.ClientMsgID = step.ClientMsgID
				it.Facets.Input = &proto.InputFacet{Via: inputVia}
				roomTurn = transcript.IsRoomInput(*it)
				if h.usage.first == "" {
					h.usage.first = text
					h.firstAt = nativeTime(step.CreatedAt)
				}
			}
			addMedia("user", "", step.ClientMsgID, attached, originalSlots)
		case "CHECKPOINT":
			it := add("0", "system", proto.KindNotice, transcript.CompactedNotice)
			it.Compact = &proto.Compact{Trigger: "auto", PreTokens: h.usage.contextTokens}
			addNotice(it, proto.NoticeCodeCompacted, proto.NoticeSeverityInfo, nil)
			if usage, _, ok := step.tokenUsage(); ok {
				it.Usage = []proto.TokenUsage{usage}
				h.usage.outputTokens = addSaturatingInt(h.usage.outputTokens, usage.Output)
			}
			h.usage.observeCheckpoint(nativeTime(step.CreatedAt))
			h.summary, h.summarySeq = step.Content, step.seq
			foreignSlots++
		case "PLANNER_RESPONSE":
			calls, plannerSeq, foreignSlots = make([]*mappedCall, len(step.ToolCalls)), step.seq, 0
			stepModel := step.normalizedModel()
			usage, hasUsage := h.usage.observePlanner(step)
			first := len(h.items)
			if thinking := strings.TrimSpace(step.Thinking); thinking != "" {
				it := add(proto.KindThinking, "assistant", proto.KindThinking, thinking)
				it.Model = stepModel
				it.Facets.Progress = &proto.ProgressFacet{Phase: proto.ProgressPhaseThinking}
			}
			reply, cut := textfmt.CutPromptEcho(step.Content)
			if cut {
				h.usage.echoStep = step.seq
			}
			text := textfmt.TranscriptProse(reply)
			if roomTurn && cut && text == "" {
				// A failed answer settles a room delivery. Only the model can choose silence.
				add(proto.KindText, "assistant", proto.KindText, "").IsError = true
			} else if text != "" && (roomTurn || !textfmt.LegacySilentReply(text)) {
				said()
				it := add(proto.KindText, "assistant", proto.KindText, agyAssistantText(text))
				it.Model = stepModel
				if preview := textfmt.TranscriptPreview(it.Text); preview != "" {
					h.lastText = preview
				}
				afterWork = true
			}
			for k, call := range step.ToolCalls {
				if call == nil {
					continue
				}
				it := add("tool"+strconv.Itoa(k), "assistant", proto.KindToolUse, "")
				it.Model = stepModel
				it.ToolUseID = fmt.Sprintf("call_%s_%d", step.key, k)
				args := mapCall(call, it)
				doing = len(h.items) - 1
				calls[k] = &mappedCall{call.Name, it.ToolUseID, args, doing}
				afterWork = true
				switch call.Name {
				case "invoke_subagent":
					h.invokesChild = true
				case "send_message":
					id := strings.ToLower(strings.TrimSpace(args.text("Recipient")))
					h.addChild(id)
					if conversationID.MatchString(id) {
						it.Facets.Subagent = &proto.SubagentFacet{ID: id, Relation: proto.SubagentRelationMessageTo}
					}
				case "manage_subagents":
					var children []string
					_ = json.Unmarshal(args["ConversationIds"], &children)
					for _, id := range children {
						h.addChild(id)
					}
				}
			}
			if work := len(h.items) > first; work {
				if hasUsage {
					h.items[first].Usage = []proto.TokenUsage{usage}
				}
				h.turnError, h.turnErrorAfterWork = "", false
				for _, index := range wake {
					it := &h.items[index]
					it.Wake = true
					h.addStepHash(it.Seq, step.record)
				}
				wake = nil
			}
		case "GENERIC":
			slot := step.seq - plannerSeq - 1 - foreignSlots
			var call *mappedCall
			if slot >= 0 && slot < len(calls) {
				call = calls[slot]
			}
			it := add("0", "user", proto.KindToolResult, "")
			it.ToolUseID = "call_" + step.key + "_0"
			mapResult(step, it)
			if call != nil {
				h.mapCallResult(it, call)
				if !it.IsError {
					switch call.name {
					case "invoke_subagent":
						for _, id := range embeddedUUID.FindAllString(it.Text, -1) {
							subagents[strings.ToLower(id)] = true
						}
					case "manage_subagents":
						if strings.EqualFold(call.args.text("Action"), "kill") {
							var ids []string
							_ = json.Unmarshal(call.args["ConversationIds"], &ids)
							for _, id := range ids {
								id = strings.ToLower(strings.TrimSpace(id))
								if subagents[id] {
									delete(subagents, id)
									if it.Facets.Subagent == nil {
										it.Facets.Subagent = &proto.SubagentFacet{ID: id, Relation: proto.SubagentRelationCancel}
									}
								}
							}
						}
					}
				}
				if call.name == "manage_task" {
					taskCheckResult(it, call, tasks)
				}
				if call.name == "schedule" && it.IsError {
					use := &h.items[call.item]
					h.addStepHash(use.Seq, step.record)
				}
			}
			if t := backgroundLaunch(h, step, call); t != nil {
				if call == nil || call.name != "schedule" {
					switch {
					case it.IsError:
						t.Status = proto.TaskStatusFailed
					case step.Status == "DONE" && (it.Outcome.ExitCode != nil || step.backgroundStart != "" && BackgroundResult(step.Content) == ""):
						// Returning the handle can finish the tool step while the independent task keeps running.
						t.Status = proto.TaskStatusCompleted
					case step.Status == "CANCELED" || step.Status == "CANCELLED":
						t.Status = proto.TaskStatusCancelled
					}
					t.ExitCode = it.Outcome.ExitCode
					it.Facets.Task = t
					h.recordLaunch(tasks, t, call)
					if call != nil {
						use := &h.items[call.item]
						use.Facets.Tool.TaskID = t.ID
						h.addStepHash(use.Seq, step.record)
						it.Facets.Tool.TaskID = t.ID
					}
				}
			}
			if call != nil && call.name == "schedule" && !it.IsError {
				t := scheduledTask(call, it, step, backgroundLaunch(h, step, call))
				use := &h.items[call.item]
				use.Facets.Task, use.Facets.Tool.TaskID = t, t.ID
				h.addStepHash(use.Seq, step.record)
				it.Facets.Tool.TaskID = t.ID
				h.recordLaunch(tasks, t, call)
			}
			h.addSpill(it, step.seq-1)
			addMedia("assistant", it.ToolUseID, "", nil, 0)
			afterWork = true
		case "SYSTEM_MESSAGE":
			if len(calls) > 0 {
				foreignSlots++
			}
			for i, event := range systemEvents(h.source, step.Content, at, tasks, subagents) {
				it := add(strconv.Itoa(i), "system", proto.KindNotice, event.text)
				it.Task, it.Facets.Task, it.Facets.Subagent, it.Facets.ParentID = event.note, event.task, event.subagent, event.parent
				addNotice(it, event.code, event.severity, event.args)
				if event.silent {
					if silentRestarts == nil {
						silentRestarts = make(map[string]bool)
					}
					silentRestarts[it.ID] = true
				}
				if event.canWake {
					wake = append(wake, len(h.items)-1)
				}
			}
		case "PERSONA_MODE_SWITCH":
			it := add("0", "system", proto.KindNotice, step.Content)
			addNotice(it, proto.NoticeCodeModeSwitched, proto.NoticeSeverityInfo, nil)
		case "ERROR_MESSAGE", "PERSONA_ERROR":
			if StepType(step.Type) == "ERROR_MESSAGE" {
				calls = nil
			}
			if isAgyInterruptedStep(step) {
				continue
			}
			text := strings.TrimSpace(textfmt.FirstNonEmpty(step.Error, step.Content))
			h.turnError, h.turnErrorAfterWork = text, afterWork
			if text == "" {
				continue
			}
			it := add("0", "system", proto.KindNotice, text)
			addNotice(it, proto.NoticeCodeAPIError, proto.NoticeSeverityError, map[string]string{"error": strings.TrimSpace(strings.TrimPrefix(text, "API Error:"))})
		default:
			// The bare UNKNOWN value is the legacy export's empty placeholder.
			if step.Type == "UNKNOWN" {
				continue
			}
			if !KnownStepType(step.Type) {
				event := UnhandledEvent{SessionID: "agy-" + h.source.Conversation, Event: "trajectory_step",
					StepType: step.Type, Reason: "unknown_step_type"}
				item := event.Notice(at)
				item.ID, item.Seq, item.Facets.TurnID = step.key+"#unknown", step.seq, turnID
				h.items = append(h.items, item)
				h.unhandled = append(h.unhandled, projectedUnhandled{id: item.ID, event: event})
			} else if step.Content != "" {
				it := add("0", "tool", proto.KindToolResult, "")
				mapResult(step, it)
			}
		}
		// An unanswered schedule can still be shown using its call ID. A later result replaces that provisional identity.
		if StepType(step.Type) == "PLANNER_RESPONSE" {
			for _, call := range calls {
				if call != nil && call.name == "schedule" {
					h.items[call.item].Facets.Task = scheduledTask(call, nil, agyStep{}, nil)
				}
			}
		}
	}
	if doing >= 0 {
		it := &h.items[doing]
		h.doing, h.doingAt = transcript.Activity(it.ToolName, it.ToolInput), it.TS
	}
	stable := len(h.items)
	for _, call := range calls {
		if call != nil {
			stable = min(stable, call.item)
		}
	}
	for _, index := range wake {
		stable = min(stable, index)
	}
	h.row = h.turns.advance(h.items, stable)
	h.timerIDs = make(map[string]bool)
	for id, work := range tasks {
		if work.facet.Kind == proto.TaskKindTimer {
			h.timerIDs[id] = true
		}
	}
	if len(silentRestarts) != 0 {
		h.items = slices.DeleteFunc(h.items, func(it proto.Item) bool { return silentRestarts[it.ID] })
		h.mapping = nil // Item indices can shift when hidden restart rows are removed.
	} else {
		*h.mapping = stepMapping{turnID, roomTurn, afterWork, wake, calls, plannerSeq, foreignSlots, tasks, subagents}
	}
}

func (h *Projection) mapCallResult(it *proto.Item, call *mappedCall) {
	use := &h.items[call.item]
	if collaboration := use.Facets.Collaboration; collaboration != nil {
		if turnmodel.IsAgentSendCall(use) {
			it.Facets.Collaboration = turnmodel.HistoricalWorkCollaborationResult(*collaboration, it)
		} else {
			it.Facets.Collaboration = turnmodel.CollaborationResult(*collaboration, it)
		}
	}
	it.ToolUseID, it.Facets.ParentID, it.Facets.Native.Name = call.callID, call.callID, call.name
	t := *use.Facets.Tool
	switch it.Outcome.Status {
	case proto.OutcomeOK:
		t.Status = proto.ToolStatusCompleted
	case proto.OutcomeFailed:
		t.Status = proto.ToolStatusFailed
	case proto.OutcomeBackground:
		t.Status = proto.ToolStatusBackground
	}
	it.Facets.Tool = &t
	if call.name == "schedule" && it.IsError {
		use.Facets.Task = nil
	}
	if q := use.Facets.Interaction; q != nil && !it.IsError {
		if a := answers(it.Text, q.Questions); len(a) > 0 {
			it.Outcome.Answers = a
			answered := *q
			answered.Status, answered.Answers = proto.InteractionStatusAnswered, a
			it.Facets.Interaction = &answered
		}
	}
	if call.name == "invoke_subagent" {
		for _, id := range embeddedUUID.FindAllString(it.Text, -1) {
			h.addChild(id)
			if it.Facets.Subagent == nil {
				it.Facets.Subagent = &proto.SubagentFacet{ID: id, Name: call.args.text("toolSummary", "Role"), Relation: proto.SubagentRelationSpawn}
			}
		}
	}
	if !it.IsError && (use.ToolName == "Edit" || use.ToolName == "Write") {
		if path := call.args.text("TargetFile", "Path", "file_path"); path != "" {
			it.Outcome.Files = []proto.OutcomeFile{{Path: path}}
			body := call.args.text("CodeContent", "Content", "content", "ReplacementContent", "Replacement", "new_string")
			it.Facets.Artifact = h.fileArtifact(path, body, call.args["ArtifactMetadata"], use.ToolName == "Edit" || call.args.flag("Overwrite"))
		}
	}
}

func (h *Projection) fileArtifact(path, body string, raw json.RawMessage, updated bool) *proto.ArtifactFacet {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".md") ||
		(len(raw) == 0 || string(raw) == "null") && !strings.Contains(body, "<!-- ArtifactMetadata") {
		return nil
	}
	brain := filepath.Join(h.source.Root, "brain", h.source.Conversation)
	rel, err := filepath.Rel(brain, path)
	if err != nil || !filepath.IsLocal(rel) || strings.HasPrefix(rel, ".system_generated"+string(filepath.Separator)) {
		return nil
	}
	title := filepath.Base(path)
	var meta struct{ Title string }
	_ = json.Unmarshal(raw, &meta)
	for line := range strings.SplitSeq(body, "\n") {
		if heading, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok {
			title = textfmt.Clip(heading, 160)
			break
		}
	}
	if meta.Title != "" {
		title = textfmt.Clip(meta.Title, 160)
	}
	op := proto.ArtifactOpCreated
	if updated {
		op = proto.ArtifactOpUpdated
	}
	return &proto.ArtifactFacet{ID: filepath.Clean(path), Op: op, Kind: proto.ArtifactKindDocument, Title: title, Path: path, Mime: "text/markdown"}
}

func (h *Projection) recordLaunch(tasks map[string]launch, t *proto.TaskFacet, call *mappedCall) {
	l := launch{facet: *t}
	if call != nil {
		l.call = call.callID
	}
	tasks[t.ID] = l
}

func (h *Projection) addChild(id string) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !conversationID.MatchString(id) {
		return
	}
	h.invokesChild = true
	if h.children == nil {
		h.children = make(map[string]bool)
	}
	h.children[id] = true
}

func mixHash(a, b [32]byte) [32]byte {
	var both [64]byte
	copy(both[:32], a[:])
	copy(both[32:], b[:])
	return sha256.Sum256(both[:])
}

func AttachedImagePaths(text string) map[string]bool {
	var paths map[string]bool
	for {
		_, rest, open := strings.Cut(text, "<attached_images>")
		block, tail, closed := strings.Cut(rest, "</attached_images>")
		if !open || !closed {
			return paths
		}
		for line := range strings.SplitSeq(block, "\n") {
			if path := agyImagePath(strings.TrimSpace(line)); filepath.IsAbs(path) || strings.HasPrefix(path, "~") {
				if paths == nil {
					paths = make(map[string]bool)
				}
				paths[path] = true
			}
		}
		text = tail
	}
}
