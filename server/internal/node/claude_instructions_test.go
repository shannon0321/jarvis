package node

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// readingClaude is a claude that keeps, per conversation, what Claude Code 2.1.358 gives its model at a start: in
// read-<id> the instruction files, in text-<id> their text, in skills-<id> the skills by the name it tells them by, and
// in added-<id> the folders it was given beside its own.
//
//   - With the project setting source it reads the files from the root of the file system down to its folder: CLAUDE.md,
//     or AGENTS.md where none of these folders has a CLAUDE.md. It then has the folder's skills too, less those a
//     setting keeps from the model.
//   - With the switch it reads the CLAUDE.md of each added folder, whatever the sources, but no AGENTS.md.
//   - An import goes in only from inside its own folder, and each path once. A plugin's skills take no setting.
const readingClaude = `case " $* " in *" --session-id "* | *" --resume "*) ;; *) exit ;; esac
sources=user,project,local settings=/dev/null
for a in "$@"; do
	case $flag in
	--setting-sources) sources=$a ;;
	--add-dir) added="$added $a" ;;
	--plugin-dir) plugins="$plugins $a" ;;
	--settings) settings=$a ;;
	--session-id | --resume) id=$a ;;
	esac
	flag=$a
done
cwd=$(pwd -P) seen=
for f in read text skills added; do : >"$HOME/$f-$id"; done
echo $added >"$HOME/added-$id"
load() {
	[ -f "$1" ] || return
	file=$(readlink "$1") || file=$(basename "$1")
	case $file in /*) ;; *) file=$(cd "$(dirname "$1")" && pwd -P)/$file ;; esac
	case $2:$file in import:"$cwd"/* | :*) ;; *) return ;; esac
	case "$seen " in *" $file "*) return ;; esac
	seen="$seen $file"
	echo "$file" >>"$HOME/read-$id"
	cat "$file" >>"$HOME/text-$id"
	for import in $(sed -n 's/^@//p' "$file"); do
		case $import in /*) load "$import" import ;; *) load "$(dirname "$file")/$import" import ;; esac
	done
}
skill() {
	for s in "$1"/*/SKILL.md; do
		[ -f "$s" ] || continue
		name=$(basename "$(dirname "$s")")
		[ -n "$2" ] || ! grep -Eq "\"$name\":\"(off|user-invocable-only)\"" "$settings" || continue
		echo "$2$name" >>"$HOME/skills-$id"
	done
}
case ,$sources, in *,project,*)
	above= dir=$cwd
	while [ "$dir" != / ]; do above="$dir $above" dir=$(dirname "$dir"); done
	name=AGENTS.md
	for dir in $above; do [ ! -f "$dir/CLAUDE.md" ] || name=CLAUDE.md; done
	for dir in $above; do load "$dir/$name"; done
	skill "$cwd/.claude/skills" ;;
esac
[ "$CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD" != 1 ] || for dir in $added; do load "$dir/CLAUDE.md"; done
for plugin in $plugins; do
	[ -f "$plugin/.claude-plugin/plugin.json" ] || continue
	case $(cat "$plugin/.claude-plugin/plugin.json") in *'"skills": ["./"]'*) skill "$plugin" persona: ;; *) skill "$plugin/skills" persona: ;; esac
done
: >"$HOME/done-$id"
case " $* " in *" stream-json "*) ;; *) exit ;; esac
while read -r line; do
	case $line in
	*'"control_request"'*) request=${line#*'"request_id":"'}
		echo '{"type":"control_response","response":{"subtype":"success","request_id":"'"${request%%'"'*}"'","response":{"totalTokens":10,"maxTokens":100,"memoryFiles":['"$(
			sed 's/.*/{"path":"&","type":"Project"},/' "$HOME/read-$id")"'{"path":"/memory/MEMORY.md","type":"AutoMem"}]}}}' | tr -d '\n'
		echo ;;
	*) echo '{"type":"system","subtype":"init","claude_code_version":"2.1.358"}'
		echo '{"type":"result","subtype":"success"}' ;;
	esac
done
`

// readingClaudeHome is a home with that claude, on the launcher that starts it as it is and on one that keeps only the
// user's setting source, and a node there.
func readingClaudeHome(t *testing.T) (*Node, string) {
	t.Helper()
	fakeClaudeHomeBash(t, readingClaude)
	home := os.Getenv("HOME")
	wrapper := "#!/bin/sh\nexec claude --setting-sources user \"$@\"\n"
	if err := os.WriteFile(filepath.Join(home, "bin", "user-settings-only"), []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	probedLaunchers(t, map[string]string{"claude": "claude", "user-settings-only": "claude"})
	freshLaunchers(t, proto.Launcher{Name: "claude"}, proto.Launcher{Name: "user-settings-only"})
	n := codexTestNode(t)
	n.home, n.dir, n.bin = home, mkdir(t, filepath.Join(home, ".persona")), "/persona/bin/personad"
	n.claudeV.set("2.1.358")
	if err := n.writeClaudeConfig(); err != nil {
		t.Fatal(err)
	}
	withFakeHub(t, n)
	return n, home
}

// given is what that claude kept of conversation id under kind, by line.
func given(t *testing.T, home, kind, id string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, kind+"-"+id))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}

// A Claude conversation in a folder of the owner's has the instruction files of its repository once, whatever its
// launcher: a coding Agent and a task the assistant runs there, each new and resumed, in a repository, in a worktree and
// in a folder of one. The repository's folder is never one it is given: a setting, a hook or a server of it is on exactly
// where the launcher has it on.
func TestClaudeStartsHaveTheRepositoryInstructions(t *testing.T) {
	starts := map[string]func(t *testing.T, n *Node, launcher, cwd, id string, resume bool){"agent": startAsAgent, "task": startAsTask}
	for _, launcher := range []string{"claude", "user-settings-only"} {
		for way, start := range starts {
			t.Run(way+" on "+launcher, func(t *testing.T) {
				n, home := readingClaudeHome(t)
				repo, worktree := realPath(mkdir(t, filepath.Join(home, "repo"))), realPath(mkdir(t, filepath.Join(home, "worktrees", "repo")))
				writeFile(t, filepath.Join(repo, ".git", "HEAD"), "")
				writeFile(t, filepath.Join(worktree, ".git"), "gitdir: "+repo+"/.git/worktrees/repo\n")
				for _, dir := range []string{repo, worktree} {
					writeFile(t, filepath.Join(dir, "AGENTS.md"), "rules\n@docs/more.md\n")
					writeFile(t, filepath.Join(dir, "docs", "more.md"), "more\n")
				}
				const first, second, third, fourth = "0f8fad5b-d9cb-469f-a165-70867728950e", "7d4a3c1e-1111-4222-8333-444455556666",
					"9b2f1c3d-2222-4333-8444-555566667777", "1a2b3c4d-5555-4666-8777-88889999aaaa"
				inRepo, inWorktree := []string{repo + "/AGENTS.md", repo + "/docs/more.md"}, []string{worktree + "/AGENTS.md", worktree + "/docs/more.md"}
				for _, tc := range []struct {
					id, cwd string
					resume  bool
					want    []string
				}{{first, repo, false, inRepo}, {first, repo, true, inRepo}, {second, worktree, false, inWorktree}, {second, worktree, true, inWorktree},
					// Claude Code imports nothing from above the folder it works in, the root's own import among it.
					{third, mkdir(t, filepath.Join(repo, "docs", "in")), false, inRepo[:1]}} {
					start(t, n, launcher, tc.cwd, tc.id, tc.resume)
					var files []string
					for _, file := range given(t, home, "read", tc.id) {
						if !strings.HasPrefix(file, realPath(n.dir)+"/") { // Persona's import of them
							files = append(files, file)
						}
					}
					if !slices.Equal(files, tc.want) {
						t.Errorf("%s (resumed %v) read %q, want %q once", tc.cwd, tc.resume, files, tc.want)
					}
					var skills []string
					if way != "task" {
						skills = []string{"persona:persona-office"}
					}
					if got := given(t, home, "skills", tc.id); !slices.Equal(got, skills) {
						t.Errorf("%s (resumed %v) was told of the skills %q, want %q", tc.cwd, tc.resume, got, skills)
					}
					for _, added := range given(t, home, "added", tc.id) {
						if !strings.HasPrefix(added, realPath(n.dir)+"/") {
							t.Errorf("%s (resumed %v) was given the folder %s", tc.cwd, tc.resume, added)
						}
					}
				}

				bare := mkdir(t, filepath.Join(home, "bare"))
				start(t, n, launcher, bare, fourth, false)
				if files, added := given(t, home, "read", fourth), given(t, home, "added", fourth); len(files)+len(added) != 0 {
					t.Errorf("a folder without instruction files: read %q, given %q", files, added)
				}
			})
		}
	}
}

// startAsAgent starts or resumes a coding Agent the way the node's runner does, and waits until Claude has started.
func startAsAgent(t *testing.T, n *Node, launcher, cwd, id string, resume bool) {
	t.Helper()
	host := &RuntimeHost{node: n, path: n.runtimePath()}
	driver := claude.NewRuntime(claude.Config{State: filepath.Join(n.dir, "companions", "claude.json"),
		Launchers: func(named, cwd string) []claude.LauncherSpec { return host.launchersOf("claude", named, cwd) }})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	here, there := net.Pipe()
	defer here.Close()
	peer, connected := rpc.New("host", here), make(chan struct{}, 1)
	peer.OnRequest = func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "runtime.hello" {
			connected <- struct{}{}
		}
		return nil, nil
	}
	go func() { _ = driver.Serve(ctx, there) }()
	go func() { _ = peer.Serve(ctx, here) }()
	<-connected
	method, params := "session.start", map[string]any{"session_id": id, "cwd": cwd, "launcher": launcher}
	if resume {
		method, params = "session.resume", map[string]any{"resume_session_id": id, "cwd": cwd, "launcher": launcher}
	}
	done := filepath.Join(n.home, "done-"+id)
	_ = os.Remove(done)
	if err := peer.Call(ctx, method, params, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "Claude to start", func() bool { return fileExists(done) })
	if err := peer.Call(ctx, "session.close", map[string]any{"session_id": id}, nil); err != nil {
		t.Fatal(err)
	}
}

// startAsTask starts or resumes a chat of the assistant in cwd, as a task that runs in a folder the owner chose does.
func startAsTask(t *testing.T, n *Node, launcher, cwd, id string, resume bool) {
	t.Helper()
	ctx, session := withNewID(t.Context(), id), ""
	if resume {
		transcript := filepath.Join(n.home, id+".jsonl")
		writeFile(t, transcript, `{"type":"user","message":{"role":"user","content":"hello"}}`+"\n")
		n.setPath(id, transcript)
		ctx, session = t.Context(), id
	}
	if _, err := n.assistantSend(ctx, session, cwd, launcher, "hello", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	n.stopAssistant(id)
}

// The assistant's own skills, Persona's and the owner's, reach a Claude chat on every launcher, each once. With a switch
// of the owner's on one of them the chat keeps what Claude Code finds by itself, less that one: a plugin's take none.
func TestClaudeChatsHaveTheAssistantSkills(t *testing.T) {
	for _, launcher := range []string{"claude", "user-settings-only"} {
		t.Run(launcher, func(t *testing.T) {
			n, home := readingClaudeHome(t)
			t.Setenv("PERSONA_SKILLS_DIR", filepath.Join(home, ".persona", "skills"))
			writeFile(t, filepath.Join(assistantskills.UserDir(), "notes", "SKILL.md"), "---\nname: notes\ndescription: the owner's\n---\n")
			if _, err := request(t, n, "assistant.prepare", map[string]any{"dir": ".persona/assistant", "rules_md": "rules\n"}); err != nil {
				t.Fatal(err)
			}
			cwd := identity.AssistantDir(home)
			chat := func(id string) []string {
				t.Helper()
				if _, err := n.assistantSend(withNewID(t.Context(), id), "", cwd, launcher, "hello", nil, "", ""); err != nil {
					t.Fatal(err)
				}
				var loaded []string // the row's word on it is Claude Code's own
				waitFor(t, "the chat's report", func() bool {
					for _, row := range n.assistantSessions() {
						if row.SessionID == id && row.Facets != nil {
							loaded = row.Facets.InstructionFiles
						}
					}
					return len(loaded) != 0
				})
				if want := given(t, home, "read", id); !slices.Equal(loaded, want) {
					t.Errorf("the chat's row says it loaded %q, Claude Code %q", loaded, want)
				}
				n.stopAssistant(id)
				skills := given(t, home, "skills", id)
				slices.Sort(skills)
				return skills
			}
			const first, second = "0f8fad5b-d9cb-469f-a165-70867728950e", "7d4a3c1e-1111-4222-8333-444455556666"
			if got, want := chat(first), []string{"persona:notes", "persona:persona-lego", "persona:persona-office", "persona:persona-view"}; !slices.Equal(got, want) {
				t.Errorf("a chat was told of %q, want %q", got, want)
			}
			if got := given(t, home, "text", first); !slices.Equal(got, []string{"@AGENTS.md", "rules"}) {
				t.Errorf("a chat read %q", got)
			}
			writeFile(t, filepath.Join(home, ".claude", "settings.json"), `{"skillOverrides":{"notes":"off"}}`)
			want := []string{"persona-lego", "persona-office", "persona-view"}
			if launcher != "claude" {
				want = nil // as before the plugin
			}
			if got := chat(second); !slices.Equal(got, want) {
				t.Errorf("with notes off a chat was told of %q, want %q", got, want)
			}
		})
	}
}
