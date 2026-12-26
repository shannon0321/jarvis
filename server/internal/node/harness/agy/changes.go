package agy

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/shannon0321/jarvis/server/internal/dirwatch"
)

// A list rebuild reads every agy conversation's projection each second, and a read that goes to the disk opens the
// data root, its brain and the conversation's directories and stats four files: about a third of a node's time with
// 250 rows on a Mac whose endpoint protection inspects each open. A read that nothing changed for answers sooner:
//   - while the conversation's directories are watched (WatchChanges) and saw no change since the last read, with
//     that read's generation and no system call;
//   - otherwise when its files' lstat (four of them, no directory opened) match the generation's.

// watchMark counts the changes a watch saw against the changes the last read that went to the disk began after.
type watchMark struct {
	changes atomic.Uint64
	read    atomic.Uint64
}

// WatchChanges watches the containing directories so replacement exports are visible even when the writer changes the
// file's inode. While it watches, reads of ref with no change since the last one reuse its generation (read).
func (r *Reader) WatchChanges(ctx context.Context, ref Ref, notify func(), active *atomic.Bool) {
	if !ref.Valid() {
		return
	}
	watcher, err := dirwatch.New()
	if err != nil {
		return
	}
	base := filepath.Join(ref.Root, "brain", ref.Conversation)
	logs := filepath.Join(base, filepath.Dir(TranscriptPath))
	// The parents report removal or replacement of the monitored export directory.
	for _, dir := range []string{base, filepath.Dir(logs), logs} {
		if watcher.Add(dir) != nil {
			_ = watcher.Close()
			return
		}
	}
	mark := &watchMark{}
	mark.changes.Store(1) // nothing read under this watch yet
	r.watch(ref, mark)
	active.Store(true)
	go func() {
		defer active.Store(false)
		defer r.unwatch(ref, mark)
		defer watcher.Close()
		notify()
		for {
			select {
			case <-ctx.Done():
				return
			case <-watcher.Errors:
				return
			case event, ok := <-watcher.Events:
				if !ok || event.Op&(dirwatch.Remove|dirwatch.Rename) != 0 &&
					(event.Name == base || event.Name == filepath.Dir(logs) || event.Name == logs) {
					return
				}
				switch filepath.Base(event.Name) {
				case filepath.Base(TranscriptPath), filepath.Base(compactTranscriptPath), overlayPath, inputPath:
					mark.changes.Add(1) // before notify: the read it starts goes to the disk
					notify()
				}
			}
		}
	}()
}

func (r *Reader) watch(ref Ref, mark *watchMark) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.watched[ref] = mark
}

func (r *Reader) unwatch(ref Ref, mark *watchMark) {
	r.mu.Lock()
	if r.watched[ref] == mark {
		delete(r.watched, ref)
		if e := r.cache[ref]; e != nil {
			e.Value = e.Value.(*generation).withoutBodies()
		}
	}
	r.mu.Unlock()
}

// unchanged reports that g, the last generation read of its conversation, still answers for it: its watch saw no
// change since the read that began after seen changes (mark nil: none watches it), or its four files' lstat are as g
// read them. A generation that follows a fork reads another conversation's files and is always read again.
func (g *generation) unchanged(mark *watchMark, seen uint64) bool {
	if g == nil || g.fork != nil || g.overlay.Fork != nil || g.full.file == nil && g.compact.file == nil {
		return false
	}
	if mark != nil {
		switch read := mark.read.Load(); read {
		case 0:
			return false // A newly watched generation still needs its bodies.
		case seen:
			return true
		}
	}
	brain := filepath.Join(g.ref.Root, "brain", g.ref.Conversation)
	same := func(path string, was os.FileInfo) bool {
		info, err := os.Lstat(filepath.Join(brain, filepath.FromSlash(path)))
		if err != nil || !info.Mode().IsRegular() {
			info = nil
		}
		return sameFile(info, was)
	}
	return same(TranscriptPath, g.full.file) && same(compactTranscriptPath, g.compact.file) &&
		same(overlayPath, g.overlayFile) && same(inputPath, g.inputFile)
}
