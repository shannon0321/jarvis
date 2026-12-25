package artifactwatch

import (
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/repositorywire"
)

const pull = "https://code.example.com/team/repo/pull/7"

func TestOnlyDeliveryRequestLinksAreWatchedAndEachOnce(t *testing.T) {
	t.Parallel()
	repos := []repositorywire.TaskRepository{{Links: []repositorywire.TaskLink{
		{Kind: "pull_request", Number: "7", CanonicalURL: pull},
		{Kind: "pull_request", Number: "8", CanonicalURL: "https://code.example.com/team/repo/pull/8", Role: repositorywire.LinkRoleReference},
		{Kind: "issue", Number: "3", CanonicalURL: "https://code.example.com/team/repo/issues/3"},
	}}, {Links: []repositorywire.TaskLink{{Kind: "pull_request", Number: "7", CanonicalURL: strings.ToUpper(pull[:8]) + pull[8:]}}}}
	if got := Links(repos); len(got) != 1 || got[0] != (Link{Kind: "pull_request", Number: "7", URL: pull}) {
		t.Fatalf("links = %+v", got)
	}
	if got := IssueLinks(repos); !slices.Equal(got, []string{"https://code.example.com/team/repo/issues/3"}) {
		t.Fatalf("issues = %q", got)
	}
	p := Probe(Link{Kind: "pull_request", Number: "7", URL: pull})
	if p.Kind != "command" || p.Command != ProbeCommand || !slices.Equal(p.Args, []string{"pull_request", "7", pull}) {
		t.Fatalf("probe = %+v", p)
	}
}

func TestEachDistinctStateIsAnUpdateAndMergedOrClosedEndsTheWatch(t *testing.T) {
	t.Parallel()
	sample := func(v string) proto.ConditionSample {
		return proto.ConditionSample{State: "exit:0", Matched: true, Value: v}
	}
	open, ok := Observe(pull, sample(`{"state":"open","review":"pending"}`))
	if !ok || open.Terminal || !strings.Contains(open.Detail, pull) || !strings.Contains(open.Detail, "review pending") {
		t.Fatalf("open = %+v", open)
	}
	again, _ := Observe(pull, sample(`{"review":"pending","state":"open"}`))
	approved, _ := Observe(pull, sample(`{"state":"open","review":"approved"}`))
	if again.Key != open.Key || approved.Key == open.Key || !strings.HasPrefix(open.Key, "delivery@"+pull+"@") {
		t.Fatalf("keys: %q %q %q", open.Key, again.Key, approved.Key)
	}
	for _, state := range []string{"merged", "closed"} {
		u, ok := Observe(pull, sample(`{"state":"`+state+`"}`))
		if !ok || !u.Terminal || !strings.Contains(u.Detail, "stops watching") || Open(sample(`{"state":"`+state+`"}`)) {
			t.Fatalf("%s = %+v", state, u)
		}
	}
	for _, bad := range []proto.ConditionSample{{State: "exit:1", Value: `{"state":"open"}`}, sample(`{"state":"weird"}`), sample("")} {
		if _, ok := Observe(pull, bad); ok || Open(bad) {
			t.Fatalf("an unreadable sample was a state: %+v", bad)
		}
	}
	if !Open(sample(`{"state":"open"}`)) {
		t.Fatal("an open request is not open")
	}
}

func TestTheDeliveryGateReadsIssueLinks(t *testing.T) {
	t.Parallel()
	if repo, n, ok := GitHubIssue("https://github.com/example-org/widgets/issues/42"); !ok || repo != "example-org/widgets" || n != 42 {
		t.Fatalf("issue = %q %d %v", repo, n, ok)
	}
	if _, _, ok := GitHubIssue("https://code.example.com/team/repo/issues/3"); ok {
		t.Fatal("another host was read as github.com")
	}
	if err := IssueStillOpen("todo_x", "https://code.example.com/team/repo/issues/3", ""); err == nil || !strings.Contains(err.Error(), "is still open") {
		t.Fatalf("refusal = %v", err)
	}
}
