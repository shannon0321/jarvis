//go:build unix

package node

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	repository "github.com/shannon0321/jarvis/server/internal/repositorywire"
	"github.com/shannon0321/jarvis/server/internal/taskworkspace"
)

func TestBackendWorkspaceCrashHelper(t *testing.T) {
	path := os.Getenv("PERSONA_WORKSPACE_CRASH_INPUT")
	if path == "" {
		t.Skip("subprocess helper")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var req taskworkspace.Request
	if err = json.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	n := &Node{home: req.Plan.Node.Home, dir: req.Plan.Node.PersonaHome}
	workspaceCall(t, n, "prepare", req)
	t.Fatal("expected process to be killed at the Git boundary")
}
func TestBackendWorkspaceKilledNodeKeepsCommandLockAndRecovers(t *testing.T) {
	home := workspaceTemp(t)
	remote := workspaceRemote(t, "trunk")
	req := taskworkspace.Request{WorkspaceID: "ws_crash", OperationID: "op_crash", Plan: workspacePlan(t, home, repository.LayoutRoot, remote)}
	dir := workspaceTemp(t)
	input := filepath.Join(dir, "input.json")
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, input, string(raw))
	wrapper := filepath.Join(dir, "git")
	marker := filepath.Join(dir, "completed")
	release := filepath.Join(dir, "release")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$*" in
 *"worktree add"*)
  "$PERSONA_WORKSPACE_REAL_GIT" "$@" || exit "$?"
  : > "$PERSONA_WORKSPACE_CRASH_MARKER"
  while [ -d "${PERSONA_WORKSPACE_CRASH_RELEASE%/*}" ] && [ ! -f "$PERSONA_WORKSPACE_CRASH_RELEASE" ]; do sleep 0.02; done
  exit 0
  ;;
esac
exec "$PERSONA_WORKSPACE_REAL_GIT" "$@"
`
	if err = os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.WriteFile(release, nil, 0600) })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBackendWorkspaceCrashHelper$")
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "PERSONA_WORKSPACE_CRASH_INPUT="+input, "PERSONA_WORKSPACE_REAL_GIT="+realGit, "PERSONA_WORKSPACE_CRASH_MARKER="+marker, "PERSONA_WORKSPACE_CRASH_RELEASE="+release)
	log, err := os.Create(filepath.Join(dir, "helper.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd.Stdout = log
	cmd.Stderr = log
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err = os.Stat(marker); err == nil {
			break
		}
		select {
		case <-ticker.C:
		case err := <-exited:
			data, _ := os.ReadFile(log.Name())
			t.Fatalf("helper exited before Git reached the lock boundary: %v; %s", err, data)
		case <-ctx.Done():
			data, _ := os.ReadFile(log.Name())
			t.Fatalf("Git boundary not reached: %v; %s", ctx.Err(), data)
		}
	}
	// Only kill the Node after Git confirms the checkout is materialized and
	// is holding the command lock. Git waits for an explicit release below.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if _, ok := (<-exited).(*exec.ExitError); !ok || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("helper was not killed: %v", cmd.ProcessState)
	}
	n := &Node{home: home, dir: req.Plan.Node.PersonaHome}
	busy := workspaceCall(t, n, "prepare", req)
	if busy.Error == nil || busy.Error.Code != "operation_busy" {
		t.Fatal("restarted Node replayed while Git still owned the lock", busy)
	}
	writeFile(t, filepath.Join(req.Plan.RootPath, "keep.txt"), "keep")
	writeFile(t, release, "")
	for {
		r := workspaceCall(t, n, "prepare", req)
		if r.State == "ready" {
			if _, err = os.Stat(filepath.Join(req.Plan.RootPath, "keep.txt")); err != nil {
				t.Fatal(err)
			}
			if r.Repositories[0].ResolvedCommit == "" || !r.Repositories[0].Dirty {
				t.Fatal(r)
			}
			break
		}
		if r.Error == nil || r.Error.Code != "operation_busy" {
			t.Fatal(r)
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("command lock was not released: %v", ctx.Err())
		}
	}
}
