package agyruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestProfileDiagnosisRequiresHostEvidence(t *testing.T) {
	t.Parallel()
	for _, signed := range []bool{false, true} {
		r := newTestRuntime(t, RuntimeConfig{HostSignedIn: func(ctx context.Context, name string) bool { return signed && name == "example" }})
		err := nativeStartFailure(&acp.Error{Code: acp.CodeAuthRequired})
		got := r.diagnoseStart(t.Context(), "example", nil, err)
		var re *rpc.Error
		if !errors.As(got, &re) || re.Code != proto.TurnErrorNotLoggedIn || (got != err) != signed {
			t.Fatal(got)
		}
		if signed && string(re.Data) != `{"delivered":"none","reason":"launcher_profile_auth"}` {
			t.Fatal(string(re.Data))
		}
	}
}

type startupErrorServer struct{ Server }

func (startupErrorServer) StderrTail() string {
	return "demo host could not open https://example.com/config"
}

func TestEarlyHostExitPreservesTheStartupDiagnostic(t *testing.T) {
	t.Parallel()
	r := newTestRuntime(t, RuntimeConfig{})
	got := r.diagnoseStart(t.Context(), "demo", startupErrorServer{}, acp.ErrClosed)
	var re *rpc.Error
	if !errors.As(got, &re) || re.Code != "unavailable" || string(re.Data) != `{"delivered":"none"}` ||
		re.Message != "demo host could not open [url]" {
		t.Fatalf("startup close reported %v", got)
	}
}

func TestResumeMissingWorktreeReturnsWorkdirGoneBeforeStartingHost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, nil)
		defer f.close()
		id, agent := f.started(t, nil)
		f.stored(t)
		_ = agent.Stop()
		synctest.Wait()
		if err := os.Remove(f.cwd); err != nil {
			t.Fatal(err)
		}
		send := f.call(t, "session.send", id, map[string]any{"text": "demo routine", "supervision_delivery": true})
		synctest.Wait()
		select {
		case <-f.agents:
			t.Fatal("a host was started after the worktree was removed")
		default:
		}
		var re *rpc.Error
		if err := send.wait(t); !errors.As(err, &re) || re.Code != proto.CodeWorkdirGone ||
			decode[map[string]string](t, re.Data)["delivered"] != "none" {
			t.Fatalf("missing worktree returned %v", err)
		}
		if _, err := os.Stat(f.cwd); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing worktree was recreated: %v", err)
		}
	})
}

// A conversation is read, resumed and written in the one store that has it: its native database, or an export left of one.
// A folder of its name says nothing. An Agent makes one in the terminal's store when it is given a path the conversation
// names to leave a file at, before the conversation runs or while it does, and an empty database comes of a look at one.
func TestAConversationLivesInTheStoreThatHasIt(t *testing.T) {
	t.Parallel()
	const (
		native = "conversations/" + fixtureConversation + ".db"
		older  = "conversations/" + fixtureConversation + ".pb"
		export = "brain/" + fixtureConversation + "/.system_generated/logs/transcript.jsonl"
		full   = "brain/" + fixtureConversation + "/.system_generated/logs/transcript_full.jsonl"
		left   = "brain/" + fixtureConversation + "/scratch/report.md"
	)
	for _, tc := range []struct {
		name           string
		ours, terminal []string
		want           string
	}{
		{"a new one is Persona's", nil, nil, "ours"},
		{"the terminal's keeps its store when it is resumed", nil, []string{native, export}, "terminal"},
		{"an older CLI's", nil, []string{older}, "terminal"},
		{"one that only its export is left of", nil, []string{export}, "terminal"},
		{"one that only its full export is left of", nil, []string{full}, "terminal"},
		{"Persona's", []string{native, export}, nil, "ours"},
		{"Persona's, with a file left under its name", []string{native, export}, []string{left}, "ours"},
		{"a file left before it is stored", nil, []string{left}, "ours"},
		{"Persona's, copied to the terminal's", []string{native, export}, []string{native, export}, "ours"},
		{"one without a first line, with another database of its name", []string{native}, []string{native}, "ours"},
		{"the terminal's, opened in a hosted shell, which makes a database in Persona's", []string{native}, []string{native, export}, "terminal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for store, files := range map[string][]string{"ours": tc.ours, "terminal": tc.terminal} {
				for _, name := range files {
					writeInventoryFile(t, filepath.Join(root, store, name), "fixture")
				}
			}
			terminal := filepath.Join(root, "terminal")
			if got := ConversationRoot(terminal, filepath.Join(root, "ours"), fixtureConversation); got != filepath.Join(root, tc.want) {
				t.Errorf("got %s, want %s", filepath.Base(got), tc.want)
			}
			if got := ConversationRoot(terminal, "", fixtureConversation); got != terminal {
				t.Errorf("without a store of Persona's: %s", got)
			}
		})
	}
	root := t.TempDir()
	writeInventoryFile(t, filepath.Join(root, "terminal", native), "")
	if got := ConversationRoot(filepath.Join(root, "terminal"), filepath.Join(root, "ours"), fixtureConversation); got != filepath.Join(root, "ours") {
		t.Errorf("an empty database is no conversation: %s", got)
	}
}

// An Agent that was asked to leave a file in the conversation's folder writes it into the terminal's store, for only the
// conversation's own server sees Persona's at that path. The turn under way and the ones after it are still found, noted
// and resumed where the conversation is: a server that looked elsewhere would open an empty one in its place.
func TestAFileLeftUnderItsNameMovesNoConversation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var terminal string
		f := newFixture(t, func(cfg *RuntimeConfig) { // as a node runs it: Persona's store beside the terminal's
			terminal = filepath.Join(cfg.Home, "terminal")
			cfg.Data, cfg.ManagedData = terminal, cfg.Data
		})
		id, agent := f.started(t, nil)
		if agent.profile.NativeHistory {
			t.Fatal("a new conversation started on the terminal's store")
		}
		f.stored(t)
		f.turned(t, agent, id)

		writeInventoryFile(t, filepath.Join(terminal, "brain", fixtureConversation, "scratch", "report.md"), "what it was asked for")
		prompt := f.prompted(t, agent, id, "go on", "message-2", 2)
		agent.reply(t, prompt.ID, map[string]any{"stopReason": "end_turn", "usage": map[string]int{"totalTokens": 3}})
		synctest.Wait()
		noted, err := os.ReadFile(filepath.Join(f.data, "brain", fixtureConversation, ".persona-inputs.json"))
		if err != nil || !strings.Contains(string(noted), "message-2") {
			t.Errorf("the message is not noted beside its transcript: %s, %v", noted, err)
		}

		if _, err := runtimeCall(t, f.r, "session.modes", id, map[string]any{"permission_mode": proto.ModePlan}); err != nil {
			t.Fatal(err)
		}
		send := f.call(t, "session.send", id, map[string]any{"text": "now plan"})
		next := f.agent(t)
		<-agent.Done()
		if next.profile.NativeHistory {
			t.Error("the new server was started on the terminal's store")
		}
		if resume := next.open(t, acp.MethodSessionResume); decode[acp.SessionRequest](t, resume.Params).SessionID != fixtureConversation {
			t.Fatalf("resume = %s", resume.Params)
		}
		next.expect(t, acp.MethodSessionPrompt)
		f.writeStep(t, 4, "USER_INPUT")
		if err := send.wait(t); err != nil {
			t.Fatal(err)
		}
		f.close()
	})
}
