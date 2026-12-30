package knowledge

import (
	"context"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type handedKey struct{}

type handed struct {
	key  string
	work Place
}

// HandingOver says that the message sent with ctx to the Agent under key hands it work at p.
func HandingOver(ctx context.Context, key string, p Place) context.Context {
	return context.WithValue(ctx, handedKey{}, handed{key, p})
}

// command says whether text is a line the Agent's CLI runs itself (a slash command, a "!" shell line), which has to stay
// the message's first words.
func command(text string) bool {
	t := strings.TrimLeft(transcript.StripInjected(text), " \t")
	return strings.HasPrefix(t, "/") || strings.HasPrefix(t, "!")
}

// Message is text, on its way to the Agent under key, behind what that Agent is to hear of the owner's rules, and what
// records that it heard once the message arrived (nil: nothing to record). Work handed over brings its rules; an Agent
// told none is told those of the task atWork finds it at; any other hears only what changed. dispatches: it hands out
// work.
func (d *Domain) Message(ctx context.Context, key, text string, dispatches bool, atWork func() (Place, bool)) (string, func()) {
	if !d.Mounted() || command(text) {
		return text, nil
	}
	var work *Place
	if h, ok := ctx.Value(handedKey{}).(handed); ok && h.key == key {
		work = &h.work
	} else if !d.Heard(ctx, key) {
		p, ok := atWork()
		if !ok {
			return text, nil
		}
		work = &p
	}
	block, told := d.Tell(ctx, key, work, dispatches)
	return prompts.WithConversationRole(text, block), told
}

// First is prompt, the first message of a new Agent with work at p, behind the owner's rules of it; told records that the
// Agent under key got them.
func (d *Domain) First(ctx context.Context, prompt string, p Place) (string, func(key string)) {
	if !command(prompt) {
		if block, told := d.Brief(ctx, p); told != nil {
			return prompts.WithConversationRole(prompt, block), told
		}
	}
	return prompt, func(string) {}
}
