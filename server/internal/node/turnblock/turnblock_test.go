package turnblock

import "testing"

func TestJoinKeepsTheOrderAndSkipsWhatIsEmpty(t *testing.T) {
	t.Parallel()
	if got := Join("", " ", "", "\n"); got != "" {
		t.Fatalf("Join of nothing = %q", got)
	}
	if got, want := Join(" recovery\n", "notice", "board", "errors"), "recovery\nnotice\nboard\nerrors"; got != want {
		t.Fatalf("Join = %q, want %q", got, want)
	}
	if got, want := Join("", "notice", "board", ""), "notice\nboard"; got != want {
		t.Fatalf("Join = %q, want %q", got, want)
	}
}
