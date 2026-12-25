package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/herdr"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// pastePlaceholder is Claude's placeholder for a long paste, after the `[Image #n]` chips of the pictures the same
// paste attached.
var pastePlaceholder = lazyre.New(`^\s*(?:\[Image #\d+\]\s*)*\[Pasted text #\d+`)

// How long a prompt may sit in Claude's input box before ensureSubmitted presses Enter for it.
var submitGrace = 2 * time.Second

// graceLook is how often the transcript is looked at during submitGrace: a prompt it already has ends the grace (#1707).
var graceLook = 100 * time.Millisecond

// submitWindow is how long after typing ensureSubmitted waits for the transcript to take a prompt, looking at the
// input box every submitPoll (#6428). Zero: one look, nothing confirmed (the tests whose fakes never write the
// transcript, TestMain).
var (
	submitWindow = 15 * time.Second
	submitPoll   = time.Second
)

// ensureSubmitted presses Enter once when what was just prompted is in Claude's input box after submitGrace (cut short
// once the transcript has the prompt: waitGrace).
// Seen with images (2026-10-31 and 11-01, Claude Code 2.1.206, a photo from the phone): the text and its
// `[Image #n]` chip sat in the box, the agent `done`, until Enter was pressed on the computer; 42 tries in an
// isolated herdr did not repeat it, so the cause is unknown. Only the box after the grace counts: right after the
// paste it can show something else for a moment (the first version gave up on that and missed one). A box that
// shows anything else is left alone.
//
// One look after the grace missed it too (#6428, 2026-11-07, Claude Code 2.1.310, two screenshots of 1-2 MB from the
// web): the send answered 200, and the text with its chips sat in the box for the next hour. So until the transcript
// shows the prompt went in (watch: a line written after typing began that is this prompt), the box is looked at again
// every submitPoll, up to submitWindow after typing, and Enter is pressed once when it shows the prompt. A prompt still
// there at the end, Enter pressed, is an error with delivered "unknown": it is on the computer, not in the
// conversation. One look, as before, without a transcript to watch (no file, a slash command or `!` line, which the
// transcript never takes as a prompt) or a screen to look at (botmux, a read that failed); a window that ends with the
// box showing anything else is logged and counts as sent, as before. It returns the screen it read last ("" when
// none), for afterPrompt.
func (n *Node) ensureSubmitted(ctx context.Context, pane, text string, typedAt time.Time, watch *promptWatch) (string, error) {
	if !waitGrace(ctx, watch) {
		return "", nil
	}
	end := typedAt.Add(submitWindow)
	var last string
	entered := false
	for look := 1; ; look++ {
		s, err := n.readPaneANSI(ctx, pane, "visible", 60)
		if errors.Is(err, herdr.ErrTruncated) {
			// A pane herdr cannot send whole even without colors: its bottom rows, which hold the box (#6308).
			if b, _, ok := n.bottomRead(ctx, pane); ok {
				s, err = b, nil
			}
		}
		if err != nil {
			if look == 1 {
				return "", nil // no screen: as before, nothing says it was lost
			}
			if n.logger != nil {
				n.logger.Printf("cannot read %s %s after a prompt: %v", pane, time.Since(typedAt).Round(100*time.Millisecond), err)
			}
		} else {
			last = s
		}
		if submitWindow > 0 && watch.took() {
			return last, nil
		}
		confirm := submitWindow > 0 && watch.usable() // not a transcript that shrank: it tells nothing more (took)
		in := screen.ClaudeInput(s)
		stuck := err == nil && in.Box && in.Draft && pendingPrompt(in.Text, text)
		switch {
		case stuck && !entered:
			if n.logger != nil {
				n.logger.Printf("prompt still in the input box of %s %s after typing, pressing enter", pane, time.Since(typedAt).Round(100*time.Millisecond))
			}
			_ = n.sendKeys(ctx, pane, "enter")
			entered = true
			end = later(end, time.Now().Add(submitGrace)) // the Enter gets its time too
		case stuck && !time.Now().Before(end):
			if n.logger != nil {
				n.logger.Printf("prompt still in the input box of %s after Enter, %s after typing", pane, time.Since(typedAt).Round(time.Second))
			}
			return last, uncertain(errors.New(stuckPromptMessage))
		}
		if !confirm {
			return last, nil
		}
		if !time.Now().Before(end) {
			if n.logger != nil {
				n.logger.Printf("the transcript has not shown the prompt to %s %s after typing", pane, time.Since(typedAt).Round(time.Second))
			}
			return last, nil
		}
		select {
		case <-ctx.Done():
			return last, nil
		case <-time.After(submitPoll):
		}
	}
}

// waitGrace waits out submitGrace, or less once watch shows the transcript took the prompt (#1707): Claude usually
// writes it well within a second, and the rest of the grace only guards prompts the transcript never gets (one stuck in
// the box, one a dialog took), which still wait all of it. The screen read after it still looks for a dialog. No
// watch, or no confirming (submitWindow 0): the whole grace, as before. False when ctx ended.
func waitGrace(ctx context.Context, watch *promptWatch) bool {
	end := time.Now().Add(submitGrace)
	look := submitGrace
	if submitWindow > 0 && watch.usable() {
		look = graceLook
	}
	for {
		left := time.Until(end)
		if left <= 0 || look < submitGrace && watch.took() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(min(left, look)):
		}
	}
}

// later is the later of a and b.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// localInput: a line Claude Code runs itself instead of sending it to the model (a slash command, a `!` shell line),
// which the transcript never takes as a prompt.
func localInput(text string) bool {
	t := strings.TrimLeft(text, " \t")
	return strings.HasPrefix(t, "/") || strings.HasPrefix(t, "!")
}

// stuckPromptMessage: the prompt stayed in Claude's input box, Enter pressed (ensureSubmitted).
const stuckPromptMessage = "消息已经打进电脑上 Claude 的输入框，但按了回车还停在框里，没进对话：在电脑上按回车发出去，或者清掉它再重发。"

// A dialog can open the moment a message is submitted: Claude Code 2.1.318's own setup guide took the typed text and
// its Enter, the transcript never got the message, and the send still answered 200 (#5504). The check before typing
// cannot see it (it was not there yet), so afterPrompt looks at the screen ensureSubmitted read last: with a dialog at
// the bottom, the message counts as delivered only once the transcript has it, else the send fails with delivered
// "unknown" instead of succeeding. No key is pressed on that dialog: nothing structured tells one Claude Code opened
// by itself from one the agent's turn opened, so it is the user's to answer or close.

// afterPrompt follows a prompt typed into Claude in pane at typedAt: ensureSubmitted, then the dialog check above.
// watch reads the transcript from where it ended before the typing (nil: nothing to watch). The result reports whether
// the watch actually saw the prompt; ordinary pane sends retain their legacy nil-error outcomes without it, while a
// route that requires proof of user input can insist on it (#5965). A slash command or `!` line may open a dialog of
// its own (a picker), which the transcript never shows: that is no lost message.
func (n *Node) afterPrompt(ctx context.Context, id, pane, text string, typedAt time.Time, watch *promptWatch) (bool, error) {
	s, err := n.ensureSubmitted(ctx, pane, text, typedAt, watch)
	if err != nil {
		return false, err
	}
	if watch.took() {
		return true, nil
	}
	plain := screen.Plain(s) // no screen: as before, nothing says it was lost
	if localInput(text) || !screen.Choosing(plain) {
		return false, nil
	}
	head := screen.DialogHead(plain)
	if n.logger != nil {
		n.logger.Printf("a dialog opened in %s as a message to %s was submitted, and the transcript does not have it: %s", pane, id, head)
	}
	return false, uncertain(errors.New(i18n.T(i18n.Default, "node-terminal-input.dialog_after_submit", i18n.Args{"dialog": clipDialog(head, 120)})))
}

// promptWatch reads what a session's transcript gets after a prompt is typed: from where the file ended just before
// the typing, so nothing written earlier counts (the previous message, a notification), and with no tail limit (a
// prompt with images is megabytes of base64 on one line: the tail a quick read takes never holds it whole, #6428).
type promptWatch struct {
	path string
	off  int64
	rest []byte // the start of a line not written whole yet
	want []rune // the prompt's words (echoWords)
	seen bool
	// after filters rows when startup must attach after the transcript file appears; older matching prompts are not delivery.
	after time.Time
	lost  bool // the file shrank: written anew, its lines are no longer what came after the typing
}

// usable: the watch can still tell (not nil, its file not written anew).
func (w *promptWatch) usable() bool { return w != nil && !w.lost }

// watchPrompt starts watching id's transcript for text, nil when there is none to watch or the text is local input.
func (n *Node) watchPrompt(id, text string) *promptWatch {
	if localInput(text) {
		return nil
	}
	p := n.transcriptPath(id)
	if p == "" {
		return nil
	}
	st, err := os.Stat(p)
	if err != nil {
		return nil
	}
	return &promptWatch{path: p, off: st.Size(), want: echoWords(text)}
}

// took reports whether a line written since the watch began is the prompt: a message to the agent, or input queued
// while Claude works, whose words start as the prompt's do (a prompt of pictures only: a message of the user's with a
// picture, not one a tool's result carries). Once seen, it stays so; a file that shrank is not read again (lost).
func (w *promptWatch) took() bool {
	if w == nil || w.lost {
		return w != nil && w.seen
	}
	if w.seen {
		return true
	}
	f, err := os.Open(w.path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false
	}
	if st.Size() < w.off { // written anew: what it holds now may be lines from before the typing
		w.lost = true
		return false
	}
	if st.Size() == w.off {
		return false
	}
	buf := make([]byte, st.Size()-w.off)
	got, _ := f.ReadAt(buf, w.off)
	w.off += int64(got)
	lines := bytes.Split(append(w.rest, buf[:got]...), []byte("\n"))
	w.rest = append([]byte(nil), lines[len(lines)-1]...)
	for _, line := range lines[:len(lines)-1] {
		if w.isPrompt(line) {
			w.seen = true
			return true
		}
	}
	return false
}

// promptWords is how many of the prompt's first words a line must have: enough to tell it from another message,
// few enough for the line's own form of a long one.
const promptWords = 24

func (w *promptWatch) isPrompt(line []byte) bool {
	var e struct {
		Type      string          `json:"type"`
		Timestamp json.RawMessage `json:"timestamp"`
		Operation string          `json:"operation"`
		Content   json.RawMessage `json:"content"`
	}
	if json.Unmarshal(line, &e) != nil {
		return false
	}
	if !w.after.IsZero() {
		var at time.Time
		if json.Unmarshal(e.Timestamp, &at) != nil || at.Before(w.after.Add(-time.Second)) {
			return false
		}
	}
	var words []rune
	image := false
	switch e.Type {
	case "queue-operation":
		var content string
		if e.Operation != "enqueue" || json.Unmarshal(e.Content, &content) != nil {
			return false
		}
		words, image = echoWords(content), imageChip.MatchString(content)
	case "user":
		var meta transcript.Meta
		for _, it := range transcript.ParseLine(0, line, &meta) {
			switch {
			case it.Role == "user" && it.Kind == proto.KindText && it.From == "":
				words = append(words, echoWords(it.Text)...)
			case it.Role == "user" && it.Kind == proto.KindImage && it.ToolUseID == "": // not a tool result's picture
				image = true
			}
		}
	default:
		return false
	}
	if len(w.want) == 0 {
		return image
	}
	k := min(len(w.want), promptWords)
	return len(words) >= k && string(words[:k]) == string(w.want[:k])
}

var (
	boxChips     = lazyre.New(`\[(Image|Pasted text) #\d+[^\]]*\]`)
	imageChip    = lazyre.New(`\[Image #\d+\]`)
	attachedNote = lazyre.New(`(?s)<attached_images>.*?</attached_images>`)
)

// longPaste: text Claude may show in its box as a `[Pasted text #n …]` placeholder (several lines, or long), so a
// placeholder there after it was typed is likely it; for a short text the placeholder is someone else's paste.
// Claude takes the pictures' bare path lines out of the paste and keeps their `path:` lines (keepImagePaths): words
// with such a block are always more than the two line breaks Claude Code (2.1.316) shows in its box.
func longPaste(text string) bool {
	t := strings.TrimSpace(attachedNote.ReplaceAllString(text, ""))
	if t != "" && strings.Contains(attachedNote.FindString(text), "\n"+imagePathLine) {
		return true
	}
	return strings.Count(t, "\n") >= 2 || len([]rune(t)) >= 800
}

// pendingPrompt matches our just-pasted input, including text hidden behind Claude's paste placeholder.
// Callers must hold the input turn and stop checking once delivery is confirmed; a placeholder alone is not
// ownership of an arbitrary draft. A short prompt cannot own a long-paste placeholder.
func pendingPrompt(box, prompted string) bool {
	return stillPrompted(box, prompted) || longPaste(prompted) && pastePlaceholder.MatchString(box) &&
		strings.TrimSpace(boxChips.ReplaceAllString(box, "")) == "" || ownPictures(box, prompted)
}

// ownPictures: a prompt of pictures only (no words outside its <attached_images> block) still in the box (#10179). It
// has no words to compare, but Claude Code (2.1.316 and later) keeps each photo's path: line in the box
// (keepImagePaths), and that path is the upload the send just saved under a fresh random name, which nobody else
// types. So the box is the prompt's when, chips left out, it starts with the block and shows one of those path: lines.
// A chip alone is still nothing to tell by: Claude Code before 2.1.316 drops the path: lines, and that box is not
// covered.
func ownPictures(box, prompted string) bool {
	block := attachedNote.FindString(prompted)
	if block == "" || strings.TrimSpace(attachedNote.ReplaceAllString(prompted, "")) != "" {
		return false
	}
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	b := squash(boxChips.ReplaceAllString(box, ""))
	if !strings.HasPrefix(b, "<attached_images>") {
		return false
	}
	for _, l := range strings.Split(block, "\n") {
		p, ok := strings.CutPrefix(strings.TrimSpace(l), imagePathLine)
		if ok && strings.TrimSpace(p) != "" && strings.Contains(b, imagePathLine+squash(p)) {
			return true
		}
	}
	return false
}

// stillPrompted: the input box shows the start of what was prompted. Claude turns an image path into an `[Image #n]`
// chip and a long paste into `[Pasted text #n …]`, so chips are dropped and only the first words (of the first line
// with any, the note of attached images left out) are compared.
func stillPrompted(box, prompted string) bool {
	squash := func(s string) []rune {
		return []rune(strings.Join(strings.Fields(boxChips.ReplaceAllString(s, "")), ""))
	}
	first := ""
	for _, l := range strings.Split(attachedNote.ReplaceAllString(prompted, ""), "\n") {
		if strings.TrimSpace(l) != "" {
			first = l
			break
		}
	}
	b, p := squash(box), squash(first)
	if len(p) > 12 {
		p = p[:12]
	}
	return len(p) > 0 && len(b) >= len(p) && string(b[:len(p)]) == string(p)
}
