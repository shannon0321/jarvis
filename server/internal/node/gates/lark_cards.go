package gates

import (
	"encoding/json"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// larkSummaryWithContext uses the readable message context when it was fetched; a failed lookup leaves that call's
// old summary untouched. Other gated calls keep their existing text.
func larkSummaryWithContext(commandGates []proto.CommandGate, calls []Call, contexts []larkCardContext, lang i18n.Lang) string {
	var b strings.Builder
	for i, c := range calls {
		if i > 0 {
			b.WriteString("\n\n")
		}
		what := larkActionLabel(c)
		if c.CLI {
			b.WriteString(LarkCLIActor(c.Args) + "在飞书上" + what + LarkRiskNote(c) + "\n" + prettyBody("lark-cli "+ShellJoin(c.Args)))
			continue
		}
		if i < len(contexts) {
			if summary, ok := larkMessageSummary(c, contexts[i], lang); ok {
				b.WriteString(summary)
				continue
			}
		}
		b.WriteString("以你的身份在" + callTitle(commandGates, c) + "上" + what + "\n" + c.Method + " " + c.Path)
		if c.Query != "" {
			b.WriteString("?" + c.Query)
		}
		if body := prettyBody(c.Body); body != "" {
			b.WriteString("\n" + body)
		}
	}
	return b.String()
}

func prettyBody(body string) string {
	var v any
	if json.Unmarshal([]byte(body), &v) == nil {
		if b, err := json.MarshalIndent(v, "", "  "); err == nil {
			body = string(b)
		}
	}
	if r := []rune(body); len(r) > 2000 {
		body = string(r[:2000]) + "…"
	}
	return body
}
