package node

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/files"
	"github.com/shannon0321/jarvis/server/internal/node/folderaccess"
	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestDirectoryParentRoots(t *testing.T) {
	root := string(filepath.Separator)
	if filepath.Separator == '\\' {
		root = filepath.VolumeName(t.TempDir()) + `\`
	}
	cases := []struct{ path, want string }{
		{root, ""},
		{filepath.Join(root, "project"), root},
		{filepath.Join(root, "project", "src"), filepath.Join(root, "project")},
	}
	if filepath.Separator == '\\' {
		cases = append(cases, []struct{ path, want string }{
			{`C:\`, ""},
			{`C:/`, ""},
			{`\\server\share`, ""},
			{`\\server\share\`, ""},
			{`\\server\share\project`, `\\server\share\`},
		}...)
	}
	for _, tc := range cases {
		if got := directoryParent(tc.path); got != tc.want {
			t.Errorf("directoryParent(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestMacDiscoveryLeavesProtectedFoldersUnopened(t *testing.T) {
	n, _ := testNode(t)
	n.discovery = folderaccess.NewDiscovery(n.home)
	music := filepath.Join(n.home, "Music")
	work := filepath.Join(n.home, "project")
	for _, dir := range []string{music, work} {
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "example.txt"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(music, filepath.Join(n.home, "media-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(work, filepath.Join(n.home, "project-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(music, ".git", "HEAD"), []byte("ref: refs/heads/example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	redirect := filepath.Join(n.home, "redirect")
	if err := os.Mkdir(redirect, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(redirect, ".git"), []byte("gitdir: ../Music/.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	metadata := n.discoveryGitMetadata("")
	if place := metadata.physicalGitPlace(redirect); place.branch != "" || place.worktree == "" {
		t.Fatalf("git metadata followed the protected redirect: %+v", place)
	}
	if _, err := n.gitStatus(t.Context(), redirect); !errors.Is(err, files.ErrDiscoveryProtected) {
		t.Fatalf("Git status followed a protected metadata redirect: %v", err)
	}
	if err := os.Symlink(filepath.Join(music, "config"), filepath.Join(work, ".git", "config")); err != nil {
		t.Fatal(err)
	}
	if _, err := n.gitStatus(t.Context(), work); !errors.Is(err, files.ErrDiscoveryProtected) {
		t.Fatalf("Git status followed a protected config: %v", err)
	}
	separate := filepath.Join(n.home, "separate")
	gitDir := filepath.Join(n.home, "metadata")
	for _, dir := range []string{separate, gitDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(separate, ".git"), []byte("gitdir: ../metadata\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(music, "config"), filepath.Join(gitDir, "config")); err != nil {
		t.Fatal(err)
	}
	if _, err := n.gitStatus(t.Context(), separate); !errors.Is(err, files.ErrDiscoveryProtected) {
		t.Fatalf("Git status followed the config of a separate metadata directory: %v", err)
	}
	linked := filepath.Join(n.home, "linked")
	linkedMetadata := filepath.Join(n.home, "linked-metadata")
	for _, dir := range []string{linked, linkedMetadata} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		filepath.Join(linked, ".git"):              "gitdir: ../linked-metadata\n",
		filepath.Join(linkedMetadata, "commondir"): "../project/.git\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(work, ".git", "config")
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("[core]\nrepositoryformatversion = 1\n[extensions]\nworktreeConfig = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(music, "config"), filepath.Join(linkedMetadata, "config.worktree")); err != nil {
		t.Fatal(err)
	}
	if _, err := n.gitStatus(t.Context(), linked); !errors.Is(err, files.ErrDiscoveryProtected) {
		t.Fatalf("Git status followed the linked worktree config: %v", err)
	}
	if place := metadata.physicalGitPlace(music); place.worktree != "" {
		t.Fatalf("git metadata probed a protected workspace directly: %+v", place)
	}
	if place := n.discoveryGitMetadata(music).physicalGitPlace(music); place.branch != "example" {
		t.Fatalf("explicit selection lost git metadata: %+v", place)
	}

	list, err := request(t, n, "dirs.list", map[string]any{"path": n.home})
	if err != nil {
		t.Fatal(err)
	}
	folders := map[string]map[string]any{}
	for _, entry := range list["entries"].([]any) {
		row := entry.(map[string]any)
		folders[row["name"].(string)] = row
	}
	if folders["Music"] == nil || folders["Music"]["is_git"] == true || folders["media-link"] != nil ||
		folders["project"]["is_git"] != true || folders["project-link"]["is_git"] != true {
		t.Fatalf("folder picker: %+v", folders)
	}

	tree, err := request(t, n, proto.MethodMachineFilesList, map[string]any{"path": n.home})
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]map[string]any{}
	for _, entry := range tree["entries"].([]any) {
		row := entry.(map[string]any)
		rows[row["name"].(string)] = row
	}
	if rows["Music"]["kind"] != "dir" || rows["Music"]["mode"] != nil && rows["Music"]["mode"] != "" ||
		rows["media-link"]["target_kind"] == "dir" || rows["media-link"]["link_broken"] == true || rows["project-link"]["target_kind"] != "dir" {
		t.Fatalf("machine browser: %+v", rows)
	}

	find, err := request(t, n, methodFsFind, map[string]any{"cwd": n.home})
	if err != nil {
		t.Fatal(err)
	}
	names := find["files"].([]any)
	if !slices.Contains(names, "project/example.txt") || slices.Contains(names, "Music/example.txt") {
		t.Fatalf("file discovery: %v", names)
	}

	selected, err := request(t, n, "dirs.list", map[string]any{"path": music})
	if err != nil || selected["path"] != music {
		t.Fatalf("explicit directory selection = %v, %v", selected, err)
	}
}

func TestMacDiscoveryRetainsWorkspaceShortcutsAndSelectedPaths(t *testing.T) {
	n, _ := testNode(t)
	n.discovery = folderaccess.NewDiscovery(n.home)
	desktop := filepath.Join(n.home, "Desktop", "project")
	cloud := filepath.Join(n.home, "Library", "Mobile Documents", "project")
	for _, dir := range []string{desktop, cloud} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(desktop, "example.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(n.home, "desktop-link")
	cloudLink := filepath.Join(n.home, "cloud-link")
	for path, target := range map[string]string{alias: desktop, cloudLink: cloud} {
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	if got := n.catalogDir(alias); got != alias {
		t.Fatalf("catalog opened the unselected shortcut: %q", got)
	}
	if !n.dirMatches(alias, []string{desktop}) || !n.dirMatches(cloudLink, []string{cloud}) {
		t.Fatal("an alias whose target is known bypassed its directory rule")
	}
	if n.dirMatches(desktop, []string{"~/blocked"}) || n.dirMatches(alias, []string{"~/blocked"}) {
		t.Fatal("an unrelated directory rule blocked the Desktop workspace")
	}
	if _, err := n.fileService().DiscoveryPath("", cloudLink); !errors.Is(err, files.ErrICloud) {
		t.Fatalf("iCloud shortcut error = %v", err)
	}
	if _, err := request(t, n, "dirs.list", map[string]any{"path": cloudLink}); !errors.Is(err, files.ErrICloud) {
		t.Fatalf("folder picker followed an iCloud shortcut: %v", err)
	}
	n.folders = folderaccess.New(n.listSelectedFolder, folderaccess.Wait)
	if _, err := request(t, n, "workspace.resolve", map[string]any{"path": cloudLink}); !errors.Is(err, files.ErrICloud) {
		t.Fatalf("workspace resolution followed an iCloud shortcut: %v", err)
	}
	if _, err := request(t, n, "workspace.resolve", map[string]any{"path": desktop}); err != nil {
		t.Fatalf("workspace resolution refused explicitly selected Desktop: %v", err)
	}
	missing := filepath.Join(n.home, "project-removed")
	if got := n.projectRoot(missing, map[string]string{}); got != missing {
		t.Fatalf("removed project lost its recorded root: %q", got)
	}

	n.mu.Lock()
	n.metas = map[string]quickMeta{"example": {cwd: desktop, mtime: time.Unix(1, 0)}}
	n.mu.Unlock()
	roots, err := request(t, n, proto.MethodMachineFilesRoots, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range roots["roots"].([]any) {
		row := value.(map[string]any)
		if row["path"] == desktop {
			if row["exists"] == true {
				t.Fatal("protected workspace was verified without selecting it")
			}
			stats, err := request(t, n, methodFsStat, map[string]any{
				"paths": []string{"example.txt"}, "cwd": "~/Desktop/project",
			})
			if err != nil || stats["stats"].([]any)[0].(map[string]any)["kind"] != "file" {
				t.Fatalf("selected workspace stat: %v, %v", stats, err)
			}
			return
		}
	}
	t.Fatalf("recorded Desktop workspace lost its shortcut: %v", roots)
}

func TestMacGitStatusAndWatchDoNotScanARepoRootedAtHome(t *testing.T) {
	n, _ := testNode(t)
	n.discovery = folderaccess.NewDiscovery(n.home)
	app := filepath.Join(n.home, "app")
	for _, dir := range []string{app, filepath.Join(n.home, ".git")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_, err := n.gitStatus(t.Context(), app)
	var refused *rpc.Error
	if !errors.As(err, &refused) || refused.Code != "git_worktree_protected" {
		t.Fatalf("Git status for the enclosing home repository: %v", err)
	}
	if got := n.gitSignature(t.Context(), app); got != "err" {
		t.Fatalf("Git watch scanned the enclosing home repository: %q", got)
	}

	if err := n.checkGitStatusRoot(t.Context(), app, app); err != nil {
		t.Fatalf("explicitly selected Git worktree was refused: %v", err)
	}
}

func TestDirsAndResolveHomePaths(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	n := &Node{home: home}
	paths := []string{"~/project", project}
	if filepath.Separator == '\\' {
		paths = append(paths, `~\project`)
	}
	for _, path := range paths {
		listed, err := n.dirs(t.Context(), path)
		if err != nil {
			t.Fatalf("dirs(%q): %v", path, err)
		}
		if listed.Path != project || listed.Parent != home {
			t.Errorf("dirs(%q) = %+v, want %q under %q", path, listed, project, home)
		}
		if got := pathutil.Resolve(path, "", n.home); got != project {
			t.Errorf("resolvePath(%q) = %q, want %q", path, got, project)
		}
	}
	if got := pathutil.Resolve("~", "", n.home); got != home {
		t.Errorf("home = %q, want %q", got, home)
	}
	if got := pathutil.Resolve("project", "", n.home); got != "" {
		t.Errorf("a relative path without cwd resolved to %q", got)
	}
	if filepath.Separator != '\\' {
		if got := pathutil.Resolve(`~\project`, home, n.home); got != filepath.Join(home, `~\project`) {
			t.Errorf("POSIX backslash path changed: %q", got)
		}
	}
}
