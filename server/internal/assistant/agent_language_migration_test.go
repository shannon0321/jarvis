package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestGoldenAgentLanguageDeliveries(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			// Legacy quota continuations remain recognizable in saved transcripts.
			text := prompts.MessageSourceText(prompts.RenderAgentLimitContinue(locale), &proto.MessageSource{Kind: proto.SourceFollowup, TurnID: "in_0123456789abcdef"})
			if locale == "en" {
				golden(t, "agent_language.limit.en", text)
			}
			if in := prompts.ParseInjected(text); in == nil || in.State != "limit_continue" {
				t.Fatalf("lost continuation: %+v", in)
			}
			// Auth relay confirmation text preserves the original app name in each owner language.
			authText := renderAuthRelayed("Example CLI 原文", answerLanguage(locale))
			if !strings.Contains(authText, "Example CLI 原文") {
				t.Fatalf("auth text: %q", authText)
			}
			if locale == "en" {
				golden(t, "agent_language.auth.en", authText)
			}
		})
	}
}

func setAgentLanguage(f *fakeHub, locale string) {
	f.mu.Lock()
	f.hello.Locale = locale
	f.mu.Unlock()
}

func TestGoldenAgentLanguageAnswers(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		for _, delegated := range []bool{false, true} {
			t.Run(locale+map[bool]string{false: "/owner", true: "/assistant"}[delegated], func(t *testing.T) {
				s, f := workService(t)
				setAgentLanguage(f, locale)
				c := stopped("s1", "用哪个方案？")
				f.setSessions("box", c)
				w := proto.WorkState{
					Phase:  proto.WorkBlocked,
					On:     proto.WaitUser,
					Line:   "Choose",
					TurnAt: c.UpdatedAt,
					Questions: []proto.Question{{
						Question: "用哪个方案？",
						Header:   "Choice",
						Options:  []proto.QuestionOption{{Label: "用 D4"}, {Label: "用 D2"}},
					}},
				}
				id := s.openCard("box", c, w)
				w.InteractionID = id
				s.putWork(context.Background(), managerstore.SessionWork{MachineID: "box", SessionID: "s1", TurnAt: c.UpdatedAt, InteractionID: id, Work: w})
				cards := s.workCards()
				if len(cards) != 1 {
					t.Fatalf("cards: %+v", cards)
				}
				r := proto.Resolution{Answers: map[string]string{"用哪个方案？": "用 D4"}, Reason: "Original reason 原文"}
				if delegated {
					r.AnsweredBy = proto.AnsweredByAssistant
				}
				answerCard(t, s, cards[0].ID, r)
				sent := f.sentToAgents()
				if len(sent) != 1 || !strings.Contains(sent[0], "用哪个方案？ → 用 D4") {
					t.Fatalf("answers: %q", sent)
				}
				name := "owner"
				if delegated {
					name = "assistant"
					if !strings.Contains(sent[0], r.Reason) {
						t.Fatal("lost assistant reason")
					}
				}
				if locale == "en" {
					golden(t, "agent_language.answer."+name+".en", strings.TrimPrefix(sent[0], "s1: "))
				}
			})
		}
	}
}

func TestGoldenAgentLanguageLegacyAll(t *testing.T) {
	for _, populated := range []bool{false, true} {
		suffix := "empty"
		if populated {
			suffix = "populated"
		}
		answer := prompts.AgentAnswer{}
		auth := prompts.AgentAuthRelayed{}
		if populated {
			answer.ByAssistant = true
			answer.Reason = "Reason 原文"
			answer.Items = []prompts.AgentAnswerItem{{Question: "Question 原文", Answer: "Answer 原文"}}
			auth.App = "App 原文"
		}
		values := map[string]string{
			"answer": prompts.RenderAgentAnswer(answer), "auth": prompts.RenderAgentAuthRelayed(auth),
			"limit": prompts.RenderAgentLimitContinue(""), "peer": prompts.RenderPeerMessage(prompts.PeerMessage{Text: "Source 原文"}),
		}
		for name, text := range values {
			// Framing preserves exact final newlines without trailing blank lines in fixture files.
			golden(t, "agent_language.legacy."+name+"."+suffix, "<rendered-prompt>\n"+text+"\n</rendered-prompt>")
		}
	}
}

// openCard puts w's questions on a card for c (the next snapshot carries it). Returns the card's id.
func (s *Service) openCard(machine string, c proto.Session, w proto.WorkState) string {
	ix := workCard(machine, c, w, workCardPrefix+randomHex(6))
	s.work.mu.Lock()
	s.work.init()
	s.work.cards[ix.ID] = ix
	s.work.mu.Unlock()
	s.workEvent(machine, c.SessionID, "asked", map[string]any{"line": w.Line, "questions": len(w.Questions)})
	return ix.ID
}
