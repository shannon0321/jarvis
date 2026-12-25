package proto

import (
	"testing"
)

// Only the node's shape passes for a command-input card: anything else naming the tool is refused by the manager.
func TestIsCommandInputCard(t *testing.T) {
	good := Interaction{ID: CommandInputPrefix + "0123456789abcdef", Kind: IxPermission, ToolName: CommandInputTool,
		Fields: []Field{{Key: CommandInputField, Label: "Password:", Secret: true}}}
	if !IsCommandInputCard(good) {
		t.Fatal("the node's card was refused")
	}
	for name, change := range map[string]func(*Interaction){
		"another id":         func(ix *Interaction) { ix.ID = "ix_1" },
		"a question":         func(ix *Interaction) { ix.Kind = IxQuestion },
		"another tool":       func(ix *Interaction) { ix.ToolName = "Bash" },
		"no field":           func(ix *Interaction) { ix.Fields = nil },
		"two fields":         func(ix *Interaction) { ix.Fields = append(ix.Fields, Field{Key: "more"}) },
		"a field not secret": func(ix *Interaction) { ix.Fields = []Field{{Key: CommandInputField}} },
		"an optional field": func(ix *Interaction) {
			ix.Fields = []Field{{Key: CommandInputField, Secret: true, Optional: true}}
		},
		"another key":  func(ix *Interaction) { ix.Fields = []Field{{Key: "password", Secret: true}} },
		"always grant": func(ix *Interaction) { ix.AlwaysKeys = []string{"tool:command_input"} },
	} {
		ix := good
		ix.Fields = append([]Field(nil), good.Fields...)
		change(&ix)
		if IsCommandInputCard(ix) {
			t.Errorf("%s: passed for a command-input card", name)
		}
	}
}
