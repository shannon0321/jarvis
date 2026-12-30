package prompts

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// The hub types some messages into conversations as the user would, for the model: a quiet task's notice
// (assistant/task_notice), a scheduled task's run (assistant/task_run), a wake-up (agents/wake), the continue after a
// usage limit reset (agents/limit_continue), the background tasks
// a node restart stopped in older transcripts, news of an inbox item for a conversation it was handed to
// (inbox/handoff_note), how a question asked without waiting ended (assistant/ask_later). The model reads them as they are; the apps show one line instead
// (AGENTS/protocol/protocol.md "Messages injected by Persona"). ParseInjected reads them back off the transcript's text, so old lines are
// known too; its tests render every template and parse the result, which keeps the two in step.

// The templates are written in English. Each shape below is the one they render now; the "legacy" ones are the
// Chinese shapes they rendered before, still read: transcripts keep them.
var (
	taskEndRe            = lazyre.New(`(?s)^(🔔 The task “.+?” that this conversation handed out (?:was accepted and is finished|was cancelled)(?:: /todos/\S+| \(\S+\)))\n(?:Acceptance note: [^\n]*\n)?\(This is a Persona notification, not a message from the user\.`)
	noticeHeadRe         = lazyre.New(`^🔔 Task “(.+)” (finished|is waiting for the user|was interrupted by a model service error|did not start)(?: \((.+)\))?$`)
	legacyNoticeHeadRe   = lazyre.New(`^🔔 任务「(.+)」(做完了|在等用户|被模型服务出错打断了|没开起来)(?:（(.+)）)?$`)
	followupHeadRe       = lazyre.New(`^⏰ (.+) \((a follow-up you scheduled|scheduled task(?:, every [^)]+)?)\)$`)
	legacyFollowupHeadRe = lazyre.New(`^⏰ (.+)（(你之前安排的跟进|定时任务(?:，每 [^）]+)?)）$`)
	wakeHeadRe           = lazyre.New(`^⏰（Persona 叫醒你，第 \d+ 次）你上一轮停下时说在等「(.*?)」`)
	superviseRe          = lazyre.New(`^📋 Supervision: (\d+) of the tasks you handed out need you$`)
	legacySuperviseRe    = lazyre.New(`^📋 督办：你派出去的任务有 (\d+) 个要你处理$`)
	inboxHeadRe          = lazyre.New(`^📥 收件箱事件「(.+)」有了下文$`)
	askLaterHeadRe       = lazyre.New(`^🔔 At .+ you asked the user (?:with ask_user|a question) \((?:wait: false, )?without waiting for the answer\):$`)
	legacyAskLaterHeadRe = lazyre.New(`^🔔 你 .+ 用 ask_user 问过用户（wait: false，当时没有等回答）：$`)
	leadContextRe        = lazyre.New(`^(?s)\s*<persona-context\b[^>]*>.*?</persona-context>`)
)

// A to-do supervisor's own supervision message (agents/worker_supervise); the earlier shape named "the worker tasks".
var (
	leaderSuperviseRe       = lazyre.New(`^Persona · supervision: (\d+) of your to-do's tasks need you\. This message is not from the user\.$`)
	legacyLeaderSuperviseRe = lazyre.New(`^Persona · supervision: (\d+) of the worker tasks you handed out with task_plan need you\. This message is not from the user\.$`)
)

// noticeMarker is in every task notice (assistant/task_notice): a first line alone could be the user's.
const (
	noticeMarker       = "This is a Persona task notice"
	legacyNoticeMarker = "这是 Persona 的任务通知"
)

// superviseMarker is in every supervise (follow-up) message (assistant/supervise, #3124).
const (
	superviseMarker       = "This is a supervision message from Persona"
	legacySuperviseMarker = "这是 Persona 的督办消息"
)

// superviseTagRe is the supervision marker tag and its level; any other attribute on it is ignored.
var superviseTagRe = lazyre.New(`<persona-supervision level="(info|triage|user)"[^>]*/>`)

// SuperviseRoundMarker identifies historical round messages when reading a transcript.
const SuperviseRoundMarker = "<persona-supervision-round />"

// IsSuperviseRound says whether text is a supervision message rendered as a round (SuperviseRoundMarker).
func IsSuperviseRound(text string) bool {
	if !strings.Contains(text, "\n"+SuperviseRoundMarker+"\n") {
		return false
	}
	in := ParseInjected(text)
	return in != nil && in.State == "supervise"
}

// inboxMarker is in every inbox note for a conversation an item was handed to (inbox/handoff_note, #1194).
const inboxMarker = "这是 Persona 的收件箱通知"

// askLaterMarker ends every assistant/ask_later message (#4928): a first line alone could be the user's.
const (
	askLaterMarker       = "(This is a notice from Persona, not a message the user sent here.)"
	legacyAskLaterMarker = "（这是 Persona 的通知，不是用户在这里发的消息。）"
)

// askAnswered, askExpired and askSpoke start ask_later's sections for an answered card, one that ran out and made a
// to-do or took the defaults, and one that ran out after the user wrote in the conversation; any other ended
// unanswered. Each lists the current text, then the legacy one.
var (
	askAnswered = []string{"The user answered on the card:", "用户在卡片上回答了："}
	askExpired  = []string{"Nobody answered the card in time:", "卡片到点没人回："}
	askSpoke    = []string{"The card ran out with no answer on it.", "卡片到点了，没人在卡片上回答。"}
)

// hasAnyPrefix: s starts with one of prefixes.
func hasAnyPrefix(s string, prefixes []string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(s, p) })
}

// askAnswerCap is how many characters of the answers the line keeps.
const askAnswerCap = 60

// limitContinueHead starts agents/limit_continue: the manager continues an agent once its usage limit reset.
const limitContinueHead = "⏰（Persona 叫你接着做）订阅的用量额度已经重置了"

// lostTasksHeads are the English and legacy Chinese notices stored by earlier nodes.
var lostTasksHeads = []string{"⚠️ The node running you was just restarted", "⚠️ 运行你的 node 刚重启过"}

var noticeStates = map[string]string{
	"finished": "done", "is waiting for the user": "needs", "was interrupted by a model service error": "interrupted", "did not start": "failed",
	"做完了": "done", "在等用户": "needs", "被模型服务出错打断了": "interrupted", "没开起来": "failed",
}

var noticeLines = map[string]string{"done": "做完了", "needs": "在等你", "interrupted": "被打断了", "failed": "没开起来"}

// ParseInjected says what text is when it is one of the messages Persona writes for the model; nil for anything
// else (what the user wrote stays theirs: only the templates' exact shapes are taken).
func ParseInjected(text string) *proto.Injected {
	meta, found := readSourceMetadata(text)
	if meta.protectsUser(found) || meta.Kind == proto.SourceConversation {
		return nil
	}
	body := injectedBody(text)
	if env, prompt, ok := ParsePersonaEnvelope(body); ok {
		return trustedInjection(env, prompt, meta.personaAuthored())
	}
	return parseLegacyInjection(body, false)
}

func injectedBody(text string) string {
	for {
		loc := leadContextRe.FindStringIndex(text)
		if loc == nil {
			return strings.TrimSpace(text)
		}
		text = text[loc[1]:]
	}
}

func trustedInjection(env proto.PersonaEnvelope, body string, personaAuthored bool) *proto.Injected {
	if env.Channel == proto.EnvelopeChannelA2a || authoredSystemEnvelope(env) && !personaAuthored {
		return nil
	}
	return envelopeInjected(env, body)
}

func parseLegacyInjection(text string, clippedReceipt bool) *proto.Injected {
	head, rest, _ := strings.Cut(text, "\n")
	switch {
	case strings.HasPrefix(head, "<persona-inbox"):
		return parseInboxMarker(head, rest)
	case head == DecisionDispatchMarker:
		row, _, _ := strings.Cut(rest, "\n")
		if id, action, ok := strings.Cut(row, ": "); ok && id != "" && action != "" &&
			strings.HasSuffix(rest, "\nOwner resolved: call decision_get, act, then decision_complete.") {
			return decisionInjected(string(DecisionDispatchWake))
		}
	case head == DecisionResumedMarker:
		row, instructions, _ := strings.Cut(rest, "\n")
		if hasDecisionReference(strings.TrimPrefix(row, "- ")) &&
			(clippedReceipt || instructions == "Its decision closed; continue the task." || strings.HasSuffix(instructions, "don't ask again.")) {
			return decisionInjected(string(DecisionResumeWake))
		}
	case head == DecisionClarificationMarker:
		row, instructions, _ := strings.Cut(rest, "\n")
		if hasDecisionReference(row) && strings.HasPrefix(instructions, "The owner has NOT decided") &&
			strings.HasSuffix(instructions, "Do NOT treat this as a decision or execute any option yet.") {
			return decisionInjected(string(DecisionClarifyWake))
		}
	case head == PeerTaskMarker && strings.TrimSpace(rest) != "":
		return &proto.Injected{Kind: proto.InjectedSystem, State: "peer_task", Line: i18n.T(i18n.ZhHans, "injected.peer_task")}
	case head == "<persona-answer-again />" && strings.TrimSpace(rest) != "":
		return &proto.Injected{Kind: proto.InjectedSystem, State: "answer_again", Line: i18n.T(i18n.ZhHans, "injected.answer_again")}
	case strings.HasPrefix(head, "<persona-wake"):
		return parseWakeMarker(head, rest)
	case strings.HasPrefix(head, "🔔 The task “"):
		if m := taskEndRe.FindStringSubmatch(text); m != nil {
			return &proto.Injected{Kind: proto.InjectedSystem, State: "task_end", Line: textfmt.OneLine(m[1])}
		}
	case strings.HasPrefix(head, "🔔 Task “"), strings.HasPrefix(head, "🔔 任务「"):
		m, marker := noticeHeadRe.FindStringSubmatch(head), noticeMarker
		if m == nil {
			m, marker = legacyNoticeHeadRe.FindStringSubmatch(head), legacyNoticeMarker
		}
		if m == nil || !strings.Contains(rest, marker) {
			return nil
		}
		state := noticeStates[m[2]]
		return &proto.Injected{Kind: proto.InjectedTaskNotice, State: state, Title: m[1], Machine: m[3],
			Line: "任务「" + m[1] + "」" + noticeLines[state]}
	case head == "<persona-limit-continue />" && strings.TrimSpace(rest) != "":
		return &proto.Injected{Kind: proto.InjectedFollowup, State: "limit_continue", Line: i18n.T(i18n.ZhHans, "injected.limit_continue")}
	case strings.HasPrefix(head, "<persona-limit-continue"):
		return nil
	case strings.HasPrefix(head, limitContinueHead):
		// Only hubs that write it mark it: it is not in the shared fixtures the apps' own recognition runs.
		return &proto.Injected{Kind: proto.InjectedFollowup, State: "limit_continue", Line: i18n.T(i18n.ZhHans, "injected.limit_continue")}
	case strings.HasPrefix(head, "⏰（"):
		m := wakeHeadRe.FindStringSubmatch(head)
		if m == nil {
			return nil
		}
		return wakeInjected(m[1])
	case strings.HasPrefix(head, "⏰ "):
		m := followupHeadRe.FindStringSubmatch(head)
		if m == nil {
			m = legacyFollowupHeadRe.FindStringSubmatch(head)
		}
		if m == nil {
			return nil
		}
		in := &proto.Injected{Kind: proto.InjectedFollowup, Title: m[1], Detail: followupDetail(rest)}
		switch {
		case m[2] == "a follow-up you scheduled", m[2] == "你之前安排的跟进":
			in.State, in.Line = "once", "跟进「"+m[1]+"」到时间了"
		case strings.HasPrefix(m[2], "scheduled task, every "), strings.HasPrefix(m[2], "定时任务，每 "):
			in.State, in.Line = "interval", "定时任务「"+m[1]+"」开始运行"
		default:
			in.State, in.Line = "daily", "定时任务「"+m[1]+"」开始运行"
		}
		return in
	case strings.HasPrefix(head, "📋 Supervision: "), strings.HasPrefix(head, "📋 督办："):
		// Only hubs that write it mark it: it is not in the shared fixtures the apps' own recognition runs.
		m, marker := superviseRe.FindStringSubmatch(head), superviseMarker
		if m == nil {
			m, marker = legacySuperviseRe.FindStringSubmatch(head), legacySuperviseMarker
		}
		if m == nil || !strings.Contains(rest, marker) {
			return nil
		}
		level := "triage" // Messages from before levels were added are routine triage too.
		if lm := superviseTagRe.FindStringSubmatch(rest); lm != nil {
			level = lm[1]
		}
		return &proto.Injected{Kind: proto.InjectedSystem, State: "supervise", Level: level, Line: superviseLine(m[1])}
	case strings.HasPrefix(head, "Persona · supervision: "):
		// Only hubs that write it mark it: it is not in the shared fixtures the apps' own recognition runs.
		m := leaderSuperviseRe.FindStringSubmatch(head)
		if m == nil {
			m = legacyLeaderSuperviseRe.FindStringSubmatch(head)
		}
		if m == nil {
			return nil
		}
		return &proto.Injected{Kind: proto.InjectedSystem, State: "supervise", Level: "triage", Line: superviseLine(m[1])}
	case strings.HasPrefix(head, "📥 收件箱事件「"):
		// Only hubs that write it mark it: it is not in the shared fixtures the apps' own recognition runs.
		m := inboxHeadRe.FindStringSubmatch(head)
		if m == nil || !strings.Contains(rest, inboxMarker) {
			return nil
		}
		return &proto.Injected{Kind: proto.InjectedSystem, State: "inbox", Title: m[1], Line: "收件箱「" + m[1] + "」有了下文"}
	case strings.HasPrefix(head, "🔔 At "), strings.HasPrefix(head, "🔔 你 "):
		// Only hubs that write it mark it: it is not in the shared fixtures the apps' own recognition runs.
		if !(askLaterHeadRe.MatchString(head) && strings.HasSuffix(rest, askLaterMarker)) &&
			!(legacyAskLaterHeadRe.MatchString(head) && strings.HasSuffix(rest, legacyAskLaterMarker)) {
			return nil
		}
		return askLaterInjected(rest)
	case hasAnyPrefix(head, lostTasksHeads):
		n := 0
		for _, l := range strings.Split(rest, "\n") {
			if strings.HasPrefix(l, "- ") {
				n++
			}
		}
		line := "node 重启过，后台任务停了"
		if n > 0 {
			line = fmt.Sprintf("node 重启过，%d 个后台任务停了", n)
		}
		return &proto.Injected{Kind: proto.InjectedSystem, State: "lost_tasks", Line: line}
	}
	return nil
}

// wakeMetadata is the language-independent identity of newly localized wakes.
// Legacy Chinese wakes remain readable above, including historical transcripts.
type wakeMetadata struct {
	Title string `json:"title"`
}

func parseWakeMarker(head, body string) *proto.Injected {
	const start, end = "<persona-wake>", "</persona-wake>"
	if !strings.HasPrefix(head, start) || !strings.HasSuffix(head, end) || strings.TrimSpace(body) == "" {
		return nil
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(head, start), end)
	var meta wakeMetadata
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&meta) != nil || d.Decode(new(any)) != io.EOF {
		return nil
	}
	// Require our canonical JSON: rejects null, absent/duplicate keys and literal
	// closing tags. A malformed marker must never become guessed provenance.
	canonical, _ := json.Marshal(meta)
	if raw != string(canonical) {
		return nil
	}
	return wakeInjected(meta.Title)
}

func wakeInjected(title string) *proto.Injected {
	return &proto.Injected{Kind: proto.InjectedFollowup, State: "wake", Title: title,
		Line: i18n.T(i18n.ZhHans, "injected.wake", i18n.Args{"title": title})}
}

// inboxMetadata is the language-independent identity of an Inbox followup.
type inboxMetadata struct {
	Title string `json:"title"`
}

func parseInboxMarker(head, body string) *proto.Injected {
	const start, end = "<persona-inbox>", "</persona-inbox>"
	if !strings.HasPrefix(head, start) || !strings.HasSuffix(head, end) || strings.TrimSpace(body) == "" {
		return nil
	}
	raw := strings.TrimSuffix(strings.TrimPrefix(head, start), end)
	var meta inboxMetadata
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&meta) != nil || d.Decode(new(any)) != io.EOF {
		return nil
	}
	// Require our canonical JSON: rejects null, absent/duplicate keys and literal
	// closing tags. A malformed marker must never become guessed provenance.
	canonical, _ := json.Marshal(meta)
	if raw != string(canonical) {
		return nil
	}
	return &proto.Injected{Kind: proto.InjectedSystem, State: "inbox", Title: meta.Title,
		Line: "收件箱「" + meta.Title + "」有了下文"}
}

// askLaterInjected is how the card of an ask_later message (its text after the first line) ended (#6421): the
// answers, as one clipped line, when the user answered on it; that it ran out; or that it closed unanswered.
func askLaterInjected(rest string) *proto.Injected {
	lines := strings.Split(rest, "\n")
	for i, l := range lines {
		switch {
		case slices.Contains(askAnswered, l):
			var answers []string
			for _, l := range lines[i+1:] {
				if strings.HasPrefix(l, "- ") {
					answers = append(answers, l[len("- "):])
				} else if strings.HasPrefix(l, " ") && len(answers) > 0 { // a question or an answer of several lines
					answers[len(answers)-1] += " " + strings.TrimSpace(l)
				} else {
					break
				}
			}
			for j, a := range answers {
				if k := strings.LastIndex(a, " → "); k >= 0 {
					answers[j] = strings.TrimSpace(a[k+len(" → "):])
				}
			}
			title := clipRunes(strings.Join(answers, " · "), askAnswerCap)
			return &proto.Injected{Kind: proto.InjectedSystem, State: "ask_answered", Title: title, Line: "你回答了：" + title}
		case hasAnyPrefix(l, askExpired), hasAnyPrefix(l, askSpoke):
			return &proto.Injected{Kind: proto.InjectedSystem, State: "ask_expired", Line: "问题到时间了，卡片上没有回答"}
		}
	}
	return &proto.Injected{Kind: proto.InjectedSystem, State: "ask_closed", Line: "问题卡片关掉了，没有回答"}
}

// clipRunes is s cut to at most n characters, with "…" when cut.
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// followupDetail is a run's prompt: after the notes under its first line.
func followupDetail(rest string) string {
	_, body, ok := strings.Cut("\n"+rest, "\n\n")
	if !ok {
		return ""
	}
	return strings.TrimSpace(body)
}

// superviseLine is the apps' line for a supervision message of n entries, a conversation's or a to-do supervisor's.
func superviseLine(n string) string { return "督办：" + n + " 个派出去的任务要处理" }

func decisionInjected(state string) *proto.Injected {
	line := "injected." + state
	if state == string(DecisionDispatchWake) {
		line = "injected.decision_resolved"
	}
	return &proto.Injected{Kind: proto.InjectedSystem, State: state, Line: i18n.T(i18n.ZhHans, line)}
}

func hasDecisionReference(row string) bool {
	id, fields, ok := strings.Cut(row, " ")
	return ok && fields != "" && hasDeliveryPrefix(id, "decision=")
}

// DisplayInjection includes the full decision receipt when stored with an item.
func DisplayInjection(it proto.Item) *proto.Injected {
	in := it.Injected
	if in == nil {
		in = TranscriptInjection(it)
	}
	if in == nil || in.Kind != proto.InjectedSystem || !tellsAnswers(in.State) || len(in.Decisions) != 0 {
		return in
	}
	copy := *in
	if it.Receipt != nil {
		copy.Decisions = it.Receipt.Decisions
	}
	if len(copy.Decisions) == 0 && in.State == string(DecisionResumeWake) {
		copy.Decisions = LegacyResumedDecisions(it.Text)
	}
	return &copy
}

// TranscriptInjection is the classification shared by live items and stored
// transcript readers. Explicit marks and persisted authorship lead.
func TranscriptInjection(it proto.Item) *proto.Injected {
	if it.Role != "user" || it.Kind != proto.KindText {
		return nil
	}
	if it.Injected != nil {
		return it.Injected
	}
	if it.From != "" || it.Source != nil && (it.Source.Kind == proto.SourceScheduledTask || it.Source.Kind == proto.SourceConversation) {
		return nil
	}
	meta, found := readSourceMetadata(it.Text)
	if meta.protectsUser(found) || meta.Kind == proto.SourceConversation {
		return nil
	}
	body := injectedBody(it.Text)
	id := strings.TrimPrefix(it.ClientMsgID, segmentOncePrefix)
	source := it.Source
	if source == nil || source.Kind == "" {
		source = &meta.MessageSource
	}
	head, prompt, _ := strings.Cut(body, "\n")
	if env, ok := parseEnvelopeHeader(head); ok && (it.FullSize > 0 || strings.TrimSpace(prompt) != "") {
		if it.ClientMsgID == "" || meta.personaAuthored() || envelopeMatchesSource(env, source, id) {
			return trustedInjection(env, prompt, meta.personaAuthored())
		}
		return nil
	}
	// Older decision deliveries can lose their closing instructions in a preview.
	clipped := it.FullSize > 0 && (meta.personaAuthored() || legacyDeliveryID("decision_resumed", body, id))
	in := parseLegacyInjection(body, clipped)
	if in == nil || it.ClientMsgID == "" || meta.personaAuthored() || legacyDeliveryID(in.State, body, id) {
		return in
	}
	if in.State == "supervise" && source.Kind == proto.SourceSupervision || scheduledSource(source) && scheduledInjection(in) {
		return in
	}
	return nil
}

func scheduledInjection(in *proto.Injected) bool {
	return in != nil && in.Kind == proto.InjectedFollowup && in.State != "wake" && in.State != "limit_continue"
}

func legacyDeliveryID(state, body, id string) bool {
	switch state {
	case "task_end":
		return hasDeliveryPrefix(id, "relay-")
	case "decision_resumed":
		_, rows, _ := strings.Cut(body, "\n")
		if strings.HasPrefix(rows, "- decision=") {
			return hasDeliveryPrefix(id, "dcrb_")
		}
		return hasDeliveryPrefix(id, "dcr_")
	case "decision":
		return hasDeliveryPrefix(id, "dcd_")
	case "decision_clarification":
		return hasDeliveryPrefix(id, "dcc_")
	}
	return false
}

func hasDeliveryPrefix(id, prefix string) bool {
	return len(id) > len(prefix) && strings.HasPrefix(id, prefix)
}

func envelopeMatchesSource(env proto.PersonaEnvelope, source *proto.MessageSource, deliveryID string) bool {
	switch env.Channel {
	case proto.EnvelopeChannelSchedule:
		return env.Kind == "task_run" && scheduledSource(source)
	case proto.EnvelopeChannelSupervision:
		return (env.Kind == "supervise" || env.Kind == "worker_supervise") && source.Kind == proto.SourceSupervision
	case proto.EnvelopeChannelSystem:
		return (env.Kind == "condition_wake" || env.Kind == "execution_notice") && deliveryID == env.ID
	}
	return false
}

// DecisionDelivery selects decision receipts from the shared classification.
func DecisionDelivery(it proto.Item) *proto.Injected {
	if in := TranscriptInjection(it); in != nil && in.Kind == proto.InjectedSystem && isDecisionWake(in.State) {
		return in
	}
	return nil
}
