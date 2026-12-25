package harnesspolicy

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The launchers of a computer as the web gets them (spec/fixtures/launchers): one of each CLI the way its node lists it,
// the Codex App's, a runtime's of another agent. The web's tests read the same rows.
func TestDescribedLaunchersFixture(t *testing.T) {
	const path = "../../../spec/fixtures/launchers/listed.json"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Launchers []proto.Launcher `json:"launchers"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Launchers) != 5 {
		t.Fatalf("%d launchers, want one of each CLI, the Codex App's and a runtime's", len(fixture.Launchers))
	}
	for _, l := range fixture.Launchers {
		want := l
		want.AgentType = LauncherCLI(proto.Launcher{Name: l.Name, Agent: l.Agent})
		want.Harness = DescribeLauncher(want, l.Harness.PersonaMcp)
		got, _ := json.Marshal(l)
		if want, _ := json.Marshal(want); string(got) != string(want) {
			t.Errorf("%s in the fixture\n %s\na node says\n %s", l.Name, got, want)
		}
	}
}

func TestLauncherCLI(t *testing.T) {
	for _, tc := range []struct {
		l    proto.Launcher
		want string
	}{
		{proto.Launcher{Name: "work", Agent: "codex", AgentType: "agy"}, "agy"},
		{proto.Launcher{Name: "work", Agent: "codex"}, "codex"},
		{proto.Launcher{Name: "agy"}, "agy"},
		{proto.Launcher{Name: "work"}, "claude"},
		{proto.Launcher{}, "claude"},
	} {
		if got := LauncherCLI(tc.l); got != tc.want {
			t.Errorf("LauncherCLI(%+v) = %q, want %q", tc.l, got, tc.want)
		}
	}
}
