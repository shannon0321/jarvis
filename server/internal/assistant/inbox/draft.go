package inbox

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// draftModelWait is how long a draft may take (the app waits on it).
const draftModelWait = 2 * time.Minute

// draftReply writes a reply to an inbox item in the user's voice (optionally following their instruction).
func (d *Domain) DraftReply(ctx context.Context, id, instruction string) (string, error) {
	owner, language := d.deps.Drafts.DraftProfile(ctx)
	item, ok := d.draftItem(id, language)
	if !ok {
		return "", i18n.ErrEnglish("inbox-errors.no_item")
	}
	extContext, neverQuote := d.extensionContext(ctx)
	prompt := prompts.InboxDraft{Owner: owner, Notes: d.deps.Drafts.DraftNotes(ctx), Language: language, Context: extContext}
	input := prompts.RenderInboxDraftInput(prompts.InboxDraftInput{Language: language, Item: item, Instruction: strings.TrimSpace(instruction)})
	cctx, cancel := context.WithTimeout(ctx, draftModelWait)
	defer cancel()
	// A draft that repeats a sentence an extension marked never to quote (what it keeps about people: evaluations,
	// guesses) is written again once, told so; if that one repeats one too, there is no draft (extension_context.go).
	for {
		text, err := d.deps.Model.CompleteDraft(cctx, prompts.RenderInboxDraft(prompt), input, 1024)
		if err != nil {
			return "", err
		}
		text = strings.TrimSpace(text)
		hit := quotesAny(text, neverQuote)
		if hit == "" {
			return text, nil
		}
		if prompt.Rewrite {
			d.deps.Logf("inbox: draft for %s withheld: the rewrite still repeats a sentence an extension marked never to quote", id)
			return "", ErrDraftWithheld
		}
		d.deps.Logf("inbox: draft for %s repeats a sentence an extension marked never to quote; writing it again", id)
		prompt.Rewrite = true
	}
}

// inboxExtensionEvery is how long the Inbox's extension context is kept: triage asks for it for every item.
const inboxExtensionEvery = time.Minute

// draftContext is the Inbox's extension context as last read, and when.
type draftContext struct {
	mu  sync.Mutex
	at  time.Time
	res assistantwire.ExtensionContextResult
}

// inboxExtensionContext is what the extensions wrote for the Inbox, and the sentences a draft must not repeat.
func (d *Domain) extensionContext(ctx context.Context) ([]prompts.ExtensionContext, []string) {
	c := &d.draftContext
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || d.deps.Clock.Now().Sub(c.at) >= inboxExtensionEvery {
		res, err := d.deps.Drafts.DraftContext(ctx)
		if err != nil {
			res = assistantwire.ExtensionContextResult{}
		}
		c.res, c.at = res, d.deps.Clock.Now()
	}
	var out []prompts.ExtensionContext
	for _, b := range c.res.Blocks {
		out = append(out, prompts.ExtensionContext{Name: textfmt.OneLine(b.Name), Text: b.Text})
	}
	return out, c.res.NeverQuote
}

// neverQuoteShortest is the fewest letters and digits a never-quote sentence must have to be checked: a shorter one
// ("OK", "thanks") would stop ordinary drafts.
const neverQuoteShortest = 6

// quoteKey is s as never-quote sentences are compared: compatibility-normalized (full width as half width), lower
// case, letters and digits only, so spacing, punctuation and case do not hide a repeat.
func quoteKey(s string) string {
	s = strings.ToLower(norm.NFKC.String(s))
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return -1
	}, s)
}

// quotesAny is the first of sentences that text repeats (quoteKey contains its key), "" for none.
func quotesAny(text string, sentences []string) string {
	key := quoteKey(text)
	for _, sentence := range sentences {
		k := quoteKey(sentence)
		if len([]rune(k)) >= neverQuoteShortest && strings.Contains(key, k) {
			return sentence
		}
	}
	return ""
}

// ErrDraftWithheld: the draft repeated a sentence an extension marked never to quote, and so did the rewrite; no draft.
var ErrDraftWithheld = i18n.Err("assistant-inbox_triage.draft_withheld")
