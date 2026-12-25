package taskrefs

import "testing"

func TestReferencesKeepKindOffGitHub(t *testing.T) {
	t.Parallel()
	refs := taskRefs("https://git.example.com/example/project/pull/7 https://github.com/Example/Project/issues/7")
	if len(refs) != 2 || refs[0] != "git.example.com/example/project/pull/7" || refs[1] != "github.com/example/project#7" {
		t.Fatalf("refs %v", refs)
	}
	if got := bareRefs("#12, (#13) a#14 x/y#15 https://h/p#16 &#17;"); len(got) != 2 || got[0] != 12 || got[1] != 13 {
		t.Fatalf("bare %v", got)
	}
}

func TestReferenceScope(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text string
		want bool
	}{
		{"see https://github.com/example/project/pull/3", true},
		{"example/project.", true},
		{"example/project-tools", false},
		{"other-example/project", false},
		{"example/projects", false},
	} {
		if namesRepo(c.text, "example/project") != c.want {
			t.Errorf("namesRepo(%q) = %v", c.text, !c.want)
		}
	}
	if !(TaskReference{WorkDirectories: []string{"/work/project-fix-12"}}).NamesRepository("example/project") ||
		(TaskReference{WorkDirectories: []string{"/work/other"}}).NamesRepository("example/project") {
		t.Error("repository match by working directory")
	}
}
