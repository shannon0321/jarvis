package fleettext

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type skewingDevices struct{ skew *proto.RunnerSkew }

func (d skewingDevices) RunnerSkew(string) *proto.RunnerSkew { return d.skew }

// A machine's row says which of its runners take new sessions on another build than the hub's, and which generations
// are pinned past the node's drain bound; a node that does not report its runners gets no such claim.
func TestMachineRowShowsRunnersBehindTheHub(t *testing.T) {
	t.Parallel()
	info := proto.NodeInfo{Capabilities: []string{nodeproto.RunnerBuilds}, Runners: &proto.RunnerBuilds{Installed: "build-2",
		Runners: []proto.RunnerGeneration{
			{Kind: "agy", Gen: "build-0", Pinned: true},
			{Kind: "agy", Gen: "build-1", Current: true},
			{Kind: "codex", Gen: "build-2", Current: true, Installed: true},
		}}}
	skew := info.RunnerSkew("build-2")
	row := NewMachineFacts("box", "box")
	ApplyNodeState(&row, true, true, new(bool), nil, nil, RunnerSkewOf(skewingDevices{skew}, "box"))
	raw, _ := json.Marshal(row)
	var got struct {
		RunnerBuilds struct {
			Behind []proto.RunnerGeneration `json:"behind"`
			Pinned []proto.RunnerGeneration `json:"pinned"`
		} `json:"runner_builds"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.RunnerBuilds.Behind) != 1 || got.RunnerBuilds.Behind[0].Gen != "build-1" ||
		len(got.RunnerBuilds.Pinned) != 1 || got.RunnerBuilds.Pinned[0].Gen != "build-0" {
		t.Fatalf("runner_builds: %s", raw)
	}
	line := FormatMachineFactsSummary([]MachineFacts{row}, true, 0, nil)
	if !strings.Contains(line, "runners_behind_hub=agy:build-1") || !strings.Contains(line, "pinned_runners=agy:build-0") {
		t.Fatalf("summary: %s", line)
	}

	older := info
	older.Capabilities = nil
	quiet := NewMachineFacts("old", "old")
	ApplyNodeState(&quiet, true, true, new(bool), nil, nil, RunnerSkewOf(skewingDevices{older.RunnerSkew("build-2")}, "old"))
	ApplyNodeState(&quiet, true, true, new(bool), nil, nil, RunnerSkewOf(struct{}{}, "old"))
	if raw, _ := json.Marshal(quiet); strings.Contains(string(raw), "runner_builds") {
		t.Fatalf("a node without the capability: %s", raw)
	}
	if line := FormatMachineFactsSummary([]MachineFacts{quiet}, true, 0, nil); strings.Contains(line, "runner") {
		t.Fatalf("summary of a node without the capability: %s", line)
	}
}
