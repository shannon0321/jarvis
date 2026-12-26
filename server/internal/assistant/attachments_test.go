package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type homeRealDevices struct {
	fakeDevices
	summaries map[string]devicewire.Summary
}

func (d homeRealDevices) Summary(id string) (devicewire.Summary, bool) {
	s, ok := d.summaries[id]
	return s, ok
}

// fakeFiles is what the nodes answer for attachments (#2437): files on the assistant's computer ("server") read with
// file.chunk, uploads on any other written with file.upload.*.
type fakeFiles struct {
	mu        sync.Mutex
	on        map[string][]byte // path on "server" → contents
	uploads   []map[string]any  // file.upload.begin params, with "machine"
	chunks    int               // file.chunk reads that carried data
	uploadErr error             // file.upload.begin's answer when set (a node too old for uploads)
	wrote     map[string][]byte // upload name → the bytes sent for it
}

func newFakeFiles(f *fakeHub, on map[string][]byte) *fakeFiles {
	ff := &fakeFiles{on: on}
	f.answerNode("file.chunk", func(machine string, raw json.RawMessage) (any, error) {
		var req proto.FileChunkRequest
		_ = json.Unmarshal(raw, &req)
		ff.mu.Lock()
		defer ff.mu.Unlock()
		data, ok := ff.on[req.Path]
		if machine != "server" || !ok {
			return nil, errors.New("no such file")
		}
		out := proto.FileChunk{Path: req.Path, Name: req.Path[strings.LastIndex(req.Path, "/")+1:], Size: int64(len(data)), Revision: "r1"}
		if strings.HasSuffix(req.Path, ".png") {
			out.Mime = "image/png"
		}
		if req.Length > 0 {
			ff.chunks++
			out.Data = data[req.Offset:min(int64(len(data)), req.Offset+int64(req.Length))]
		}
		return out, nil
	})
	f.answerNode("file.upload.begin", func(machine string, raw json.RawMessage) (any, error) {
		var p map[string]any
		_ = json.Unmarshal(raw, &p)
		p["machine"] = machine
		ff.mu.Lock()
		defer ff.mu.Unlock()
		if ff.uploadErr != nil {
			return nil, ff.uploadErr
		}
		ff.uploads = append(ff.uploads, p)
		return map[string]any{"upload_id": "u" + p["name"].(string)}, nil
	})
	f.answerNode("file.upload.chunk", func(_ string, raw json.RawMessage) (any, error) {
		var p struct {
			UploadID string `json:"upload_id"`
			Data     []byte `json:"data"`
		}
		_ = json.Unmarshal(raw, &p)
		ff.mu.Lock()
		defer ff.mu.Unlock()
		if ff.wrote == nil {
			ff.wrote = map[string][]byte{}
		}
		name := strings.TrimPrefix(p.UploadID, "u")
		ff.wrote[name] = append(ff.wrote[name], p.Data...)
		return map[string]any{}, nil
	})
	f.answerNode("file.upload.end", func(machine string, raw json.RawMessage) (any, error) {
		var p struct {
			UploadID string `json:"upload_id"`
		}
		_ = json.Unmarshal(raw, &p)
		return proto.UploadedFile{Path: "/home/me/.persona/uploads/terminal/2026-11-09/ab12-" + strings.TrimPrefix(p.UploadID, "u")}, nil
	})
	return ff
}

// The tools take only absolute paths, at most attachmentsMost, repeats dropped.
// ownerAttached: the owner's message id, carrying in text the paths of what they attached, comes in conversation
// self's turn.
func ownerAttached(s *Service, self, id, text string) {
	s.turnCtx.Delivered(self, turnctx.OfOwner(id, text))
}

// The attachments a call may hand on are the pictures and files the owner sent in this turn, numbered in the order
// sent: as the transcript has their message (a picture the node saved), else as the app sent it. A path they wrote
// that is no upload, an earlier turn's picture and a supervision round's call have no number.
func TestTurnAttachmentsAreWhatTheOwnerSentThisTurn(t *testing.T) {
	s, f := newTaskService(t)
	f.sessions["server"] = nil
	said := "看下这个日志 /tmp/build-20261109-120000.log 和 /code/app/main.go"
	f.setItems(
		proto.Item{Seq: 1, Role: "user", Kind: proto.KindText, ClientMsgID: "m0", Text: "旧图\n\n<attached_images>\n/x/conv1/images/0.png\n</attached_images>"},
		proto.Item{Seq: 2, Role: "user", Kind: proto.KindText, ClientMsgID: "m1",
			Text: said + "\n\n<attached_images>\n/x/conv1/images/1.png\npath:/x/conv1/images/1.png\n</attached_images>"})
	s.turnCtx.Ended("conv1")
	givenOwnerTurn(s, "conv1", "m1", said, time.Now())
	ctx := s.withTurn(context.Background(), "conv1")
	got, err := s.turnAttachments(ctx, "server", "conv1", []int{2, 1, 2})
	if err != nil || strings.Join(got, ",") != "/x/conv1/images/1.png,/tmp/build-20261109-120000.log" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := s.turnAttachments(ctx, "server", "conv1", []int{3}); err == nil || !strings.Contains(err.Error(), "the owner sent 2 in this turn") {
		t.Fatalf("a number none has: %v", err)
	}
	f.setItems() // the transcript does not have the message yet: the app's text serves
	if got, err := s.turnAttachments(ctx, "server", "conv1", []int{1}); err != nil || strings.Join(got, ",") != "/tmp/build-20261109-120000.log" {
		t.Fatalf("from the app's text: %q %v", got, err)
	}
	s.turnCtx.Ended("conv1")
	givenPersonaTurn(s, "conv1", &proto.MessageSource{Kind: proto.SourceSupervision}, "round")
	if _, err := s.turnAttachments(s.withTurn(context.Background(), "conv1"), "server", "conv1", []int{1}); err == nil ||
		!strings.Contains(err.Error(), "sent no picture or file in this turn") {
		t.Fatalf("a supervision round: %v", err)
	}
}

// On the assistant's own computer the paths go as they are, nothing read or copied; the picture ends the message in
// the <attached_images> block a picture sent straight to an agent ends with.
func TestAttachmentsOnTheSameComputerAreNotCopied(t *testing.T) {
	s, f := newTaskService(t)
	f.sessions["server"] = nil
	ff := newFakeFiles(f, nil)
	h := s.handAttachments(context.Background(), "server", "server", []string{"/tmp/notes-20261109-120000.txt", "/x/conv1/images/1.png"}, nil)
	if ff.chunks != 0 || len(ff.uploads) != 0 || h.Copied || len(h.Missing) != 0 {
		t.Fatalf("copied on the same computer: %+v %+v", h, ff.uploads)
	}
	got := withAttachments("看图修 bug", h)
	want := "看图修 bug\n\nFiles from the user:\n- /tmp/notes-20261109-120000.txt\n<attached_images>\n/x/conv1/images/1.png\npath: /x/conv1/images/1.png\n</attached_images>"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// On another computer each file is read from the assistant's and uploaded into the agent's uploads/terminal; what
// cannot come (gone, too big, a node too old) is named instead, and the hand-off still goes.
func TestAttachmentsAreCopiedToAnotherComputer(t *testing.T) {
	s, f := newTaskService(t)
	f.sessions["server"] = nil
	big := make([]byte, attachmentMostBytes+1)
	ff := newFakeFiles(f, map[string][]byte{"/x/conv1/images/1.png": []byte("png-bytes"), "/tmp/n-20261109-120000.txt": []byte("SECRET"), "/tmp/big.bin": big})
	h := s.handAttachments(context.Background(), "server", "box", []string{"/x/conv1/images/1.png", "/tmp/n-20261109-120000.txt", "/tmp/gone.txt", "/tmp/big.bin"}, nil)
	if !h.Copied || len(h.Pictures) != 1 || len(h.Files) != 1 || len(h.Missing) != 2 {
		t.Fatalf("%+v", h)
	}
	if len(ff.uploads) != 2 || ff.uploads[0]["machine"] != "box" || ff.uploads[0]["dest"] != "terminal" {
		t.Fatalf("uploads %+v", ff.uploads)
	}
	text := h.text()
	if !strings.Contains(text, "(copied from the assistant's computer to this one)") || !strings.Contains(text, "/home/me/.persona/uploads/terminal/2026-11-09/ab12-1.png") ||
		!strings.Contains(text, "/tmp/gone.txt（") || !strings.Contains(text, "over 50 MB") || !strings.HasSuffix(text, "</attached_images>") {
		t.Fatalf("text:\n%s", text)
	}
	if said := h.said(); !strings.Contains(said, "2 handed (copied") || !strings.Contains(said, "not handed: /tmp/gone.txt") {
		t.Fatalf("said %q", said)
	}

	ff.uploadErr = errors.New("unknown method file.upload.begin")
	h = s.handAttachments(context.Background(), "server", "box", []string{"/tmp/n-20261109-120000.txt"}, nil)
	if len(h.Files) != 0 || len(h.Missing) != 1 || !strings.Contains(h.Missing[0], "unknown method") {
		t.Fatalf("an old node: %+v", h)
	}
}

// A task's attachments are found when the plan is made (AttachFrom is the conversation's computer) and copied to its computer when it starts, ending its first message.
func TestTaskPlanHandsAttachmentsToItsAgent(t *testing.T) {
	s, f := newTaskService(t)
	ctx := context.Background()
	f.sessions["server"] = nil
	ff := newFakeFiles(f, map[string][]byte{"/x/conv1/images/1.png": []byte("png-bytes")})
	ownerAttached(s, "conv1", "m1", "看看这张图 /x/conv1/images/1.png，别碰 /home/me/.ssh/id_ed25519")
	bad, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": "看图", "prompt": "看看这张图", "role": "worker", "machine": "box", "cwd": "/code/app",
		"attachments": []int{2}}}})
	if _, err := s.toolTaskPlanFrom(ctx, "server", "conv1", bad); err == nil || !strings.Contains(err.Error(), "task 1: attachment") {
		t.Fatalf("a disallowed attachment: %v", err)
	}
	good, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{"title": "看图", "prompt": "看看这张图", "role": "worker", "machine": "box", "cwd": "/code/app",
		"attachments": []int{1}}}})
	if _, err := s.toolTaskPlanFrom(ctx, "server", "conv1", good); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the agent to start", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == 1 })
	f.mu.Lock()
	prompt, _ := f.starts[0]["prompt"].(string)
	f.mu.Unlock()
	visible := strings.TrimSpace(transcript.StripHiddenContext(prompt))
	if !strings.HasPrefix(visible, "看看这张图") || !strings.HasSuffix(prompt, "<attached_images>\n/home/me/.persona/uploads/terminal/2026-11-09/ab12-1.png\npath: /home/me/.persona/uploads/terminal/2026-11-09/ab12-1.png\n</attached_images>") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	if len(ff.uploads) != 1 || ff.uploads[0]["machine"] != "box" {
		t.Fatalf("uploads %+v", ff.uploads)
	}
}

// agent_send copies a picture and a file to the agent's computer and ends the text with them, the picture in the
// <attached_images> block a picture sent straight to the agent ends with.
func TestAgentSendHandsAttachments(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.setItems(proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: "m1",
		Text: "/tmp/n-20261109-120000.txt 也一起给它\n\n<attached_images>\n/x/conv1/images/1.png\n</attached_images>"})
	ownerAttached(s, "conv1", "m1", "/tmp/n-20261109-120000.txt 也一起给它")
	newFakeFiles(f, map[string][]byte{"/x/conv1/images/1.png": []byte("png-bytes"), "/tmp/n-20261109-120000.txt": []byte("SECRET")})
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle})
	args := json.RawMessage(`{"session_id":"s1abcdef","text":"看这张图和这个文件","attachments":[2,1]}`)
	res, err := s.runTool(ctx, "server", "conv1", "agent_send", args)
	if err != nil {
		t.Fatal(err)
	}
	texts := sentToAgent(f)
	text := texts[len(texts)-1]
	if !strings.HasPrefix(text, "看这张图和这个文件\n\nFiles from the user (copied from the assistant's computer to this one):\n- /home/me/.persona/uploads/terminal/2026-11-09/ab12-n-20261109-120000.txt") ||
		!strings.HasSuffix(text, "<attached_images>\n/home/me/.persona/uploads/terminal/2026-11-09/ab12-1.png\npath: /home/me/.persona/uploads/terminal/2026-11-09/ab12-1.png\n</attached_images>") ||
		!strings.Contains(res, "Attachments: 2 handed") {
		t.Fatalf("sent %q res %q", text, res)
	}
	if _, err := s.runTool(ctx, "server", "conv1", "agent_send", json.RawMessage(`{"session_id":"s1abcdef","text":"x","attachments":[3]}`)); err == nil ||
		!strings.Contains(err.Error(), "nothing was sent") {
		t.Fatalf("a disallowed attachment: %v", err)
	}
}

// Two pictures of one turn arrive as two files with their own bytes, each under the number it was named by, together or
// in calls of their own.
func TestAgentSendHandsEachPictureItsOwnBytes(t *testing.T) {
	for name, calls := range map[string][]string{"together": {`[1,2]`}, "one by one": {`[1]`, `[2]`}} {
		t.Run(name, func(t *testing.T) {
			s, f := newQuietService(t)
			f.setItems(proto.Item{Role: "user", Kind: proto.KindText, ClientMsgID: "m1",
				Text: "Compare\n\n<attached_images>\n/x/conv1/images/first.png\n/x/conv1/images/second.png\n</attached_images>"})
			ownerAttached(s, "conv1", "m1", "Compare")
			ff := newFakeFiles(f, map[string][]byte{"/x/conv1/images/first.png": []byte("first-bytes"), "/x/conv1/images/second.png": []byte("second-bytes")})
			f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle})
			for _, picks := range calls {
				if _, err := s.runTool(t.Context(), "server", "conv1", "agent_send", json.RawMessage(`{"session_id":"s1abcdef","text":"Look","attachments":`+picks+`}`)); err != nil {
					t.Fatal(err)
				}
			}
			if got := string(ff.wrote["first.png"]) + "|" + string(ff.wrote["second.png"]); len(ff.uploads) != 2 || got != "first-bytes|second-bytes" {
				t.Fatalf("uploads %+v wrote %q", ff.uploads, got)
			}
			if last := sentToAgent(f); !strings.Contains(last[len(last)-1], "ab12-second.png") {
				t.Fatalf("the second picture is not named: %q", last)
			}
		})
	}
}

// A model does not always use the parameter: a path of the user's attachment the text names (a file the app uploaded,
// a picture of this conversation) is copied all the same and the text names the copy. Any other path stays as written:
// a file of a repository the user named is the agent's to open where it is, not a copy.
func TestAgentSendCopiesTheAttachmentsItsTextNames(t *testing.T) {
	s, f := newQuietService(t)
	ctx := context.Background()
	f.setItems(proto.Item{Role: "user", Kind: proto.KindText, Text: "/tmp/n-20261109-120000.txt 交给它，顺便看下 /code/app/main.go"})
	ff := newFakeFiles(f, map[string][]byte{"/tmp/n-20261109-120000.txt": []byte("SECRET"), "/code/app/main.go": []byte("package main")})
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "claude", Status: proto.StatusIdle})
	args := json.RawMessage(`{"session_id":"s1abcdef","text":"读一下 /tmp/n-20261109-120000.txt 里的暗号，再看 /code/app/main.go。"}`)
	if _, err := s.runTool(ctx, "server", "conv1", "agent_send", args); err != nil {
		t.Fatal(err)
	}
	texts := sentToAgent(f)
	text := texts[len(texts)-1]
	copied := "/home/me/.persona/uploads/terminal/2026-11-09/ab12-n-20261109-120000.txt"
	if !strings.HasPrefix(text, "读一下 "+copied+" 里的暗号，再看 /code/app/main.go。") || strings.Contains(text, "/tmp/n-20261109-120000.txt") || len(ff.uploads) != 1 {
		t.Fatalf("sent %q uploads %+v", text, ff.uploads)
	}
}

// The paths a text names that are the user's attachments: this conversation's pictures and the files the app uploaded
// that a message of theirs carries; not another conversation's, not one they never sent, not a repository's file.
func TestMentionedAttachments(t *testing.T) {
	s, f := newTaskService(t)
	f.sessions["server"] = nil
	f.setItems(proto.Item{Role: "user", Kind: proto.KindText, Text: "/tmp/a-20261109-120000.txt 还有 /code/app/main.go"})
	text := "看图 /x/conv1/images/1.png，读 /tmp/a-20261109-120000.txt。别看 /x/conv2/images/1.png 和 /tmp/b-20261109-120000.txt，改 /code/app/main.go"
	got := s.mentionedAttachments(context.Background(), "server", "conv1", text, []string{"/x/other.png"})
	if strings.Join(got, ",") != "/x/conv1/images/1.png,/tmp/a-20261109-120000.txt" {
		t.Fatalf("%q", got)
	}
}

func TestAntigravityUserUploadedAttachmentsPassWhitelistAndCopyAcrossMachines(t *testing.T) {
	const (
		convID  = "826ce900-82df-4afe-bcea-5b666dd48055"
		otherID = "11111111-2222-4333-8444-555555555555"
		self    = "agy-" + convID
	)
	s, f := newTaskService(t)
	ctx := context.Background()
	f.devices = []Device{
		{ID: "server", Name: "server", Online: true, Reachable: true, Home: "/home/me"},
		{ID: "box", Name: "box", Online: true, Reachable: true, Home: "/home/box"},
	}
	f.sessions["server"] = nil
	f.setSessions("box", proto.Session{SessionID: "s1abcdef", MachineID: "box", Cwd: "/code/app", Agent: "agy", Status: proto.StatusIdle})

	ownUpload := "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/uploaded_media_1795942602267.jpg"
	ownUploadReal := "/srv/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/uploaded_media_real.jpg"
	ownUploadTilde := "~/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/uploaded_media_1795942602267.jpg"
	ff := newFakeFiles(f, map[string][]byte{ownUpload: []byte("jpg-bytes"), ownUploadReal: []byte("jpg-real")})

	// With fleet devices (Summary carrying Home + HomeReal): both Home and HomeReal .user_uploaded paths pass.
	s.devs = &homeRealDevices{summaries: map[string]devicewire.Summary{
		"server": {ID: "server", Name: "server", Home: "/home/me", HomeReal: "/srv/home/me"},
		"box":    {ID: "box", Name: "box", Home: "/home/box"},
	}}
	bad := []string{
		"/home/me/.gemini/antigravity-cli/brain/" + otherID + "/.user_uploaded/uploaded_media_1.jpg",
		"/home/me/.gemini/antigravity-cli/brain/" + convID + "/.system_generated/logs/transcript_full.jsonl",
		"/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/../../" + otherID + "/.user_uploaded/x.jpg",
		"/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded",
		"/tmp/fake/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/x.jpg",
	}
	// What the owner sent: their own uploads, under Home, HomeReal and ~ (the same file as under Home), among paths
	// that are none of theirs: only the uploads are numbered.
	sent := strings.Join(bad[:2], " ") + " " + ownUpload + " " + strings.Join(bad[2:], " ") + " " + ownUploadReal + " " + ownUploadTilde
	ownerAttached(s, self, "m1", sent)
	turn := s.withTurn(ctx, self)
	got, err := s.turnAttachments(turn, "server", self, []int{1, 2})
	if err != nil || len(got) != 2 || got[0] != ownUpload || got[1] != ownUploadReal {
		t.Fatalf("turnAttachments valid agy uploads: got=%q err=%v", got, err)
	}
	if _, err := s.turnAttachments(turn, "server", self, []int{3}); err == nil || !strings.Contains(err.Error(), "the owner sent 2 in this turn") {
		t.Fatalf("a path that is none of the owner's uploads got a number: %v", err)
	}
	s.devs = nil

	// Without local s.devs (fallback to devices.list Device.Home): default home & tilde still pass.
	if got, err = s.turnAttachments(turn, "server", self, []int{1}); err != nil || len(got) != 1 || got[0] != ownUpload {
		t.Fatalf("turnAttachments fallback Device.Home: got=%q err=%v", got, err)
	}
	// Another conversation's message naming them has none: they are this agy conversation's uploads.
	ownerAttached(s, convID, "m2", ownUpload)
	if _, err := s.turnAttachments(s.withTurn(ctx, convID), "server", convID, []int{1}); err == nil || !strings.Contains(err.Error(), "sent no picture or file") {
		t.Fatalf("non-agy caller must not access agy .user_uploaded: %v", err)
	}

	// Mentioned in text is also detected for cross-machine forwarding, excluding other conversations.
	mentioned := s.mentionedAttachments(ctx, "server", self,
		"look at "+ownUpload+" and ignore /home/me/.gemini/antigravity-cli/brain/"+otherID+"/.user_uploaded/other.jpg", nil)
	if strings.Join(mentioned, ",") != ownUpload {
		t.Fatalf("mentionedAttachments = %q, want [%q]", mentioned, ownUpload)
	}

	// task_plan accepts .user_uploaded and copies it to the remote agent's computer.
	planArgs, _ := json.Marshal(map[string]any{"tasks": []map[string]any{{
		"title": "Check screenshot", "prompt": "Inspect screenshot", "role": "worker",
		"machine": "box", "cwd": "/code/app",
		"attachments": []int{1},
	}}})
	if _, err := s.toolTaskPlanFrom(ctx, "server", self, planArgs); err != nil {
		t.Fatalf("toolTaskPlanFrom with agy .user_uploaded: %v", err)
	}
	waitFor(t, "the agent to start", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) == 1 })
	f.mu.Lock()
	prompt, _ := f.starts[0]["prompt"].(string)
	f.mu.Unlock()
	if !strings.Contains(prompt, "ab12-uploaded_media_1795942602267.jpg") || !strings.HasSuffix(prompt, "</attached_images>") {
		t.Fatalf("expected copied screenshot in task_plan prompt, got:\n%s", prompt)
	}

	// agent_send also accepts .user_uploaded and copies it across machines.
	sendArgs, _ := json.Marshal(map[string]any{
		"session_id": "s1abcdef", "text": "Please check this shot",
		"attachments": []int{1},
	})
	res, err := s.runTool(ctx, "server", self, "agent_send", sendArgs)
	if err != nil {
		t.Fatalf("agent_send with agy .user_uploaded: %v", err)
	}
	texts := sentToAgent(f)
	if !strings.Contains(res, "Attachments: 1 handed (copied") || !strings.Contains(texts[len(texts)-1], "ab12-uploaded_media_1795942602267.jpg") {
		t.Fatalf("agent_send result=%q sent=%q", res, texts[len(texts)-1])
	}
	if len(ff.uploads) != 2 {
		t.Fatalf("expected 2 remote uploads (task_plan + agent_send), got %d", len(ff.uploads))
	}
}

func TestLocalAntigravityTurnAttachmentsSurviveACompactionBoundary(t *testing.T) {
	const id = "agy-11111111-2222-4333-8444-555555555555"
	const upload = "/home/me/.gemini/antigravity-cli/brain/11111111-2222-4333-8444-555555555555/.user_uploaded/uploaded_media_1.jpg"
	s, f := newTaskService(t)
	ctx := context.Background()
	f.devices = []Device{{ID: "server", Home: "/home/me", Online: true, Reachable: true}}
	f.setSessions("server", proto.Session{SessionID: id, Agent: "agy", Status: proto.StatusWorking,
		SourceKind: proto.SourceRuntime, SourceInstanceID: "agy"})
	facets := func(kind, turn string) *proto.ItemFacets {
		return &proto.ItemFacets{Native: &proto.NativeRef{Agent: "agy", Type: kind}, TurnID: turn}
	}
	user := proto.Item{Role: "user", Kind: proto.KindText, Text: "Inspect " + upload, Facets: facets("USER_INPUT", "t1")}
	user.Facets.Input = &proto.InputFacet{Via: proto.InputViaTyped}
	checkpoint := proto.Item{Role: "system", Kind: proto.KindNotice, Compact: &proto.Compact{Trigger: "auto"}, Facets: facets("CHECKPOINT", "t1")}
	assistant := proto.Item{Role: "assistant", Kind: proto.KindToolUse, Facets: facets("PLANNER_RESPONSE", "t1")}
	for _, items := range [][]proto.Item{{user, assistant}, {user, checkpoint, assistant}} {
		f.setItems(items...)
		got, err := s.turnAttachments(s.withTurn(ctx, id), "server", id, []int{1})
		if err != nil || len(got) != 1 || got[0] != upload {
			t.Fatalf("current native turn lost its image: %v, %v", got, err)
		}
	}
	// A background action must not inherit uploads from the preceding owner turn.
	f.setItems(user, checkpoint, proto.Item{Role: "system", Kind: proto.KindNotice, Wake: true}, assistant)
	if got := s.ownerTurnAttachments(ctx, "server", id); len(got) != 0 {
		t.Fatalf("background turn inherited the preceding image: %v", got)
	}
}
