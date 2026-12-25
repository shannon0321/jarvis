package prompts

// EffectSplit is task_plan's refusal of a task outside the split between verification and effect: Kind mixed (it
// verifies and performs Actions), effect_readonly or effect_ungated (an effect task that is read-only, or lacks after
// that review accepted already or a gated root).
type EffectSplit struct {
	Kind    string
	Actions []string
}

// RenderEffectSplit explains the refusal and the accepted shape, with an example.
func RenderEffectSplit(in EffectSplit) string { return render("assistant/effect_split", in) }

// EffectRefused is the command boundary's refusal of an effect command: Action from the vocabulary, the session's
// to-do, whether its task is an effect task, and its prerequisites not yet accepted.
type EffectRefused struct {
	Action, Todo string
	Effect       bool
	Blockers     []string
}

// RenderEffectRefused is the reason the refused command's Agent reads.
func RenderEffectRefused(in EffectRefused) string { return render("assistant/effect_refused", in) }
