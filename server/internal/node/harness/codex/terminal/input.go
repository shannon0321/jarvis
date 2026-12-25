// Package terminal controls an externally owned Codex terminal through the node's pane host.
package terminal

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type Pane interface {
	Screen(context.Context, string) (screen.CodexScreen, error)
	Keys(context.Context, string, ...string) error
	Text(context.Context, string, string) error
}

type Clock interface {
	Now() time.Time
	Sleep(time.Duration)
	After(time.Duration) <-chan time.Time
	WithTimeout(context.Context, time.Duration) (context.Context, context.CancelFunc)
}

type Options struct {
	Pane                Pane
	Clock               Clock
	Step, Poll, Confirm time.Duration
	CleanText           func(string) string
	Refuse              func(string, string, map[string]any) error
	Uncertain           func(error) error
	DialogMessage       string
}

type Terminal struct {
	pane                Pane
	clock               Clock
	step, poll, confirm time.Duration
	cleanText           func(string) string
	refuse              func(string, string, map[string]any) error
	uncertain           func(error) error
	dialogMessage       string
}

func New(o Options) Terminal {
	return Terminal{pane: o.Pane, clock: o.Clock, step: o.Step, poll: o.Poll, confirm: o.Confirm,
		cleanText: o.CleanText, refuse: o.Refuse, uncertain: o.Uncertain, dialogMessage: o.DialogMessage}
}

// IsPasted reports the summary Codex shows in place of long pasted text.
func IsPasted(draft string) bool { return pastedRE.MatchString(draft) }

var pastedRE = lazyre.New(`^\[Pasted Content \d+ chars\]$`)

// Ready brings a Codex pane to its empty input box: the transcript pager closes and 0.163's async question
// pane folds back over the box (both only shown, nothing in them is lost). A draft typed at the computer, or a dialog
// that has the keyboard, refuses with nothing typed; so does a screen it cannot read when strict (an answer), while a
// message goes through as it always did.
func (t Terminal) Ready(ctx context.Context, pane string, strict bool) error {
	for try := 0; try < 3; try++ {
		s, err := t.pane.Screen(ctx, pane)
		if err != nil {
			return err
		}
		switch s.View {
		case screen.CodexTranscript:
			err = t.pane.Keys(ctx, pane, "q")
		case screen.CodexAsyncPane:
			err = t.pane.Keys(ctx, pane, "shift+right")
		case screen.CodexComposer:
			if s.Draft != "" {
				return t.refuse(screen.InputDraft, DraftMessage(s.Draft), map[string]any{"draft": s.Draft})
			}
			return nil
		case screen.CodexApproval:
			return t.refuse(screen.DialogOpen, "电脑上的 Codex 正等你批准一个操作：先处理那张审批卡片，这次什么都没输入。", nil)
		case screen.CodexQuestion:
			return t.refuse(screen.DialogOpen, "电脑上的 Codex 正开着一道选择题：先答完它，这次什么都没输入。", nil)
		case screen.CodexDialog:
			return t.refuse(screen.DialogOpen, t.dialogMessage, nil)
		default:
			if !strict {
				return nil
			}
			return t.refuse(screen.DialogOpen, "没认出电脑上的 Codex 现在是哪个界面（不在输入框上），这次什么都没输入。", nil)
		}
		if err != nil {
			return err
		}
		t.clock.Sleep(t.step)
	}
	return t.refuse(screen.DialogOpen, "电脑上的 Codex 没回到输入框，这次什么都没输入。", nil)
}

func DraftMessage(draft string) string {
	if r := []rune(draft); len(r) > 200 {
		draft = string(r[:200]) + "…"
	}
	return "电脑上 Codex 的输入框里有没发出去的内容：「" + draft + "」。这次什么都没输入，免得和它拼在一起：在电脑上发出去或清空后再答。"
}

// Type types text into an empty Codex input box as one paste (a newline or an "@" in it stays text) and submits
// it once the box shows it. Callers checked the box with Ready, and match the box against t.cleanText(text).
func (t Terminal) Type(ctx context.Context, pane, text string, shows func(draft string) bool) error {
	if err := t.pane.Text(ctx, pane, screen.PasteStart+t.cleanText(text)+screen.PasteEnd); err != nil {
		return err
	}
	var s screen.CodexScreen
	for wait := t.clock.Now().Add(2 * time.Second); ; {
		t.clock.Sleep(t.step)
		var err error
		if s, err = t.pane.Screen(ctx, pane); err != nil {
			return t.uncertain(err)
		}
		if s.View == screen.CodexComposer && shows(s.Draft) {
			break
		}
		if t.clock.Now().After(wait) {
			return t.uncertain(fmt.Errorf("粘贴进 Codex 的输入框后没看到它（%s），没有按回车：在电脑上看看输入框", s.View))
		}
	}
	return t.uncertain(t.pane.Keys(ctx, pane, "enter"))
}

// Submitted confirms that a terminal send left the composer, not just that the host accepted Enter.
// A remaining draft or another view is never cleared, submitted again, or treated as proof of delivery.
func (t Terminal) Submitted(ctx context.Context, pane string) error {
	ctx, cancel := t.clock.WithTimeout(ctx, t.confirm)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return t.uncertain(fmt.Errorf("Codex submission was not confirmed; check the computer before sending again: %w", ctx.Err()))
		case <-t.clock.After(t.step):
		}
		s, err := t.pane.Screen(ctx, pane)
		if err != nil {
			return t.uncertain(err)
		}
		if s.View == screen.CodexComposer && s.Draft == "" {
			return nil
		}
	}
}

// codexReply answers an async question: the reply envelope Codex's own clients send, as a message.
func (t Terminal) Reply(ctx context.Context, pane string, ask *transcript.CodexAsk, r proto.Resolution) error {
	var replies []transcript.CodexReply
	for _, q := range ask.Questions {
		if a := strings.TrimSpace(r.Answers[q.Question]); a != "" {
			replies = append(replies, transcript.CodexReply{QuestionItemID: transcript.QuestionItemID(ask.CallID, q.Index), Question: q.Question, Answer: a})
		}
	}
	if len(replies) == 0 {
		return fmt.Errorf("没有回答任何一道题")
	}
	if err := t.Ready(ctx, pane, true); err != nil {
		return err
	}
	msg := transcript.CodexReplyMessage(replies)
	return t.Type(ctx, pane, msg, func(draft string) bool {
		d := strings.Join(strings.Fields(draft), "")
		return strings.HasSuffix(d, "</send_user_message_question_reply>") || IsPasted(draft)
	})
}

// codexOverlay answers request_user_input's overlay question by question: an option by its number (which also moves
// on), anything else as notes on "None of the above". Before each key the overlay must show that question.
func (t Terminal) Overlay(ctx context.Context, pane string, ask *transcript.CodexAsk, r proto.Resolution) error {
	qs := ask.Questions
	for _, q := range qs {
		if strings.TrimSpace(r.Answers[q.Question]) == "" {
			return fmt.Errorf("每道题都要回答：「%s」还没答", q.Question)
		}
	}
	for i, q := range qs {
		s, err := t.pane.Screen(ctx, pane)
		if err == nil && s.View == screen.CodexTranscript {
			_ = t.pane.Keys(ctx, pane, "q")
			t.clock.Sleep(t.step)
			s, err = t.pane.Screen(ctx, pane)
		}
		// Moved on to a later question at the computer without submitting: back to the first one (ctrl+p works from
		// the options and the notes alike).
		if o := s.Question; err == nil && i == 0 && o != nil && o.Total == len(qs) && o.Index > 1 && !o.Notes {
			keys := make([]string, o.Index-1)
			for k := range keys {
				keys[k] = "ctrl+p"
			}
			_ = t.pane.Keys(ctx, pane, keys...)
			t.clock.Sleep(t.step)
			s, err = t.pane.Screen(ctx, pane)
		}
		if err != nil {
			return t.answeredSoFar(i, err)
		}
		o := s.Question
		if o == nil || o.Index != i+1 || o.Total != len(qs) || !sameText(o.Question, q.Question) {
			if i == 0 {
				return t.refuse(screen.PromptChanged, "电脑上的 Codex 已经不在这道题上了（可能在电脑上答过了，或者换到了别的题），这次什么都没按。", nil)
			}
			return t.answeredSoFar(i, fmt.Errorf("答完第 %d 题后电脑上的界面不是第 %d 题了", i, i+1))
		}
		if o.Notes {
			if i == 0 {
				return t.refuse(screen.DialogOpen, "电脑上有人正在这道题的备注框里写东西，这次什么都没按。", nil)
			}
			return t.answeredSoFar(i, fmt.Errorf("第 %d 题的备注框开着", i+1))
		}
		answer := strings.TrimSpace(r.Answers[q.Question])
		if opt := matchOption(o.Options, answer); opt != nil {
			err = t.pane.Keys(ctx, pane, opt.Key)
		} else {
			err = t.notes(ctx, pane, o, answer)
		}
		if err != nil {
			return t.answeredSoFar(i, err)
		}
		t.clock.Sleep(t.step)
	}
	return nil
}

// notes gives a free answer: the cursor goes to "None of the above", tab opens its notes, the text goes in as a
// paste, enter submits the question.
func (t Terminal) notes(ctx context.Context, pane string, o *screen.CodexQuestionDialog, text string) error {
	other, sel := o.Other(), o.Selected()
	if other == nil || sel == nil {
		return fmt.Errorf("这道题没有「None of the above」可以写自己的回答")
	}
	var keys []string
	for k := atoiKey(sel.Key); k < atoiKey(other.Key); k++ {
		keys = append(keys, "down")
	}
	for k := atoiKey(sel.Key); k > atoiKey(other.Key); k-- {
		keys = append(keys, "up")
	}
	if err := t.pane.Keys(ctx, pane, append(keys, "tab")...); err != nil {
		return err
	}
	t.clock.Sleep(t.step)
	s, err := t.pane.Screen(ctx, pane)
	if err != nil {
		return err
	}
	if s.Question == nil || !s.Question.Notes || s.Question.Selected() == nil || s.Question.Selected().Key != other.Key {
		return fmt.Errorf("没能打开「None of the above」的备注框")
	}
	if err := t.pane.Text(ctx, pane, screen.PasteStart+t.cleanText(text)+screen.PasteEnd); err != nil {
		return err
	}
	t.clock.Sleep(t.step)
	if s, err = t.pane.Screen(ctx, pane); err != nil {
		return err
	}
	if s.Question == nil || !s.Question.Notes || s.Question.NotesText == "" {
		return fmt.Errorf("备注框里没看到刚输入的回答，没有提交")
	}
	return t.pane.Keys(ctx, pane, "enter")
}

func atoiKey(k string) int {
	n := 0
	fmt.Sscan(k, &n)
	return n
}

// answeredSoFar marks a failure after some questions were answered: Codex has those, the rest wait on the computer.
func (t Terminal) answeredSoFar(done int, err error) error {
	if done == 0 {
		return err
	}
	return t.uncertain(fmt.Errorf("前 %d 题已经答进去了，之后出了问题：%v。剩下的在电脑上答", done, err))
}

// matchOption finds the option the answer names (Codex marks the recommended one with " (Recommended)").
func matchOption(opts []screen.CodexOption, answer string) *screen.CodexOption {
	for i := range opts {
		l := opts[i].Label
		if strings.HasPrefix(strings.ToLower(l), "none of the above") {
			continue
		}
		if sameText(l, answer) || sameText(strings.TrimSuffix(l, " (Recommended)"), answer) {
			return &opts[i]
		}
	}
	return nil
}

// sameText compares texts as the terminal may have wrapped them.
func sameText(a, b string) bool {
	return strings.Join(strings.Fields(a), "") == strings.Join(strings.Fields(b), "")
}

// codexApprove answers an approval: allow (once, or "don't ask again" when the card offered it), or refuse — with the
// user's reason it stops the turn ("tell Codex what to do differently") and the reason goes in as the next message.
func (t Terminal) Approve(ctx context.Context, pane string, d *screen.CodexApprovalDialog, r proto.Resolution) error {
	if r.Allow == nil {
		return fmt.Errorf("审批要选同意或拒绝")
	}
	var opt *screen.CodexOption
	switch {
	case *r.Allow && r.Always:
		if opt = d.Role(screen.RoleSession); opt == nil {
			opt = d.Role(screen.RoleAlways)
		}
	case *r.Allow:
		opt = d.Role(screen.RoleAllow)
	case strings.TrimSpace(r.Message) != "":
		opt = d.Role(screen.RoleCancel)
	default:
		if opt = d.Role(screen.RoleDecline); opt == nil {
			opt = d.Role(screen.RoleCancel)
		}
	}
	if opt == nil {
		return fmt.Errorf("这个审批没有对应的选项")
	}
	s, err := t.pane.Screen(ctx, pane)
	if err == nil && s.View == screen.CodexTranscript {
		_ = t.pane.Keys(ctx, pane, "q")
		t.clock.Sleep(t.step)
		s, err = t.pane.Screen(ctx, pane)
	}
	if err != nil {
		return err
	}
	if s.Approval == nil || s.Approval.Rev != d.Rev {
		return t.refuse(screen.PromptChanged, "电脑上的审批已经变了（可能在电脑上答过了），这次什么都没按。", nil)
	}
	if err := t.pane.Keys(ctx, pane, opt.Key); err != nil {
		return err
	}
	gone := false
	for deadline := t.clock.Now().Add(5 * time.Second); t.clock.Now().Before(deadline); {
		t.clock.Sleep(t.step)
		if s, err := t.pane.Screen(ctx, pane); err == nil && (s.Approval == nil || s.Approval.Rev != d.Rev) {
			gone = true
			break
		}
	}
	if !gone {
		return t.uncertain(fmt.Errorf("按了「%s」，审批还在电脑上：在电脑上看看", opt.Label))
	}
	if opt.Role() != screen.RoleCancel || strings.TrimSpace(r.Message) == "" {
		return nil
	}
	// The turn stopped; the reason is the next message, once the box is back.
	var last error
	for deadline := t.clock.Now().Add(8 * time.Second); t.clock.Now().Before(deadline); t.clock.Sleep(t.poll) {
		if last = t.Ready(ctx, pane, true); last == nil {
			text := t.cleanText(strings.TrimSpace(r.Message))
			return t.Type(ctx, pane, text, func(draft string) bool { return sameText(draft, text) || IsPasted(draft) })
		}
	}
	return t.uncertain(fmt.Errorf("已经拒绝并停下了这一轮，但理由没发出去（%v）：在电脑上告诉它", last))
}
