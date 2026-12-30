package agy

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/shannon0321/jarvis/server/internal/dirwatch"
)

// Opening every conversation's directories each second took about a third of a node's time with 250 rows on
// a Mac whose endpoint protection inspects each open. A quiet watch lets Read reuse a snapshot without a
// system call. Poll and Summary can verify the four files with lstat alone, without opening directories.

// watchMark counts the changes a watch saw against the changes the last read that went to the disk began after.
type watchMark struct {
	changes atomic.Uint64
	read    atomic.Uint64
}

// WatchChanges watches the containing directories so replacement exports are visible even when the writer changes the
// file's inode. Read reuses the last verified generation until the watch reports another change.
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
				case filepath.Base(TranscriptPath), filepath.Base(CompactTranscriptPath), overlayPath, inputPath:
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

// unchanged lets a snapshot trust a quiet watch. A poll checks the files even
// when the watch has yet to report a write. Forks also depend on another export.
func (g *generation) unchanged(mark *watchMark, seen uint64, kind readKind) bool {
	if g == nil || g.fork != nil || g.overlay.Fork != nil || g.full.file == nil && g.compact.file == nil {
		return false
	}
	if mark != nil {
		read := mark.read.Load()
		if read == 0 {
			return false // A newly watched generation still needs its bodies.
		}
		if kind == readSnapshot && read == seen {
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
	return same(TranscriptPath, g.full.file) && same(CompactTranscriptPath, g.compact.file) &&
		same(overlayPath, g.overlayFile) && same(inputPath, g.inputFile)
}
