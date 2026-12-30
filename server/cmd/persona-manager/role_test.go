package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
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

func TestManagedCombinedNodeCannotProbeRejectedPendingSibling(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	dir := filepath.Join(root, "releases", "hub")
	for _, path := range []string{dir, bin} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	name := nodeproto.ProgramPersonaNode
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("wrong digest"), 0o700); err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("f", 64)
	state := `{"active":{"roles":{}},"pending":{"candidate":{"platform":"` + runtime.GOOS + "-" + runtime.GOARCH + `","roles":{"node":{"input_key":"` + key + `","version":"` + key + `","file_sha256":"` + key + `","path":"bin/` + name + `"}}}}}`
	if err := os.WriteFile(filepath.Join(dir, "source-state.json"), []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(bin, "personad"+filepath.Ext(name))
	got, note := update.SplitBeside(t.Context(), self, nodeproto.ProgramPersonaNode, func(context.Context, string) (string, error) {
		t.Fatal("probed a managed image as a legacy sibling")
		return "same build", nil
	})
	if got != "" || note != "" {
		t.Fatalf("combined role should stay on personad, got %q (%s)", got, note)
	}
}

func TestFleetPackageMatchesTheResidentPlatformAndProgram(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	key, digest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var state update.SourceState
	raw := `{"active":{"platform":"linux-amd64","packages":{"darwin-arm64":{"personad":{
		"input_key":"` + key + `","version":"` + key + `","file_sha256":"` + digest + `","path":"bin/nodes/personad-darwin-arm64"
	}}}}}`
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	g := state.Active
	r := g.NodePackage(root, "darwin", "arm64", "personad")
	if r.Path != filepath.Join(root, "bin", "nodes", "personad-darwin-arm64") || r.InputKey != key || r.FileSHA256 != digest {
		t.Fatalf("wrong package: %+v", r)
	}
	if g.NodePackage(root, "darwin", "amd64", "personad").Path != "" || g.NodePackage(root, "darwin", "arm64", "persona-node").Path != "" {
		t.Fatal("selected a different platform or program")
	}
	r.Path = "../other"
	g.Packages["darwin-arm64"]["personad"] = r
	if g.NodePackage(root, "darwin", "arm64", "personad").Path != "" {
		t.Fatal("accepted a path outside the installation")
	}
}
