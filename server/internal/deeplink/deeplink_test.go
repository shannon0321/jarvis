package deeplink

import "testing"

// A model links to a page by its path alone. Where its words leave the web app the path gets the hub's address, and
// nothing else in them changes.
func TestWholeWritesTheAddressInFrontOfAPagesPath(t *testing.T) {
	t.Parallel()
	const base = "https://hub.example.com/p/"
	at := At(Session("box 1", "s1"), "cci:step@1#0(a)")
	if at != "/s/box%201/s1?at=cci%3Astep%401%230%28a%29" {
		t.Fatalf("the path of a message: %q", at)
	}
	for in, want := range map[string]string{
		"See [the design](" + at + "), then [the task](/todos/t1).":         "See [the design](https://hub.example.com/p" + at + "), then [the task](https://hub.example.com/p/todos/t1).",
		"[Main](/persona/c1?at=m1)":                                         "[Main](https://hub.example.com/p/persona/c1?at=m1)",
		"[file](/srv/app/main.go) [site](https://example.com/s/a/b) /s/a/b": "[file](/srv/app/main.go) [site](https://example.com/s/a/b) /s/a/b",
	} {
		if got := Whole(base, in); got != want {
			t.Errorf("Whole(%q) = %q, want %q", in, got, want)
		}
		if got := Whole("", in); got != in {
			t.Errorf("without a public address %q became %q", in, got)
		}
	}
}
