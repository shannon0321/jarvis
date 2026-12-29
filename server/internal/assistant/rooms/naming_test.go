package rooms

import (
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestNamed(t *testing.T) {
	people := []assistantwire.RoomPerson{
		{Side: "bob", Name: "Bob", Assistant: "Kira"},
		{Side: "carol", Name: "Carol Ann Smith", Assistant: "Otto"},
		{Side: "dan", Name: "Éva", Assistant: "R2"},
		{Side: "eve", Name: "小美", Assistant: "Milo"},
		{Side: "nobody"},
	}
	bob, carol := Mention{Side: "bob", Name: "Bob"}, Mention{Side: "carol", Name: "Carol Ann Smith"}
	for _, c := range []struct {
		text string
		want []Mention
	}{
		{"Bob, can you take it?", []Mention{bob}},
		{"can you take it, bob", []Mention{bob}},
		{"BOB?", []Mention{bob}},
		{"ask Kira.", []Mention{{Side: "bob", Name: "Kira"}}},
		{"Bob and Kira", []Mention{bob}},                      // one side once, by the person's name
		{"Carol first, then Bob", []Mention{bob, carol}},      // in the people's order, the first word
		{"Carol Ann Smith agreed", []Mention{carol}},          // the whole name
		{"Ann has it", nil},                                   // no other word of it
		{"Smith has it", nil},                                 //
		{"a bobsled, Kiran and Otto2", nil},                   // part of a longer word
		{"Bobé", nil},                                         // or of one with other Latin letters
		{"请Bob看一下", []Mention{bob}},                           // Chinese writes no spaces
		{"问一下小美吧", []Mention{{Side: "eve", Name: "小美"}}},      // and its names stand anywhere
		{"XÉVAX", []Mention{{Side: "dan", Name: "Éva"}}},      // as does every name with other letters
		{"R2 and R2D2", []Mention{{Side: "dan", Name: "R2"}}}, // digits make a word too
		{"R2D2", nil}, //
		{"(Otto)", []Mention{{Side: "carol", Name: "Otto"}}}, //
		{"tell .* everything", nil},                          // a name is text, never a pattern
		{"", nil},                                            //
		{"Milo,kira\nOTTO", []Mention{{Side: "bob", Name: "Kira"}, {Side: "carol", Name: "Otto"}, {Side: "eve", Name: "Milo"}}}, //
	} {
		if got := Named(c.text, people); !slices.Equal(got, c.want) {
			t.Errorf("%q names %v, want %v", c.text, got, c.want)
		}
	}
}
