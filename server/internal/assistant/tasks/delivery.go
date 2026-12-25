package tasks

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Delivery reads and transfers task output through the Manager's existing attachment transport.
type Delivery interface {
	SameMachine(string, string) bool
	Home(string) string
	ReadFile(context.Context, string, string) (string, []byte, error)
	UploadFile(context.Context, string, string, []byte, string) (string, error)
	ReadItem(context.Context, string, string, string) (proto.Item, error)
}

// Task files (#10511): when an Agent reports absolute paths of files it hands over (report_to_supervisor's files),
// the manager copies them from the Agent's computer to the computer of the conversation that hears of the task.
// The assistant then reads them with its own file tools and can give the user
// their paths, instead of the file's content being pasted into a reply that every hop clips: the task notice keeps
// 1500 characters of the reply, the receipt 600, triage 1500, and a paged message is cut at 24 KiB.
//
// A copy goes through the same node RPCs as attachments (attachments.go). file.chunk reads it on the Agent's computer, with the
// node's path guard refusing credentials and iCloud, and file.upload dest=file writes it on the conversation's
// computer, where it is kept (not swept).

// taskFilesMost is how many files one report hands over; taskFileMostBytes is one file, taskFilesMostBytes all of them.
const (
	taskFilesMost      = 5
	taskFileMostBytes  = proto.MaxFileUploadBytes
	taskFilesMostBytes = 100 << 20
)

// taskFilePath is p as a file path to copy, or "": absolute or ~/, without surrounding space.
func taskFilePath(p string) string {
	p = strings.TrimSpace(p)
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "/") {
		return p
	}
	return ""
}

// taskFilePaths keeps up to taskFilesMost distinct reported paths in their original order.
func taskFilePaths(reported []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range reported {
		if p = taskFilePath(p); p == "" || seen[p] || len(out) >= taskFilesMost {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// File is one file a task handed over: where the Agent had it, and where it is now on the conversation's computer
// (Local "" when there was nothing to copy: the same computer, or a copy that failed, with Error saying why).
type File struct {
	Name  string `json:"name"`
	Path  string `json:"path,omitempty"`
	Local string `json:"local,omitempty"`
	Size  int64  `json:"size,omitempty"`
	Error string `json:"error,omitempty"`
}

// local is where the conversation finds the file: its copy, else the original (the same computer, or one that could
// not come).
func (f File) local() string {
	if f.Local != "" {
		return f.Local
	}
	return f.Path
}

// prompt is f as a notice or a supervision message lists it (prompts/assistant/task_notice.md, supervise.md): where the
// conversation finds it, or why it did not come and where it stayed.
func (f File) prompt() prompts.TaskFile {
	if f.Local == "" && f.Error != "" {
		return prompts.TaskFile{Name: f.Name, Path: f.Path, Error: textfmt.Clip(f.Error, 160)}
	}
	return prompts.TaskFile{Name: f.Name, Path: f.local()}
}

// taskFileBook is what each task handed over, by todo id. The copies themselves live on the conversation's computer;
// this is only what a notice, a receipt or a supervision message says about them.
type taskFileBook struct {
	mu    sync.Mutex
	files map[string][]File
}

// TaskFiles is task id's files, oldest first.
func (d *Domain) TaskFiles(id string) []File {
	b := &d.files
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]File(nil), b.files[id]...)
}

// keepTaskFiles merges files into task id's list, replacing an entry with the same path: a copy replaces a failed
// entry, and a failure never replaces a copy.
func (d *Domain) keepTaskFiles(id string, files []File) []File {
	if id == "" || len(files) == 0 {
		return d.TaskFiles(id)
	}
	b := &d.files
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := b.files[id]
	for _, f := range files {
		replaced := false
		for i := range cur {
			if cur[i].Path != f.Path {
				continue
			}
			if f.Local != "" || cur[i].Local == "" {
				cur[i] = f
			}
			replaced = true
			break
		}
		if !replaced {
			cur = append(cur, f)
		}
	}
	b.files[id] = cur
	return append([]File(nil), cur...)
}

// FilePrompts is files as a notice or a supervision message lists them.
func FilePrompts(files []File) []prompts.TaskFile {
	out := make([]prompts.TaskFile, 0, len(files))
	for _, f := range files {
		out = append(out, f.prompt())
	}
	return out
}

// DeliverFiles copies the files a report hands over (reported: their paths) from the Agent's computer (from) to the
// conversation's (to), and answers everything the task handed over so far. It never fails: a file that cannot come
// keeps its path and says why, and the task goes on. A report that names no file keeps what the task already had.
func (d *Domain) DeliverFiles(ctx context.Context, todo string, from, to string, reported []string) []File {
	paths := taskFilePaths(reported)
	if len(paths) == 0 {
		return d.TaskFiles(todo)
	}
	return d.keepTaskFiles(todo, d.copyTaskFiles(ctx, todo, from, to, paths))
}

// copyTaskFiles copies paths (on from, the Agent's computer) to to (the conversation's), skipping the ones the task
// already handed over. Empty from or to, or one computer for both, copies nothing: those files are already where the
// conversation is.
func (d *Domain) copyTaskFiles(ctx context.Context, todo string, from, to string, paths []string) []File {
	prior := d.TaskFiles(todo)
	done := map[string]bool{}
	for _, f := range prior {
		if f.Error == "" { // a failed entry is tried again when a later turn names the file
			done[f.Path] = true
		}
	}
	same := from == "" || to == "" || d.delivery.SameMachine(from, to)
	home := d.delivery.Home(from)
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
	defer cancel()
	var out []File
	total := int64(0)
	for _, p := range paths {
		if done[p] || len(out) >= taskFilesMost {
			continue
		}
		f := File{Name: path.Base(p), Path: p}
		if same {
			out = append(out, f)
			continue
		}
		src := p
		if home != "" {
			src = proto.ExpandHome(p, home)
		}
		name, data, err := d.delivery.ReadFile(cctx, from, src)
		if err != nil {
			f.Error = err.Error()
			out = append(out, f)
			continue
		}
		if len(data) > taskFileMostBytes || total+int64(len(data)) > taskFilesMostBytes {
			f.Error = fmt.Sprintf("over %d MB", taskFilesMostBytes>>20)
			out = append(out, f)
			continue
		}
		total += int64(len(data))
		at, err := d.delivery.UploadFile(cctx, to, name, data, proto.UploadDestFile)
		if err != nil && oldNodeUpload(err) {
			// A node from before dest=file: a terminal paste is what it knows, and swept after 7 days.
			at, err = d.delivery.UploadFile(cctx, to, name, data, proto.UploadDestTerminal)
		}
		if err != nil {
			f.Error = err.Error()
			out = append(out, f)
			continue
		}
		f.Name, f.Local, f.Size = name, at, int64(len(data))
		out = append(out, f)
		d.logf("task %s: file %s copied from %s to %s", todo, src, from, at)
	}
	return out
}

// oldNodeUpload: a node that does not know the upload destination (it was built before dest=file).
func oldNodeUpload(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "unknown upload destination")
}

// Answer is a turn's last assistant text whole: the page's text, or the item again when the node cut it
// (FullSize set) and session.item can give the whole one. A second read that fails keeps what the page had.
func (d *Domain) Answer(ctx context.Context, machine, sid string, items []proto.Item, text string) string {
	var id string
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role == "assistant" && it.Kind == proto.KindText && strings.TrimSpace(it.Text) != "" {
			if it.FullSize > 0 {
				id = it.ID
			}
			break
		}
	}
	if id == "" || sid == "" {
		return text
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	full, err := d.delivery.ReadItem(cctx, machine, sid, id)
	if err != nil ||
		full.FullSize > 0 || strings.TrimSpace(full.Text) == "" {
		return text
	}
	return strings.TrimSpace(full.Text)
}
