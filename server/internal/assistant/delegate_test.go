package assistant

import (
	"testing"
)

// The supervisor's answer to a card reaches the agent saying it is the assistant's, and why.
func TestDelegatedAnswerToTheAgent(t *testing.T) {
	golden(t, "agent_answer.delegated", renderDelegatedAnswer([]agentAnswerItem{{"用哪个方案？", "用 D4"}}, "D4 是 Agent 推荐的，和任务不冲突", ""))
}
