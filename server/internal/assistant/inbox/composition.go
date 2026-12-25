package inbox

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// EventText is the content that belongs to one composed event in a batch.
type EventText struct{ ID, Title, Context string }

// ComposeEvent writes an event for a connector without metadata. Its identity
// comes from the first assigned source message, or from the existing event.
func ComposeEvent(source string, batch connector.InboxThing, assignment connector.GroupAppend, prior *EventText) connector.InboxThing {
	thing := batch
	thing.Group, thing.Meta = nil, nil
	if assignment.Event == "" {
		thing.ID = source + ":" + batch.Thread + "#" + assignment.Messages[0]
		thing.Context = eventText(batch.Context, batch.Group.New, assignment.Messages, true)
	} else if prior != nil {
		thing.ID, thing.Title = prior.ID, prior.Title
		thing.Context = strings.TrimSpace(prior.Context + "\n" + eventText(batch.Context, batch.Group.New, assignment.Messages, false))
	}
	return thing
}

// eventText is the lines of a batch's text about some of its messages (mine). A line naming one of the batch's
// messages (all, lineOwner) starts that message's part and the lines after it go with it; lines before the first such line (a heading) go with every new event (head), not with what is added to
// one. When no line names one: the whole text.
func eventText(text string, all, mine []string, head bool) string {
	isMine := map[string]bool{}
	for _, m := range mine {
		isMine[m] = true
	}
	var heading, out []string
	owner, named := "", false
	for _, l := range strings.Split(text, "\n") {
		if id := lineOwner(l, all); id != "" {
			owner, named = id, true
		}
		switch {
		case owner == "":
			heading = append(heading, l)
		case isMine[owner]:
			out = append(out, l)
		}
	}
	if !named {
		return strings.TrimSpace(text)
	}
	if head {
		out = append(heading, out...)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// lineOwner is the message a line of a batch's text is about: of the batch's ids it names (each as a word of its own:
// m10 is not m1), the one written as id=<id>, else the last one (a line ends with its message's id; an id earlier in it
// is one it answers or quotes). "" for none.
func lineOwner(line string, ids []string) string {
	owner, at := "", -1
	for _, id := range ids {
		for from := 0; id != "" && from < len(line); {
			i := strings.Index(line[from:], id)
			if i < 0 {
				break
			}
			i += from
			end := i + len(id)
			if (i == 0 || !idByte(line[i-1])) && (end == len(line) || !idByte(line[end])) {
				if strings.HasSuffix(line[:i], "id=") {
					return id
				}
				if i > at {
					owner, at = id, i
				}
			}
			from = i + 1
		}
	}
	return owner
}

func idByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-'
}
