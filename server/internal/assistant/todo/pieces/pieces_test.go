package pieces

import (
	"slices"
	"strings"
	"testing"
)

func TestBoundedHierarchy(t *testing.T) {
	book := map[string]Links{
		"root": {}, "other": {}, "topic": {PartOf: "root"}, "leaf": {PartOf: "topic"},
	}
	links := func(t Links) Links { return t }
	after := func(_ string, t Links) []string { return t.After }
	for id, want := range map[string]int{"root": 0, "topic": 1, "leaf": 2} {
		if got, ok := Depth(book, links, id); !ok || got != want || Height(book, links, id) != MaxDepth-want {
			t.Errorf("%s: depth %d (%v), height %d", id, got, ok, Height(book, links, id))
		}
	}
	if got := Ancestors(book, links, "leaf"); !slices.Equal(got, []string{"topic", "root"}) {
		t.Fatalf("ancestors: %v", got)
	}
	for _, tc := range []struct{ id, parent, prerequisite, want string }{
		{"", "topic", "", ""},
		{"", "leaf", "", "attach to \"topic\" or root \"root\""},
		{"topic", "other", "", ""},
		{"other", "topic", "", ""}, // attach an empty root as a leaf
		{"root", "other", "", "keep this to-do at the root"},
		{"root", "leaf", "", "cyclic"},
		{"leaf", "topic", "topic", "dependency cycle"},
		{"leaf", "topic", "root", "dependency cycle"},
	} {
		p := Edit{PartOf: &tc.parent}
		if tc.prerequisite != "" {
			p.After = &[]string{tc.prerequisite}
		}
		_, err := Check(book, links, tc.id, p, after)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	book["other"] = Links{PartOf: "root"}
	if _, err := Check(book, links, "topic", Edit{PartOf: new("other")}, after); err == nil || !strings.Contains(err.Error(), "at most 3 levels") {
		t.Fatalf("reparenting a topic under another topic: %v", err)
	}
	book["root"] = Links{PartOf: "leaf"}
	if _, ok := Depth(book, links, "topic"); ok {
		t.Fatal("cycle has a depth")
	}
	if got := Ancestors(book, links, "topic"); !slices.Equal(got, []string{"root", "leaf"}) {
		t.Fatalf("cyclic ancestors: %v", got)
	}
}
