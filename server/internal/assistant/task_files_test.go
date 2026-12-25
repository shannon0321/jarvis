package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type taskFileFake struct {
	mu      sync.Mutex
	on      map[string][]byte
	uploads []map[string]any
	upload  func(dest string) (string, error)
}

func newTaskFileFake(f *fakeHub, on map[string][]byte) *taskFileFake {
	ff := &taskFileFake{on: on}
	f.answerNode("file.chunk", func(machine string, raw json.RawMessage) (any, error) {
		var req proto.FileChunkRequest
		_ = json.Unmarshal(raw, &req)
		data, ok := ff.on[req.Path]
		if machine != "box" || !ok {
			return nil, errors.New("no such file")
		}
		out := proto.FileChunk{Path: req.Path, Name: req.Path[strings.LastIndex(req.Path, "/")+1:], Size: int64(len(data)), Revision: "r1"}
		if req.Length > 0 {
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
		ff.uploads = append(ff.uploads, p)
		if ff.upload != nil {
			if _, err := ff.upload(p["dest"].(string)); err != nil {
				return nil, err
			}
		}
		return map[string]any{"upload_id": "u" + p["name"].(string), "dest": p["dest"]}, nil
	})
	f.answerNode("file.upload.chunk", func(string, json.RawMessage) (any, error) { return map[string]any{}, nil })
	f.answerNode("file.upload.end", func(string, json.RawMessage) (any, error) {
		return proto.UploadedFile{Path: "/home/me/uploads/files/2026-11-18/ab12-file"}, nil
	})
	return ff
}

func TestDeliverTaskFilesCopies(t *testing.T) {
	f := newFakeHub().withMachine()
	f.sessions["box"] = []proto.Session{{SessionID: "s1", MachineID: "box"}}
	ff := newTaskFileFake(f, map[string][]byte{"/home/me/manual.md": []byte("# manual\n"), "/home/me/plot.png": {0x89, 'P', 'N', 'G'}})
	f.answerNode("file.upload.end", func(machine string, raw json.RawMessage) (any, error) {
		var p struct {
			UploadID string `json:"upload_id"`
		}
		_ = json.Unmarshal(raw, &p)
		return proto.UploadedFile{Path: "/home/me/.persona/uploads/files/2026-11-18/ab12-" + strings.TrimPrefix(p.UploadID, "u")}, nil
	})
	s := newStorelessService(t, f)
	todo := Todo{ID: "todo_1", Title: "取回手册", Origin: "conv1", Agents: []TodoAgent{{MachineID: "box", SessionID: "s1"}}}
	putTodo(s, todo)

	files := s.deliverTaskFiles(context.Background(), todo, "box", "server", []string{"/home/me/manual.md", "/home/me/plot.png"})
	if len(files) != 2 {
		t.Fatalf("files: %+v", files)
	}
	for _, x := range files {
		if x.Local == "" || x.Error != "" || !strings.HasPrefix(x.Local, "/home/me/.persona/uploads/files/") {
			t.Fatalf("file: %+v", x)
		}
	}
	ff.mu.Lock()
	defer ff.mu.Unlock()
	if len(ff.uploads) != 2 {
		t.Fatalf("uploads: %+v", ff.uploads)
	}
	for _, u := range ff.uploads {
		if u["dest"] != proto.UploadDestFile || u["machine"] != "server" {
			t.Fatalf("upload: %+v", u)
		}
	}
	// A second report names the same files: nothing is copied again.
	if again := s.deliverTaskFiles(context.Background(), todo, "box", "server", []string{"/home/me/manual.md"}); len(again) != 2 {
		t.Fatalf("files after a second report: %+v", again)
	}
	if len(ff.uploads) != 2 {
		t.Fatalf("copied again: %+v", ff.uploads)
	}
}

func TestDeliverTaskFilesSameComputer(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newStorelessService(t, f)
	todo := Todo{ID: "todo_2", Title: "本机", Origin: "conv1"}
	files := s.deliverTaskFiles(context.Background(), todo, "server", "server", []string{"/tmp/a.md"})
	if len(files) != 1 || files[0].Local != "" || taskFilePrompts(files)[0].Path != "/tmp/a.md" || files[0].Error != "" {
		t.Fatalf("files: %+v", files)
	}
}

func TestDeliverTaskFilesFailure(t *testing.T) {
	f := newFakeHub().withMachine()
	f.sessions["box"] = []proto.Session{{SessionID: "s1", MachineID: "box"}}
	newTaskFileFake(f, map[string][]byte{})
	s := newStorelessService(t, f)
	todo := Todo{ID: "todo_3", Title: "取回", Origin: "conv1"}
	files := s.deliverTaskFiles(context.Background(), todo, "box", "server", []string{"/home/me/gone.md"})
	if len(files) != 1 || files[0].Error == "" || files[0].Path != "/home/me/gone.md" {
		t.Fatalf("files: %+v", files)
	}
	if got := taskFilePrompts(files)[0]; got.Error == "" || got.Path != "/home/me/gone.md" {
		t.Fatalf("prompt: %+v", got)
	}
}

func TestDeliverTaskFilesOldNode(t *testing.T) {
	f := newFakeHub().withMachine()
	f.sessions["box"] = []proto.Session{{SessionID: "s1", MachineID: "box"}}
	ff := newTaskFileFake(f, map[string][]byte{"/home/me/a.md": []byte("a")})
	ff.upload = func(dest string) (string, error) {
		if dest == proto.UploadDestFile {
			return "", errors.New("unknown upload destination \"file\"")
		}
		return "", nil
	}
	f.answerNode("file.upload.end", func(string, json.RawMessage) (any, error) {
		return proto.UploadedFile{Path: "/home/me/.persona/uploads/terminal/2026-11-18/ab12-a.md"}, nil
	})
	s := newStorelessService(t, f)
	todo := Todo{ID: "todo_4", Title: "旧 node", Origin: "conv1"}
	files := s.deliverTaskFiles(context.Background(), todo, "box", "server", []string{"/home/me/a.md"})
	if len(files) != 1 || files[0].Local == "" || files[0].Error != "" {
		t.Fatalf("files: %+v", files)
	}
	ff.mu.Lock()
	defer ff.mu.Unlock()
	if len(ff.uploads) != 2 || ff.uploads[0]["dest"] != proto.UploadDestFile || ff.uploads[1]["dest"] != proto.UploadDestTerminal {
		t.Fatalf("uploads: %+v", ff.uploads)
	}
}

// The task notice and a supervision message list each file as the Go code wrote it before the line moved into their
// templates (#10734): its copy, the original when there was nothing to copy, or why it did not come and where it stayed.
func TestTaskFileLinesInPrompts(t *testing.T) {
	long := strings.Repeat("x", 200)
	files := []taskFile{
		{Name: "manual.md", Path: "/home/me/manual.md", Local: "/x/uploads/files/2026-11-18/ab12-manual.md"},
		{Name: "a.md", Path: "/home/me/a.md"},
		{Name: "b.zip", Path: "/home/me/b.zip", Error: "over 100 MB"},
		{Name: "c.md", Path: "/home/me/c.md", Local: "/x/c.md", Error: "an earlier try"},
		{Name: "d.md", Path: "/home/me/d.md", Error: long},
	}
	// pairs: the notice's line, the supervision message's line.
	want := [][2]string{
		{"manual.md: /x/uploads/files/2026-11-18/ab12-manual.md", "manual.md: /x/uploads/files/2026-11-18/ab12-manual.md"},
		{"a.md: /home/me/a.md", "a.md: /home/me/a.md"},
		{"b.zip (not fetched: over 100 MB; on its computer at /home/me/b.zip)", "b.zip (not retrieved: over 100 MB; on the original computer at /home/me/b.zip)"},
		{"c.md: /x/c.md", "c.md: /x/c.md"},
		{"d.md (not fetched: " + clip(long, 160) + "; on its computer at /home/me/d.md)", "d.md (not retrieved: " + clip(long, 160) + "; on the original computer at /home/me/d.md)"},
	}
	notice := renderNotice(&quietNotice{todo: Todo{Title: "整理手册"}, state: "done", files: files}, false, "")
	supervise := prompts.RenderSupervise(prompts.Supervise{Entries: []prompts.SuperviseEntry{
		{ID: "todo_1", Title: "整理手册", Kind: "review", Files: taskFilePrompts(files)}}})
	for _, w := range want {
		if !strings.Contains(notice, "\n- "+w[0]+"\n") {
			t.Errorf("notice lacks %q:\n%s", w[0], notice)
		}
		if !strings.Contains(supervise, "\n   - "+w[1]+"\n") {
			t.Errorf("supervision message lacks %q:\n%s", w[1], supervise)
		}
	}
}
