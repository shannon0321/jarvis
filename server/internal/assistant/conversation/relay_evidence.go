package conversation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const RelayCheckWait = 15 * time.Second

type RelayEvidence struct {
	Text, From, OnceID string
	FromConversation   bool
	TriedAt            time.Time
}

// RelayID derives the original once-only key for queue entries without a saved ID.
func RelayID(to, from, tool, state string, at time.Time, text string) string {
	h := sha256.New()
	for _, part := range []string{to, from, tool, state, at.UTC().Format(time.RFC3339Nano), text} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "relay-" + hex.EncodeToString(h.Sum(nil)[:12])
}

// RelayClockSlack is how much earlier than a try a line may say it was written and still be the try's: the node's
// clock against the manager's.
const RelayClockSlack = 30 * time.Second

// relayContextRe is any context block a line can carry before or around a relay's words: historical snapshots, the
// message source the manager puts in front (prompts.MessageSourceText), the note on a message that came mid-turn.
var relayContextRe = lazyre.New(`(?s)<` + compat.ContextPattern() + `(?:\s[^>]*)?>.*?</` + compat.ContextPattern() + `>\s*`)

// RelayWords is a line's or a relay's own words: its context blocks left out.
func RelayWords(s string) string {
	return strings.TrimSpace(relayContextRe.ReplaceAllString(s, ""))
}

// RelayArrived checks the latest turns for the relay's text and source since the first try that may have gone in.
// An error means the transcript could not be read. A successful read without a match can still miss a late write.
func (d *Domain) RelayArrived(machine, to string, evidence RelayEvidence) (bool, error) {
	text := strings.TrimSpace(evidence.Text)
	want := RelayWords(text)
	ctx, cancel := context.WithTimeout(context.Background(), RelayCheckWait)
	defer cancel()
	res, err := d.transcript.ReadConversation(ctx, machine, to, ReadWindow{Turns: 3})
	if err != nil {
		return false, err
	}
	for _, it := range res.Items {
		if it.Role != "user" || it.Kind != proto.KindText {
			continue
		}
		if !it.TS.IsZero() && it.TS.Before(evidence.TriedAt.Add(-RelayClockSlack)) {
			continue
		}
		if evidence.FromConversation {
			if src := prompts.ItemSource(it); src == nil || src.Kind != proto.SourceConversation || src.ConversationID != evidence.From {
				continue
			}
		}
		if want == "" {
			if id := prompts.RelayMessageID(it.Text); id != "" {
				if id == evidence.OnceID && it.ClientMsgID == "" {
					return true, nil
				}
				continue
			}
			// A relay sent before ids were kept in the transcript must match its rendered context.
			if text == "" || !strings.HasSuffix(strings.TrimSpace(it.Text), text) {
				continue
			}
		}
		if RelayWords(it.Text) != want {
			continue
		}
		return true, nil
	}
	return false, nil
}
