package assistant

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type standingRepositoryFixture struct{ main, tree, other string }

func newStandingRepositoryFixture(t *testing.T) standingRepositoryFixture {
	t.Helper()
	root := t.TempDir()
	f := standingRepositoryFixture{main: filepath.Join(root, "source"), tree: filepath.Join(root, "elsewhere", "worktree"), other: filepath.Join(root, "source-copy")}
	git := func(dir string, args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", dir}, args...)...)
		command.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Example", "GIT_AUTHOR_EMAIL=dev@example.com", "GIT_COMMITTER_NAME=Example", "GIT_COMMITTER_EMAIL=dev@example.com")
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	git(root, "init", "--initial-branch=main", f.main)
	if err := os.MkdirAll(filepath.Join(f.main, "server"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.main, "server", "app.txt"), []byte("example\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git(f.main, "add", ".")
	git(f.main, "commit", "-m", "Add example")
	git(f.main, "remote", "add", "origin", "https://example.com/team/app.git")
	git(f.main, "worktree", "add", "-b", "worker", f.tree)
	git(root, "init", "--initial-branch=main", f.other)
	git(f.other, "remote", "add", "origin", "https://example.com/team/app.git")
	return f
}
func standingFixtureIdentity(t *testing.T, cwd string) proto.RepositoryIdentity {
	t.Helper()
	read := func(args ...string) string {
		command := exec.Command("git", append([]string{"-C", cwd}, args...)...)
		out, err := command.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	physical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	root := read("rev-parse", "--show-toplevel")
	if root == "" {
		return proto.RepositoryIdentity{Version: 1, PathResolved: true, Cwd: physical}
	}
	common := read("rev-parse", "--git-common-dir")
	if !filepath.IsAbs(common) {
		common = filepath.Join(physical, common)
	}
	return proto.RepositoryIdentity{Version: 1, PathResolved: true, IsRepo: true, Cwd: physical, Root: root, CommonDir: filepath.Clean(common), Origin: read("config", "--get", "remote.origin.url")}
}
func standingFixtureNode(t *testing.T, f *fakeHub) {
	t.Helper()
	f.answerNode("git.status", func(_ string, args json.RawMessage) (any, error) {
		var params struct {
			Cwd          string `json:"cwd"`
			IdentityOnly bool   `json:"identity_only"`
		}
		if err := json.Unmarshal(args, &params); err != nil {
			t.Fatal(err)
		}
		if !params.IdentityOnly {
			t.Fatal("authorization matching requested full status")
		}
		return standingFixtureIdentity(t, params.Cwd), nil
	})
}
func TestStandingAuthorizationRepositoryForgedOriginAndWorktree(t *testing.T) {
	fixture := newStandingRepositoryFixture(t)
	s, f := newQuietService(t)
	standingFixtureNode(t, f)
	for _, test := range []struct {
		scope, cwd string
		want       bool
	}{
		{fixture.main, fixture.tree, true}, {fixture.main, filepath.Join(fixture.tree, "server"), true},
		{filepath.Join(fixture.main, "server"), filepath.Join(fixture.tree, "server"), true}, {filepath.Join(fixture.main, "server"), fixture.tree, false}, {fixture.main, fixture.other, false},
	} {
		got, err := s.standingScopeMatches(t.Context(), "box", test.scope, test.cwd)
		if err != nil || got != test.want {
			t.Errorf("scope %s cwd %s: %v %v", test.scope, test.cwd, got, err)
		}
	}
}

func TestStandingAuthorizationRepositoryIdentityUnavailable(t *testing.T) {
	for _, unavailable := range []bool{true, false} {
		name := "old_node"
		if unavailable {
			name = "unavailable_node"
		}
		t.Run(name, func(t *testing.T) {
			s, f := newQuietService(t)
			f.answerNode("git.status", func(_ string, _ json.RawMessage) (any, error) {
				if unavailable {
					return nil, errors.New("node unavailable")
				}
				return proto.RepositoryIdentity{}, nil
			})
			for _, cwd := range []string{"/code/app/server", "/code/app/vendor/other", "/code/application"} {
				got, err := s.standingScopeMatches(t.Context(), "box", "/code/app", cwd)
				if err != nil || got {
					t.Errorf("unproven scope %s matched: %v %v", cwd, got, err)
				}
			}
		})
	}
}
func TestStandingAuthorizationRepositoryOriginScope(t *testing.T) {
	s, f := newQuietService(t)
	f.answerNode("git.status", func(_ string, args json.RawMessage) (any, error) {
		var params struct {
			Cwd string `json:"cwd"`
		}
		_ = json.Unmarshal(args, &params)
		root, common, origin := "/work/main", "/git/main", "example.com/team/app"
		if strings.HasPrefix(params.Cwd, "/work/clone") {
			root = "/work/clone"
			common = "/git/clone"
		}
		if strings.HasPrefix(params.Cwd, "/work/different") {
			root = "/work/different"
			common = "/git/different"
			origin = "example.com/team/other"
		}
		return proto.RepositoryIdentity{Version: 1, IsRepo: true, Cwd: params.Cwd, Root: root, CommonDir: common, Origin: origin}, nil
	})
	for _, test := range []struct {
		scope, cwd string
		want       bool
	}{{"/work/main", "/work/clone", false}, {"/work/main/server", "/work/clone/server", false}, {"/work/main/server", "/work/clone/server-copy", false}, {"/work/main", "/work/different", false}} {
		got, err := s.standingScopeMatches(t.Context(), "box", test.scope, test.cwd)
		if err != nil || got != test.want {
			t.Errorf("%+v: %v %v", test, got, err)
		}
	}
}

// The directories Main named for a card's go-ahead are resolved on the session's node, through home and symlinks, and
// each must lie in the grant's repository; nothing that needs a shell to read is resolved.
func TestStandingAuthorizationPathsPhysicalRepository(t *testing.T) {
	fixture := newStandingRepositoryFixture(t)
	for _, directory := range []string{fixture.main + ".", filepath.Join(fixture.main, "$HOME", "source")} {
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		command := exec.Command("git", "init", "--initial-branch=main", directory)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("init independent repository: %s %v", out, err)
		}
	}
	s, f := newQuietService(t)
	f.answerNode("git.status", func(_ string, args json.RawMessage) (any, error) {
		var params struct {
			Cwd string `json:"cwd"`
		}
		if err := json.Unmarshal(args, &params); err != nil {
			return nil, err
		}
		if params.Cwd == "~" || strings.HasPrefix(params.Cwd, "~/") {
			params.Cwd = filepath.Dir(fixture.main) + strings.TrimPrefix(params.Cwd, "~")
		}
		physical, err := filepath.EvalSymlinks(params.Cwd)
		if err != nil {
			return nil, err
		}
		if info, err := os.Stat(physical); err != nil || !info.IsDir() {
			return nil, errors.New("not a directory")
		}
		return standingFixtureIdentity(t, physical), nil
	})
	for _, test := range []struct {
		name string
		path []string
		want bool
	}{
		{"none", nil, true},
		{"relative_inside", []string{"./server"}, true},
		{"bare_relative_inside", []string{"server"}, true},
		{"file_inside", []string{"server/app.txt"}, false},
		{"absolute_inside", []string{filepath.Join(fixture.main, "server")}, true},
		{"home_inside", []string{"~/source/server"}, true},
		{"worktree_home", []string{"~/elsewhere/worktree/server"}, true},
		{"one_outside", []string{"./server", "../source-copy"}, false},
		{"trailing_parent", []string{"./.."}, false},
		{"nested_trailing_parent", []string{"server/../.."}, false},
		{"relative_outside", []string{"../source-copy"}, false},
		{"dotted_sibling", []string{fixture.main + "."}, false},
		{"home_outside", []string{"~/source-copy"}, false},
		{"variable", []string{"$HOME/source/server"}, false},
		{"tilde_inside_name", []string{"server/~backup"}, false},
		{"empty", []string{""}, false},
		{"missing_path", []string{"./missing"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := s.standingPathsMatch(t.Context(), "box", fixture.main, fixture.main, test.path); got != test.want {
				t.Fatalf("path scope = %v, want %v", got, test.want)
			}
		})
	}
}
