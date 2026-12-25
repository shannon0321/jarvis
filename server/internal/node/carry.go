package node

import (
	"crypto/sha256"
	"os"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// A resident node (attach.go) makes a new Node for every hub connection, and each release of the manager is one. What
// the last Node had read of the transcripts went with it: the new one read the end of every listed one and every
// Antigravity conversation again, about 40 s of CPU on a busy computer, and its first list waited for all of it, 17 s
// at the median and up to the caller's 30 s. So what was read goes from one connection's Node to the next:
//
//   - the quick metas (session_meta.go), each good while its file has the size and time it was read at, as within a
//     connection, and the directories of transcripts deleted since;
//   - the reader of Antigravity's conversations, which compares their files itself at each read;
//   - the background-task scans (bgscan.go). A scan goes on from its offset, so each is checked on its first use on the
//     new connection: only when the path is still the file it read (os.SameFile: device and inode on Unix) and that
//     file still starts with the bytes it read (bgHeadLen of them at most, hashed) does it go on. Anything else starts
//     it over from the beginning, as on a node's first connection.

// carry holds what a resident node has read of the transcripts, between two connections' Nodes.
type carry struct {
	agy agyContent // one reader for all of them

	mu       sync.Mutex
	scans    map[string]*bgScan
	metas    map[string]quickMeta
	goneDirs map[string]time.Time
}

// adoptRead gives n what the last connection's Node handed over: only the reader on the first connection, and when that
// Node had not ended yet (Attach waits for it 10 s at most). Called before Serve, while nothing else runs on n.
func (n *Node) adoptRead(c *carry) {
	n.agyOnce.Do(func() { n.agy = c.agy })
	c.mu.Lock()
	scans, metas, gone := c.scans, c.metas, c.goneDirs
	c.scans, c.metas, c.goneDirs = nil, nil, nil
	c.mu.Unlock()
	if scans == nil {
		return
	}
	for _, sc := range scans { // each one's lock without n.mu: n.mu is never held while taking a bgScan's lock
		sc.mu.Lock()
		sc.seen.carried = true
		sc.mu.Unlock()
	}
	n.mu.Lock()
	n.bgScans, n.metas, n.goneDirs = scans, metas, gone
	n.mu.Unlock()
}

// handOverRead leaves what n has read for the next connection's Node, once n's Serve has returned. Something of n still
// running reads into maps of its own from then on, so a scan is never in two Nodes' maps.
func (n *Node) handOverRead(c *carry) {
	n.mu.Lock()
	scans, metas, gone := n.bgScans, n.metas, n.goneDirs
	n.bgScans, n.metas, n.goneDirs = map[string]*bgScan{}, map[string]quickMeta{}, nil
	n.mu.Unlock()
	c.mu.Lock()
	c.scans, c.metas, c.goneDirs = scans, metas, gone // of a Node that ends later than the next one began: for the one after that
	c.mu.Unlock()
}

// bgHeadLen: how many of a transcript's first bytes a scan hashes to know the file again on the next connection.
const bgHeadLen = 4 << 10

// bgSeen is the file a scan read, to tell on a later connection whether the path still holds it.
type bgSeen struct {
	carried bool        // handed over from the last connection's Node and not checked since
	file    os.FileInfo // the file read, from its open handle (os.SameFile)
	headLen int64       // min(offset, bgHeadLen): how many of its first bytes head is of
	head    [sha256.Size]byte
}

// note records f (st its Stat) as the file a scan has read up to off. It reads the file's head only when that is not
// the same file, or the scan's offset is still within the head; a scan that goes on adds nothing to read.
func (s *bgSeen) note(f *os.File, st os.FileInfo, off int64) {
	n := min(off, bgHeadLen)
	if s.file != nil && os.SameFile(s.file, st) && s.headLen == n {
		return
	}
	head, ok := headSum(f, n)
	if !ok {
		s.file, s.headLen = nil, 0 // not known again: the next connection starts the scan over
		return
	}
	s.file, s.headLen, s.head = st, n, head
}

// checkCarried is a carried scan's first use on the new connection (caller holds sc.mu): it keeps its offset and meta
// only when f, the path opened now (st its Stat), is the file it read, not shorter than what it read, and starts with
// the same bytes. f nil: the path could not be read. A scan whose big first read still runs is checked once it is done.
func (sc *bgScan) checkCarried(f *os.File, st os.FileInfo) {
	if !sc.seen.carried || sc.pending {
		return
	}
	sc.seen.carried = false
	if f != nil && sc.seen.file != nil && os.SameFile(sc.seen.file, st) && st.Size() >= sc.off {
		if head, ok := headSum(f, sc.seen.headLen); ok && head == sc.seen.head {
			return
		}
	}
	sc.off, sc.meta, sc.seen = 0, transcript.Meta{}, bgSeen{}
}

// headSum hashes the first n bytes of f (at most bgHeadLen); false when f has fewer.
func headSum(f *os.File, n int64) ([sha256.Size]byte, bool) {
	var buf [bgHeadLen]byte
	if n > bgHeadLen {
		n = bgHeadLen
	}
	if got, _ := f.ReadAt(buf[:n], 0); int64(got) != n {
		return [sha256.Size]byte{}, false
	}
	return sha256.Sum256(buf[:n]), true
}
