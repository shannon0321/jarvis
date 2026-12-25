package inbox

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	ChainLimit        = 50
	ChainMessageLimit = 10
	ChainMessageText  = 200
)

type ReceivedMessage struct {
	Sender, Text string
}

type ReceiptSource struct {
	Last, Sender, StartPosition, Context, Preview string
	UpdatedAt                                     time.Time
	Count                                         int
	Feishu, Mail                                  bool
	UIDs                                          []uint32
}

type ReceiptHistory struct {
	Last     string
	Count    int
	UIDs     []uint32
	ChainAt  time.Time
	HasChain bool
}

type Reception struct {
	At                     time.Time
	Count                  int
	Sender, Text, Position string
	UID                    uint32
	Messages               []ReceivedMessage
}

// ReceiveBatch projects one source update on the handling chain.
func ReceiveBatch(l i18n.Lang, now time.Time, source ReceiptSource, prev ReceiptHistory, readContext bool) (Reception, bool) {
	if source.Last == prev.Last && prev.Last != "" {
		return Reception{}, false
	}
	fresh := prev.Last == "" && !prev.HasChain
	n := source.Count - prev.Count
	if fresh {
		n = source.Count
	}
	n = max(n, 1)
	at := source.UpdatedAt.UTC()
	if at.IsZero() || at.After(now.Add(time.Minute)) {
		at = now.UTC()
	}
	if at.Before(prev.ChainAt) {
		at = prev.ChainAt
	}
	batch := Reception{At: at, Count: n, Sender: source.Sender, Text: ReceivedText(l, source.Mail, n, source.Sender)}
	switch {
	case source.Feishu:
		batch.Position = batchStart(source.StartPosition, source.Last, prev.Last, n, fresh)
	case source.Mail:
		for _, uid := range source.UIDs {
			if !slices.Contains(prev.UIDs, uid) {
				batch.UID = uid
				break
			}
		}
		if batch.UID == 0 && len(source.UIDs) > 0 {
			batch.UID = source.UIDs[len(source.UIDs)-1]
		}
	}
	if readContext {
		batch.Messages = ContextMessages(source.Context, n)
	}
	return batch, true
}

func PreviewMessage(source ReceiptSource, n int) (ReceivedMessage, bool) {
	if n == 1 && strings.TrimSpace(source.Preview) != "" {
		return ReceivedMessage{Sender: source.Sender, Text: textfmt.Clip(textfmt.OneLine(source.Preview), ChainMessageText)}, true
	}
	return ReceivedMessage{}, false
}

// MergeReception updates the first receipt's count and presentation without changing its identity or start link.
func MergeReception(l i18n.Lang, mail bool, earlier Reception, latest Reception) Reception {
	latest.Count += earlier.Count
	if earlier.Sender != latest.Sender {
		latest.Sender = ""
	}
	latest.Text = ReceivedText(l, mail, latest.Count, latest.Sender)
	return latest
}

func tierWord(l i18n.Lang, tier string) string {
	switch tier {
	case string(connector.TierFYI), string(connector.TierNoise):
		return i18n.T(l, "assistant-inbox_chain.tier_"+tier)
	}
	return i18n.T(l, "assistant-inbox_chain.tier_action")
}

func TriagedText(l i18n.Lang, tier, reason string, urgent bool) (text, detail string) {
	word := tierWord(l, tier)
	key := "assistant-inbox_chain.triaged"
	if urgent && tier == string(connector.TierAction) {
		key = "assistant-inbox_chain.triaged_urgent"
	}
	text, detail = i18n.T(l, key, i18n.Args{"tier": word}), word
	if r := strings.TrimSpace(reason); r != "" {
		detail = i18n.T(l, "assistant-inbox_chain.triaged_detail", i18n.Args{"tier": word, "reason": r})
	}
	return text, detail
}

func ReceivedText(l i18n.Lang, mail bool, count int, sender string) string {
	key := "assistant-inbox_chain.received"
	if mail {
		key = "assistant-inbox_chain.received_mail"
	}
	if sender != "" {
		key += "_from"
	}
	return i18n.T(l, key, i18n.Args{"count": count, "sender": sender})
}

// batchStart is the Feishu position of a batch's first message: the item's start for its first batch; else, the
// positions being a chat's running number, the one n before the newest (never at or before what was there), else
// the message the batch follows.
func batchStart(position, current, previous string, n int, fresh bool) string {
	if fresh && position != "" {
		return position
	}
	last, err1 := strconv.ParseInt(current, 10, 64)
	before, err2 := strconv.ParseInt(previous, 10, 64)
	if err1 == nil && err2 == nil && last > before {
		return strconv.FormatInt(max(last-int64(n)+1, before+1), 10)
	}
	if previous != "" {
		return previous
	}
	return current
}

// contextLine is a message line of a chat's context as the Feishu plugin writes it: "[01-02 15:04] <name>(@-mentioned me): ...",
// with the full-width parentheses and colon matched below. The line's trailing notes for the AI ("(id=…, 回复 …)") are
// left out of the text.
// i18n-ignore: parse the original punctuation and mention marker in stored sender lines.
var contextLine = lazyre.New(`^\[[^\]]{1,20}\] ([^：]{1,60}?)(（@了我）)?：(.*?)(?: \(id=[^()]*\))?$`)

// ContextMessages are the newest n message lines of a chat's context; nil when its lines don't read as messages.
func ContextMessages(context string, n int) []ReceivedMessage {
	if context == "" || n <= 0 {
		return nil
	}
	var out []ReceivedMessage
	for _, line := range strings.Split(context, "\n") {
		if m := contextLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			out = append(out, ReceivedMessage{Sender: m[1], Text: textfmt.Clip(strings.TrimSpace(m[3]), ChainMessageText)})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out[max(len(out)-n, 0):]
}
