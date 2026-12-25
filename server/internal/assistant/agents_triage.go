package assistant

import (
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type agentWake = prompts.AgentWake

func renderWake(w agentWake) string { return prompts.RenderAgentWake(w) }

func renderAnswer(items []agentAnswerItem, language string) string {
	a := prompts.AgentAnswer{Language: language}
	for _, it := range items {
		a.Items = append(a.Items, prompts.AgentAnswerItem{Question: oneLine(it.question), Answer: it.answer})
	}
	return prompts.RenderAgentAnswer(a)
}

// renderDelegatedAnswer is renderAnswer for answers the assistant gave for the user, and why: the agent
// hears that they are the assistant's, and that the user may change them.
func renderDelegatedAnswer(items []agentAnswerItem, reason string, language string) string {
	a := prompts.AgentAnswer{Language: language, ByAssistant: true, Reason: oneLine(reason)}
	for _, it := range items {
		a.Items = append(a.Items, prompts.AgentAnswerItem{Question: oneLine(it.question), Answer: it.answer})
	}
	return prompts.RenderAgentAnswer(a)
}

func renderAuthRelayed(app string, language string) string {
	return prompts.RenderAgentAuthRelayed(prompts.AgentAuthRelayed{Language: language, App: app})
}
