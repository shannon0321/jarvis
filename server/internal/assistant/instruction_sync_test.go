package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type instructionSyncDevs struct{ ruleDevs }

func (d instructionSyncDevs) NodeAnnounced(machine, capability string) bool {
	return capability == nodeproto.InstructionSync || d.ruleDevs.NodeAnnounced(machine, capability)
}

func editFrom(base assistantwire.NotesVersion, text string) assistantwire.NotesEdit {
	return assistantwire.NotesEdit{
		BaseRevision: base.Revision, BaseSHA256: assistantwire.InstructionSHA(base.Text),
		Text: text, FileSHA256: assistantwire.InstructionSHA("disk: " + text),
	}
}

func TestInstructionSyncPrepareAcceptsAnEditAndPreservesTheFrozenRevision(t *testing.T) {
	ctx := t.Context()
	s, hub := ruleService(t, &memStore{})
	nodes := ruleNodes()
	nodes.add("other-machine", "Other computer")
	s.devs = instructionSyncDevs{nodes}
	hub.mu.Lock()
	hub.devices = append(hub.devices, Device{ID: "other-machine", Name: "Other computer", Kind: "local", Home: "/home/other", Online: true})
	hub.hello.Assistant.Machines = append(hub.hello.Assistant.Machines, "other-machine")
	hub.sessions["other-machine"] = nil
	hub.mu.Unlock()
	var seen []assistantwire.InstructionSync
	var edit *assistantwire.NotesEdit
	stubInstructionPrepare(hub, func(_ string, in *assistantwire.InstructionSync) *assistantwire.InstructionResult {
		seen = append(seen, *in)
		if edit != nil && in.AcceptedFile == "" {
			return &assistantwire.InstructionResult{Edit: edit}
		}
		return &assistantwire.InstructionResult{}
	})
	if _, err := s.prepare(ctx, "server"); err != nil {
		t.Fatal(err)
	}
	initial := seen[0]
	if strings.Contains(initial.SystemMD, initial.Rendered.Text) || !strings.Contains(ruleTexts(t, s, hub), initial.Rendered.Text) {
		t.Fatalf("rendering did not split the system prefix from the legacy notes: %#v", initial)
	}
	ruleMessage(s, "")
	proposed := editFrom(initial.Rendered, "An additional rule")
	edit = &proposed

	if _, err := s.SendParams(ctx, SendParams{MachineID: "server", SessionID: ruleMain}); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 || seen[2].AcceptedFile != proposed.FileSHA256 || seen[2].Rendered != initial.Rendered || !seen[2].HoldLayout ||
		seen[2].SystemMD != initial.SystemMD || s.notes(ctx) != proposed.Text || s.settings(ctx).NotesRevision != initial.Rendered.Revision+1 {
		t.Fatalf("incorrect CAS, ACK or frozen snapshot: %#v", seen)
	}
	if err := s.acceptInstructionEdit(ctx, "server", s.assistantRel(), proposed, ""); err != nil || s.settings(ctx).NotesRevision != initial.Rendered.Revision+1 {
		t.Fatalf("a lost ACK replay advanced notes again: %v", err)
	}
	out := ruleMessage(s, "")
	if !strings.Contains(out.RuleNotice, proposed.Text) {
		t.Fatalf("live session did not receive the one-off change: %#v", out)
	}
	ruleDelivered(s, out)
	if out := ruleMessage(s, ""); out.RuleNotice != "" {
		t.Fatalf("received the same one-off change twice: %q", out.RuleNotice)
	}

	// An independent directory sees the current settings without affecting the
	// held Main prefix. Main only advances after its existing compaction receipt.
	edit = nil
	if _, err := s.prepare(ctx, "other-machine"); err != nil {
		t.Fatal(err)
	}
	if got := seen[len(seen)-1]; got.Rendered.Text != proposed.Text || got.Rendered.Revision != initial.Rendered.Revision+1 || got.HoldLayout {
		t.Fatalf("other machine did not see committed notes: %#v", got)
	}
	ruleMessage(s, "recovery-1")
	if _, err := s.prepare(ctx, "server"); err != nil {
		t.Fatal(err)
	}
	if got := seen[len(seen)-1]; got.Rendered.Text != proposed.Text || got.Rendered.Revision != initial.Rendered.Revision+1 || got.HoldLayout {
		t.Fatalf("compaction did not release Main's old version: %#v", got)
	}
}

func TestInstructionSyncMainSendsDespiteOlderNodeFileConflict(t *testing.T) {
	for _, local := range []string{"External rewrite", ""} {
		name := "edited"
		hash := assistantwire.InstructionSHA(local)
		if local == "" {
			name, hash = "deleted", ""
		}
		t.Run(name, func(t *testing.T) {
			s, hub := ruleService(t, &memStore{})
			s.devs = instructionSyncDevs{ruleNodes()}
			stubInstructionPrepare(hub, func(_ string, _ *assistantwire.InstructionSync) *assistantwire.InstructionResult {
				return &assistantwire.InstructionResult{Conflict: &assistantwire.InstructionConflict{
					File: "AGENTS.md", Reason: "system_prefix_changed", LocalSHA256: hash,
				}}
			})
			params, err := s.SendParams(t.Context(), SendParams{MachineID: "server", SessionID: ruleMain,
				Human: true, Params: map[string]any{"text": "Continue our work"}})
			if err != nil || params["text"] != "Continue our work" || params["is_main"] != true || len(hub.prepared) != 1 {
				t.Fatalf("Main did not produce send parameters after the refresh conflict: %v (%v)", params, err)
			}
		})
	}
}

func TestInstructionSyncDivergedNotesAllowSendAndNotifyMainOnce(t *testing.T) {
	ctx := t.Context()
	s, hub := ruleService(t, &planMemStore{memStore: &memStore{}})
	s.devs = instructionSyncDevs{ruleNodes()}
	initial := assistantwire.NotesVersion{Revision: s.settings(ctx).NotesRevision, Text: s.notes(ctx)}
	edit := editFrom(initial, "A local change")
	ruleNotes(t, s, "A change in About me")
	stubInstructionPrepare(hub, func(_ string, in *assistantwire.InstructionSync) *assistantwire.InstructionResult {
		if in.AcceptedFile != "" {
			t.Error("conflicting content was acknowledged")
		}
		return &assistantwire.InstructionResult{Edit: &edit}
	})
	for range 2 {
		if _, err := s.SendParams(ctx, SendParams{MachineID: "server", SessionID: ruleMain}); err != nil {
			t.Fatalf("diverged notes blocked Main: %v", err)
		}
	}
	if s.notes(ctx) != "A change in About me" {
		t.Fatal("the CAS overwrote concurrent settings")
	}
	feed := closeoutFeed(t, s, ruleMain)
	if len(feed) != 1 || feed[0].Kind != feedNotice ||
		strings.Contains(string(feed[0].Body), edit.Text) || strings.Contains(string(feed[0].Body), s.notes(ctx)) {
		t.Fatalf("expected one content-free conflict notice: %#v", feed)
	}
}

func TestInstructionSyncNewMainKeepsBothNotesAndStartsOnce(t *testing.T) {
	ctx := t.Context()
	s, hub := ruleService(t, todoTestDB(t))
	s.devs = instructionSyncDevs{ruleNodes()}
	edit := editFrom(assistantwire.NotesVersion{Text: "Original notes"}, "Local notes")
	ruleNotes(t, s, "Profile notes")
	stubInstructionPrepare(hub, func(_ string, in *assistantwire.InstructionSync) *assistantwire.InstructionResult {
		if in.AcceptedFile != "" {
			t.Fatal("acknowledged a conflicting edit")
		}
		return &assistantwire.InstructionResult{Edit: &edit}
	})
	s.refreshInstructions(ctx)
	if feed := closeoutFeed(t, s, ruleMain); len(feed) != 1 || feed[0].Kind != feedNotice {
		t.Fatalf("missing conflict on the previous Main: %+v", feed)
	}
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	sess, err := s.Start(ctx, StartParams{Main: true, Text: "First message", Untitled: true})
	if err != nil {
		t.Fatal(err)
	}
	if sess.SessionID == "" || s.settings(ctx).Main != sess.SessionID || s.notes(ctx) != "Profile notes" ||
		len(hub.sends) != 1 || hub.sends[0]["text"] != "First message" || hub.sends[0]["cwd"] != "/home/me/.persona/assistant" {
		t.Fatalf("Main did not start in the prepared directory: %+v, sends=%v", sess, hub.sends)
	}
	for range 2 {
		s.refreshInstructions(ctx)
	}
	if feed := closeoutFeed(t, s, sess.SessionID); len(feed) != 1 || feed[0].Kind != feedNotice {
		t.Fatalf("conflict notice missing or duplicated: %+v", feed)
	}
}

func stubSecondNotesEdit(t *testing.T, hub *fakeHub, first, second assistantwire.NotesEdit) {
	t.Helper()
	stubInstructionPrepare(hub, func(_ string, in *assistantwire.InstructionSync) *assistantwire.InstructionResult {
		switch in.AcceptedFile {
		case "":
			return &assistantwire.InstructionResult{Edit: &first}
		case first.FileSHA256:
			return &assistantwire.InstructionResult{Edit: &second}
		default:
			t.Fatal("the second edit was acknowledged")
			return nil
		}
	})
}

func TestInstructionSyncNewMainDuringSecondEdit(t *testing.T) {
	for _, valid := range []bool{true, false} {
		s, hub := ruleService(t, &memStore{})
		s.devs = instructionSyncDevs{ruleNodes()}
		ctx := t.Context()
		base := assistantwire.NotesVersion{Revision: s.settings(ctx).NotesRevision, Text: s.notes(ctx)}
		first, second := editFrom(base, "First notes"), editFrom(base, "Second notes")
		if !valid {
			second.FileSHA256 = ""
		}
		stubSecondNotesEdit(t, hub, first, second)
		sess, err := s.Start(ctx, StartParams{Main: true, Text: "Continue", Untitled: true})
		if s.notes(ctx) != first.Text || len(hub.prepared) != 2 {
			t.Fatalf("unexpected saved notes or preparation count: %d", len(hub.prepared))
		}
		if !valid {
			if err == nil || len(hub.sends) != 0 {
				t.Fatal("invalid proposal allowed a start")
			}
		} else if err != nil || sess.SessionID == "" || len(hub.sends) != 1 || hub.sends[0]["text"] != "Continue" {
			t.Fatalf("second edit blocked or repeated the start: %v, sends=%d", err, len(hub.sends))
		}
	}
}

func TestInstructionSyncNewMainRequiresPreparedDirectory(t *testing.T) {
	s, hub := ruleService(t, &memStore{})
	s.devs = instructionSyncDevs{ruleNodes()}
	stubInstructionPrepare(hub, func(string, *assistantwire.InstructionSync) *assistantwire.InstructionResult {
		return &assistantwire.InstructionResult{Conflict: &assistantwire.InstructionConflict{File: "AGENTS.md", Reason: "managed_file_changed"}}
	})
	if _, err := s.Start(t.Context(), StartParams{Main: true, Text: "First message"}); err == nil || len(hub.sends) != 0 {
		t.Fatalf("started without a prepared directory: err=%v, sends=%v", err, hub.sends)
	}
}

func TestInstructionSyncConcurrentRevisionsAllowOneWriter(t *testing.T) {
	ctx := t.Context()
	store := &memStore{}
	s, hub := ruleService(t, store)
	base := assistantwire.NotesVersion{Revision: s.settings(ctx).NotesRevision, Text: s.notes(ctx)}
	var ready sync.WaitGroup
	ready.Add(2)
	start := make(chan struct{})
	result := make(chan error, 2)
	for _, edit := range []assistantwire.NotesEdit{editFrom(base, "First edit"), editFrom(base, "Second edit")} {
		go func() {
			ready.Done()
			<-start
			result <- s.acceptInstructionEdit(ctx, "server", s.assistantRel(), edit, "")
		}()
	}
	ready.Wait()
	close(start)
	a, b := <-result, <-result
	if (a == nil) == (b == nil) {
		t.Fatalf("expected exactly one accepted edit: %v, %v", a, b)
	}
	if a == nil {
		a = b
	}
	var refused *rpc.Error
	if !errors.As(a, &refused) || refused.Code != assistantwire.CodeInstructionFileConflict {
		t.Fatalf("losing write: %v", a)
	}
	restarted := newServiceOn(t, hub, store)
	after := restarted.settings(ctx)
	winner, loser := "First edit", "Second edit"
	if restarted.notes(ctx) == loser {
		winner, loser = loser, winner
	}
	if after.NotesRevision != base.Revision+1 || restarted.notes(ctx) != winner {
		t.Fatalf("committed revision was not durable: %#v", after)
	}
	var details assistantwire.InstructionConflict
	if err := json.Unmarshal(refused.Data, &details); err != nil || details.BaseSHA256 != assistantwire.InstructionSHA(base.Text) ||
		details.LocalSHA256 != assistantwire.InstructionSHA(loser) || details.RemoteSHA256 != assistantwire.InstructionSHA(winner) ||
		details.RemoteRevision != after.NotesRevision {
		t.Fatalf("missing three-way receipt: %#v (%v)", details, err)
	}
}

func TestInstructionSyncLeavesLegacyNodesOnTheLegacyRendering(t *testing.T) {
	s, hub := ruleService(t, &memStore{})
	stubInstructionPrepare(hub, func(_ string, in *assistantwire.InstructionSync) *assistantwire.InstructionResult {
		if in != nil {
			t.Errorf("an old node received sync parameters: %#v", in)
		}
		return nil
	})
	if _, err := s.prepare(t.Context(), "server"); err != nil || !strings.Contains(ruleTexts(t, s, hub), s.notes(t.Context())) {
		t.Fatalf("old-node prepare: %v", err)
	}
}

func stubInstructionPrepare(hub *fakeHub, handle func(string, *assistantwire.InstructionSync) *assistantwire.InstructionResult) {
	hub.answerNode(DeviceAssistantPrepare, func(machine string, raw json.RawMessage) (any, error) {
		var request struct {
			Dir   string                         `json:"dir"`
			Rules string                         `json:"rules_md"`
			Sync  *assistantwire.InstructionSync `json:"instruction_sync"`
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		hub.prepared = append(hub.prepared, map[string]any{"dir": request.Dir, "rules_md": request.Rules})
		return map[string]any{"cwd": "/home/me/.persona/assistant", "instruction_sync": handle(machine, request.Sync)}, nil
	})
}
