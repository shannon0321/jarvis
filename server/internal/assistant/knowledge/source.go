package knowledge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Records is what the manager holds of the owner beside what they typed (Memory).
type Records interface {
	// Card is the owner's answer to decision card id; answered is false while they have not answered it.
	Card(ctx context.Context, id string) (answer string, answered bool, err error)
	AboutMe(ctx context.Context) string
}

const (
	// saidWindow is how far back the owner's words are looked for: a rule is recorded when it is said.
	saidWindow    = 7 * 24 * time.Hour
	shortestQuote = 6 // characters: less says nothing that only the owner could have said
	longestAnswer = 200
)

var cardID = lazyre.New(`^odc_[0-9a-f]{8,}$`)

// proof is the owner of one session's rule writes (knowledgemcp.Owner).
type proof struct{ d *Domain }

// Proof is the line of evidence for quote: the owner's answer to the card quote names, or quote itself when the owner
// typed it, word for word apart from spacing, to the main conversation in the last week.
func (p proof) Proof(ctx context.Context, quote string) (string, error) {
	quote = strings.TrimSpace(quote)
	if cardID.MatchString(quote) {
		answer, answered, err := p.d.records.Card(ctx, quote)
		if err != nil {
			return "", fmt.Errorf("card %s could not be read: %w", quote, err)
		}
		if !answered {
			return "", fmt.Errorf("card %s is not one the owner has answered", quote)
		}
		if r := []rune(answer); len(r) > longestAnswer {
			answer = string(r[:longestAnswer]) + "…"
		}
		return quote + ": " + answer, nil
	}
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	want := squash(quote)
	if utf8.RuneCountInString(want) < shortestQuote {
		return "", fmt.Errorf("quote at least %d characters of the owner's own words", shortestQuote)
	}
	var typed []string
	if p.d.memory != nil {
		var err error
		if typed, err = p.d.memory.OwnerWordsSince(ctx, p.d.now().Add(-saidWindow)); err != nil {
			return "", fmt.Errorf("the owner's messages could not be read: %w", err)
		}
	}
	if !slices.ContainsFunc(typed, func(words string) bool { return strings.Contains(squash(transcript.StripInjected(words)), want) }) {
		return "", errors.New("the owner typed no such words to the main conversation in the last 7 days; quote them verbatim, or give the odc_ id of a card they answered")
	}
	return "“" + quote + "”", nil
}

func (p proof) AboutMe(ctx context.Context) string { return p.d.records.AboutMe(ctx) }

// Changed puts the change on the main conversation's line, where the owner can undo it. A rule only said again changes
// nothing.
func (p proof) Changed(ctx context.Context, change engine.RuleChange) {
	if p.d.lines == nil || change.Action == "confirmed" {
		return
	}
	if err := p.d.lines.Add(ctx, change); err != nil {
		p.d.logf("knowledge: tell the owner of a rule change: %v", err)
	}
}

// Remembered puts a non-rule knowledge creation or update on the main conversation's feed.
func (p proof) Remembered(ctx context.Context, change engine.MemoryChange) {
	if p.d.lines == nil || change.Title == "" || change.Page == "" {
		return
	}
	change.Category = categoryLabel(p.d.lang(ctx), change.Category, change.Kind)
	if err := p.d.lines.AddMemory(ctx, change); err != nil {
		p.d.logf("knowledge: tell the owner of a memory change: %v", err)
	}
}
