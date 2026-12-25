package schedule

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

func TestUpgradeLeavesAnEditedRoutineWithoutFacts(t *testing.T) {
	formerM := FormerMorningRoutines()
	tasks := []Task{
		{ID: "morning", Repeat: RepeatDaily, Prompt: formerM[len(formerM)-1] + "\n另外提醒我喝水。"},
		{ID: "evening", Repeat: RepeatDaily, Prompt: "我自己写的晚报"},
	}
	if upgradeDefaultRoutines(tasks) {
		t.Fatal("an edited prompt was upgraded")
	}
	if tasks[0].Facts || tasks[1].Facts {
		t.Fatalf("facts were turned on for an edited routine: %+v", tasks)
	}
}

func TestUpgradeTurnsFactsOnForADefaultPrompt(t *testing.T) {
	formerM, formerE := FormerMorningRoutines(), FormerEveningRoutines()
	tasks := []Task{
		{ID: "morning", Repeat: RepeatDaily, Prompt: formerM[0]},
		{ID: "evening", Repeat: RepeatDaily, Prompt: formerE[len(formerE)-1]},
		{ID: "rt_mine", Repeat: RepeatDaily, Prompt: formerM[1]},
	}
	if !upgradeDefaultRoutines(tasks) {
		t.Fatal("nothing upgraded")
	}
	if !tasks[0].Facts || !tasks[1].Facts || tasks[2].Facts {
		t.Fatalf("facts: morning %v evening %v other %v, want on, on, off", tasks[0].Facts, tasks[1].Facts, tasks[2].Facts)
	}
	if tasks[0].Prompt != prompts.RenderMorningRoutine() {
		t.Fatalf("the prompt is the current default: %q", tasks[0].Prompt)
	}

}
