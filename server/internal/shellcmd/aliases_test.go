package shellcmd

import (
	"slices"
	"testing"
)

func TestShellWords(t *testing.T) {
	for in, want := range map[string][]string{
		`a b  c`:                       {"a", "b", "c"},
		`'x y' "p \"q\" \$r" z\ w`:     {"x y", `p "q" $r`, "z w"},
		`'it'\''s'`:                    {"it's"},
		`export A=1; claude --model=m`: {"export", "A=1", ";", "claude", "--model=m"},
		`cd /x&&claude|tee f &`:        {"cd", "/x", "&&", "claude", "|", "tee", "f", "&"},
		`''`:                           {""},
	} {
		if got := Words(in); !slices.Equal(got, want) {
			t.Errorf("Words(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBashAliases(t *testing.T) {
	got := BashAliases("alias kcc='ANTHROPIC_MODEL=\"m 1\" claude'\nalias -- odd='claude'\nnot an alias\n")
	want := "kcc\x1fANTHROPIC_MODEL=m 1\x1fclaude\x1f\x1eodd\x1fclaude\x1f\x1e"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
