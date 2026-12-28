package assistant

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Assistant conversations reuse the CLI/runtime's own generated session title directly whenever available; when the
// runtime has not produced a native title yet, titleAfterTurn falls back to a deterministic first-sentence truncation
// of the opening message (or extension hint) with zero model calls. A scheduled task's conversation gets a fixed
// "MMDD | scheduled | task name" title from the start.
//
// The titles live in the assistant's store (settings assistant.titles) and go to the hub in the snapshot, which puts
// them on the session lists the apps get. A rename in the app (POST .../rename with a title) is recorded as the user's
// and is never replaced. The main conversation has no title of its own (the hub shows it as "Persona").

const (
	maxTitleTopic = 14 // characters, in Chinese; titleTopicMax for the user's language
	titlesKey     = "assistant.titles"
	titleTask     = "定时"
	// titleInbox is the historical Inbox title kind (#3264).
	titleInbox = "收件箱"
)

// Who named a conversation.
const (
	titlePending = "pending" // started by the hub, resolved when its first turn ends
	titleAuto    = "auto"
	titleByTask  = "task"
	titleByInbox = "inbox" // historical Inbox conversations
	titleByUser  = "user"
	// The assistant renamed it (conversation_rename): not replaced by the automatic title, the user's rename wins.
	titleByAssistant = "assistant"
	// An extension named a conversation the hub never noted (titleHinted): shown until someone renames it.
	titleByExtension = "extension"
)

type convTitle struct {
	MachineID string    `json:"machine_id"`
	Title     string    `json:"title,omitempty"`
	By        string    `json:"by"`
	Started   time.Time `json:"started"`
	// Tries is kept for backwards compatibility with older persisted records.
	Tries int `json:"tries,omitempty"`
	// Hint is the title the extension that opened it gave (its rename, titleHinted).
	Hint string `json:"hint,omitempty"`
}

func (t *convTitle) awaitsName() bool {
	return t.By == titlePending
}

type titleBook struct {
	mu     sync.Mutex
	loaded bool
	m      map[string]*convTitle // by session id
	naming map[string]bool
}

// isMain: id is the main conversation (the assistant's machine is not checked: session ids are unique).
func (s *Service) isMain(ctx context.Context, id string) bool {
	return id != "" && s.settings(ctx).Main == id
}

// titlesLocked reads the book once; b.mu is held. A failed read leaves it unloaded (nothing is saved over it).
func (s *Service) titlesLocked(ctx context.Context) bool {
	b := &s.titles
	if b.loaded {
		return true
	}
	m := map[string]*convTitle{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, titlesKey, &m); err != nil {
			s.logf("load assistant titles: %v", err)
			return false
		}
	}
	if m == nil {
		m = map[string]*convTitle{}
	}
	b.m, b.loaded = m, true
	return true
}

func (s *Service) saveTitlesLocked() {
	st := s.store()
	if st == nil {
		return
	}
	// A conversation that never finished its first turn in a day won't: forget it.
	for id, t := range s.titles.m {
		if t.By == titlePending && time.Since(t.Started) > 24*time.Hour {
			delete(s.titles.m, id)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := st.PutSetting(ctx, titlesKey, s.titles.m); err != nil {
		s.logf("save assistant titles: %v", err)
	}
}

// titleNew notes a conversation the hub just started, to resolve its title after its first turn.
func (s *Service) titleNew(machine, id string, started time.Time) {
	s.noteTitle(machine, id, started, "", "")
}

// titleFixed names a conversation the hub just started for something that has a name already: "MMDD | kind |
// topic" now, with no model call (a scheduled task's "scheduled | task name").
func (s *Service) titleFixed(machine, id string, started time.Time, kind, topic string) {
	s.noteTitle(machine, id, started, kind, topic)
}

func (s *Service) noteTitle(machine, id string, started time.Time, kind, topic string) {
	if id == "" {
		return
	}
	ctx := context.Background()
	t := &convTitle{MachineID: machine, By: titlePending, Started: started.UTC()}
	if kind != "" {
		if topic = titleTopic(topic); topic == "" {
			topic = "新对话"
		}
		t.Title, t.By = titleDay(started, s.location(ctx))+" | "+kind+" | "+topic, titleByTask
		if kind == titleInbox {
			t.By = titleByInbox
		}
	}
	b := &s.titles
	b.mu.Lock()
	if !s.titlesLocked(ctx) {
		b.mu.Unlock()
		return
	}
	if _, ok := b.m[id]; !ok {
		b.m[id] = t
		s.saveTitlesLocked()
	}
	b.mu.Unlock()
	if kind != "" {
		s.publish(ctx)
	}
}

// titleOf is who named a conversation ("" when the hub never noted it) and when it started.
func (s *Service) titleOf(id string) (by string, started time.Time) {
	b := &s.titles
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.titlesLocked(context.Background()) {
		return "", time.Time{}
	}
	if t := b.m[id]; t != nil {
		return t.By, t.Started
	}
	return "", time.Time{}
}

// titleSet records a title someone gave (by: user or assistant); a pending automatic one is not made any more.
func (s *Service) titleSet(machine, id, title, by string) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return
	}
	b := &s.titles
	b.mu.Lock()
	if !s.titlesLocked(context.Background()) {
		b.mu.Unlock()
		return
	}
	t := b.m[id]
	if t == nil {
		t = &convTitle{MachineID: machine}
		b.m[id] = t
	}
	t.Title, t.By = title, by
	s.saveTitlesLocked()
	b.mu.Unlock()
	s.publish(context.Background())
}

// titleHinted records the title an extension gave conversation id (its rename, #3758) as a hint.
func (s *Service) titleHinted(machine, id, hint string) {
	hint = strings.Join(strings.Fields(hint), " ")
	if hint == "" {
		return
	}
	b := &s.titles
	b.mu.Lock()
	if !s.titlesLocked(context.Background()) {
		b.mu.Unlock()
		return
	}
	t := b.m[id]
	switch {
	case t == nil:
		b.m[id] = &convTitle{MachineID: machine, Title: hint, By: titleByExtension, Hint: hint}
	case t.By == titleByExtension:
		t.Title, t.Hint = hint, hint
	case t.Hint == hint:
		b.mu.Unlock()
		return
	default:
		t.Hint = hint
	}
	s.saveTitlesLocked()
	b.mu.Unlock()
	s.publish(context.Background())
}

type shownTitle struct{ title, machine string }

func (s *Service) shownConversationTitle(ctx context.Context, id string) shownTitle {
	b := &s.titles
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.titlesLocked(ctx) {
		if t := b.m[id]; t != nil && t.Title != "" {
			return shownTitle{t.Title, t.MachineID}
		}
	}
	return shownTitle{}
}

// conversationTitles are the titles to show, by session id; false while they could not be read.
func (s *Service) conversationTitles() (map[string]shownTitle, bool) {
	b := &s.titles
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.titlesLocked(context.Background()) {
		return nil, false
	}
	out := make(map[string]shownTitle, len(b.m))
	for id, t := range b.m {
		if t.Title != "" {
			out[id] = shownTitle{t.Title, t.MachineID}
		}
	}
	return out, true
}

// titleAfterTurn resolves a pending hub-started assistant conversation after its first turn with zero model calls:
// if the CLI/runtime already produced a usable native title, leave Title empty so the native title is reused directly;
// otherwise derive a deterministic first-sentence truncation from the opening user message (or extension hint).
func (s *Service) titleAfterTurn(ctx context.Context, machine, id string) {
	b := &s.titles
	b.mu.Lock()
	if !s.titlesLocked(context.Background()) {
		b.mu.Unlock()
		return
	}
	t := b.m[id]
	if t == nil || !t.awaitsName() || b.naming[id] {
		b.mu.Unlock()
		return
	}
	if s.isMain(context.Background(), id) {
		delete(b.m, id)
		s.saveTitlesLocked()
		b.mu.Unlock()
		return
	}
	if b.naming == nil {
		b.naming = map[string]bool{}
	}
	b.naming[id] = true
	hint := t.Hint
	b.mu.Unlock()

	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	title := ""
	nativeReady := false
	if c, ok := s.session(callCtx, machine, id); ok && hasNativeSessionTitle(c) {
		nativeReady = true
	}
	if !nativeReady {
		first := s.firstUserMessage(callCtx, machine, id)
		max := titleTopicMax(s.hello(callCtx).Locale)
		if title = firstSentenceTitle(first, max); title == "" {
			title = firstSentenceTitle(hint, max)
		}
	}

	b.mu.Lock()
	delete(b.naming, id)
	if t := b.m[id]; t != nil && t.awaitsName() { // the user may have renamed it meanwhile
		t.Title, t.By, t.Tries = title, titleAuto, 0
		s.saveTitlesLocked()
	}
	b.mu.Unlock()
	if title != "" {
		s.publish(context.Background())
	}
}

// hasNativeSessionTitle reports whether the CLI/runtime already gave the session a non-placeholder title of its own
// (as opposed to a prompt-copied fallback or generic runtime label).
func hasNativeSessionTitle(c proto.Session) bool {
	if strings.TrimSpace(c.Title) == "" {
		return false
	}
	if c.TitleSource == proto.TitleSourcePrompt {
		return false
	}
	return !badAgentSessionName(c)
}

// firstUserMessage reads the conversation's opening user prompt, falling back to the session's current title when the
// transcript has no user text item yet.
func (s *Service) firstUserMessage(ctx context.Context, machine, id string) string {
	var res struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.call(ctx, machine, DeviceSessionItems, map[string]any{"session_id": id, "after_seq": 0, "lazy_images": true}, &res); err != nil {
		s.logf("title %s: %v", short(id), err)
	}
	first := ""
	for _, it := range res.Items {
		if it.Kind != proto.KindText || strings.TrimSpace(it.Text) == "" {
			continue
		}
		if it.Role == "user" && !it.Queued {
			first = it.Text
			break
		}
	}
	if first == "" {
		if c, ok := s.session(ctx, machine, id); ok {
			first = c.Title
		}
	}
	// A conversation another one started (conversation_new) opens with a note on where it comes from: not its topic.
	return strings.TrimSpace(contextBlock.ReplaceAllString(first, ""))
}

// titleDay is MMDD of t in the user's time zone (the hub runs in UTC: 00:30 in Shanghai is the day before there).
func titleDay(t time.Time, loc *time.Location) string { return t.In(loc).Format("0102") }

// titleTopicMax is how many characters a topic in the user's language may have: 14 in Chinese (and when the hub says
// no language), more where a word takes more characters.
func titleTopicMax(locale string) int {
	switch l := i18n.Lang(locale); {
	case !i18n.Valid(l) || l == i18n.ZhHans:
		return maxTitleTopic
	default:
		return 32
	}
}

var contextBlock = lazyre.New(`(?s)<` + compat.ContextPattern() + `\b[^>]*>.*?</` + compat.ContextPattern() + `>`)

var (
	// A whole tag block a source channel wraps text in (an at mention or font tag from a card, an older node's
	// injected context block): nothing inside it is part of the title.
	titleTagBlock = lazyre.New(`(?s)<[a-zA-Z][\w-]*[^>]*>.*?</[a-zA-Z][\w-]*>`)
	// Markdown punctuation that is only syntax at the start of a line: an ATX heading, a quote, a list bullet and
	// the clock a scheduled task opens with. The same character mid-line is text: C#, A*, #3471, a>b (#3869). The
	// anchored group repeats, so a whole prefix chain (">>>", "> - x", "- # x") goes in one linear-time match.
	titleLineHead = lazyre.New(`(?m)^[ \t]*(?:[ \t]{0,3}#{1,6}[ \t]+|[ \t]*>+[ \t]?|[ \t]*[-*+][ \t]+|[ \t]*⏰)+`)
	// A paired inline wrap is unwrapped and the text inside is kept; a lone marker is not a wrap and stays.
	titleCodeWrap = lazyre.New("`([^`\n]+)`")
	titleBoldWrap = lazyre.New(`\*\*([^*\n]+)\*\*`)
)

// cleanTitleNoise drops the tag blocks and markdown wrapping a title comes with, without deleting characters that
// are part of the text (# in C#, * in A*, a #-number, > in a>b, a path fragment): line syntax is only taken at the
// start of a line, inline markers only when they pair around text.
func cleanTitleNoise(s string) string {
	s = titleTagBlock.ReplaceAllString(s, " ")
	s = titleCodeWrap.ReplaceAllString(s, "$1")
	s = titleBoldWrap.ReplaceAllString(s, "$1")
	return titleLineHead.ReplaceAllString(s, "")
}

// firstSentenceTitle cleans markdown/tag noise and truncates the first non-empty line/sentence to max runes.
func firstSentenceTitle(s string, max int) string {
	cleaned := cleanTitleNoise(s)
	line := ""
	for part := range strings.SplitSeq(cleaned, "\n") {
		if part = strings.TrimSpace(part); part != "" {
			line = part
			break
		}
	}
	if line == "" {
		return ""
	}
	for _, sep := range []string{"。", "！", "？", ". ", "! ", "? "} {
		if idx := strings.Index(line, sep); idx > 0 {
			line = line[:idx]
			break
		}
	}
	line = strings.Join(strings.Fields(line), " ")
	line = strings.Trim(line, "，。,.：:；;!?！？ ")
	return cutRunes(line, max)
}

// titleTopic is at most maxTitleTopic characters of s on one line: a task's name, or a short label without tags/markdown.
func titleTopic(s string) string {
	s = strings.Join(strings.Fields(cleanTitleNoise(s)), " ")
	s = strings.Trim(s, "，。,.：:；; ")
	return cutRunes(s, maxTitleTopic)
}

func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n]))
	}
	return s
}
