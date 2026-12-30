package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/fleettext"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/update"
)

func TestNodeReceiptProjectsAnIndependentRunnerGeneration(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	key := strings.Repeat("a1", 32)
	dir := filepath.Join(root, "releases", "hub")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	state := `{"active":{"platform":"linux-amd64","roles":{"node":{"path":"bin/persona-node","input_key":"` + key + `","version":"` + key + `","file_sha256":"` + strings.Repeat("b2", 32) + `"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "source-state.json"), []byte(state), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := update.ReadSourceState(root)
	if err != nil {
		t.Fatal(err)
	}
	g := s.Active
	role := g.Program(root, "node", "linux", "amd64", "persona-node")
	if role.InputKey != key || g.Program(root, "node", "linux", "arm64", "persona-node").InputKey != "" ||
		g.Program(root, "node", "linux", "amd64", "personad").InputKey != "" {
		t.Fatalf("wrong target for %v", role)
	}
	info := proto.NodeInfo{Version: key, Runners: &proto.RunnerBuilds{Installed: key, Runners: []proto.RunnerGeneration{
		{Kind: "codex", Gen: key, Current: true}, {Kind: "codex", Gen: "older", Pinned: true},
	}}}
	if info.RunnerSkew(role.InputKey) != nil {
		t.Fatal("claimed runners without the capability")
	}
	info.Capabilities = []string{nodeproto.RunnerBuilds}
	row := fleettext.NewMachineFacts("test", "test")
	fleettext.ApplyNodeState(&row, true, true, new(bool), nil, nil, info.RunnerSkew(role.InputKey))
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Builds proto.RunnerSkew `json:"runner_builds"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Builds.Target != key || got.Builds.ImageBehind ||
		len(got.Builds.Behind) != 0 || len(got.Builds.Pinned) != 1 {
		t.Fatalf("runner projection: %s (%v)", raw, err)
	}
	for _, bad := range []string{strings.ToUpper(key), key[1:], key + "a", strings.Repeat("x", 64)} {
		role.InputKey, role.Version = bad, bad
		g.Roles["node"] = role
		if g.Program(root, "node", "linux", "amd64", "persona-node").InputKey != "" {
			t.Errorf("accepted invalid key %q", bad)
		}
	}
}
