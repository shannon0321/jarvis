package claude

import (
	"bytes"
	"os"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Entrypoints are read a tail's worth at a time, up to oneShotReach from either end. The first is looked for from the
// start: a program's first line is its prompt, often longer than a tail (up to 19 KB on one Mac). The last from the end:
// Claude Code writes one on every message line, but after a run's last message it may write more than a tail of lines
// that carry none (api-request-blob, up to 10 KB a line; last-prompt, mode…; 14 KB on one Mac, #4551). Lines without an
// entrypoint are Claude Code's own records: someone going on with the session writes one ("cli") on their first message.
const (
	oneShotTail  = 8 << 10
	oneShotReach = 64 << 10
)

type entrypointMark struct {
	size        int64
	mtime       time.Time
	first, last string
}

// Entrypoints caches first and last native entrypoints by file metadata.
type Entrypoints struct {
	mu     sync.Mutex
	byPath map[string]entrypointMark
}

func NewEntrypoints() *Entrypoints {
	return &Entrypoints{byPath: make(map[string]entrypointMark)}
}

// OneShot checks whether both ends of the transcript belong to a one-shot run.
func (e *Entrypoints) OneShot(path string, info os.FileInfo) bool {
	first, last := e.read(path, info)
	return transcript.ClaudeOneShot(first) && transcript.ClaudeOneShot(last)
}

// read finds the first and last entrypoints of transcript p ("" where none is within reach; the first is
// read only when the last is a one-shot run's); read again only when the file changed.
func (e *Entrypoints) read(p string, st os.FileInfo) (first, last string) {
	e.mu.Lock()
	m, ok := e.byPath[p]
	e.mu.Unlock()
	if ok && m.size == st.Size() && m.mtime.Equal(st.ModTime()) {
		return m.first, m.last
	}
	first, last = readEntrypoints(p, st.Size())
	e.mu.Lock()
	if len(e.byPath) > 20000 { // gone transcripts' marks: start over rather than keep them forever
		clear(e.byPath)
	}
	e.byPath[p] = entrypointMark{st.Size(), st.ModTime(), first, last}
	e.mu.Unlock()
	return first, last
}

func readEntrypoints(p string, size int64) (first, last string) {
	f, err := os.Open(p)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	read := func(off, n int64) []byte {
		buf := make([]byte, n)
		got, _ := f.ReadAt(buf, off)
		return buf[:got]
	}
	key := []byte(`"entrypoint":"`)
	value := func(buf []byte, i int) string {
		if i < 0 {
			return ""
		}
		rest := buf[i+len(key):]
		if j := bytes.IndexByte(rest, '"'); j >= 0 {
			return string(rest[:j])
		}
		return ""
	}
	var tail []byte
	i := -1
	for back := int64(0); i < 0 && back < min(size, oneShotReach); back += oneShotTail {
		off := max(size-back-oneShotTail, 0)
		tail = append(read(off, size-back-off), tail...) // a key cut at the chunk's start is whole once the next is read
		i = bytes.LastIndex(tail, key)
	}
	last = value(tail, i)
	if !transcript.ClaudeOneShot(last) {
		return "", last // only a one-shot run's start matters
	}
	var head []byte
	for off := int64(0); off < min(size, oneShotReach); off += oneShotTail {
		head = append(head, read(off, min(oneShotTail, size-off))...)
		if i := bytes.Index(head, key); i >= 0 && bytes.IndexByte(head[i+len(key):], '"') >= 0 {
			return value(head, i), last
		}
	}
	return "", last
}
