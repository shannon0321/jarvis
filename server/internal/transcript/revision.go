package transcript

import (
	"bufio"
	"bytes"
	"hash/crc32"
	"io"
	"os"
	"time"
)

// fileRevision identifies the complete lines already ingested and the source they came from.
type fileRevision struct {
	path          string
	size, end     int64
	ino           uint64
	mtime         time.Time
	firstHash     uint32
	gen, lines    int
	indexed       *indexedHistory
	indexRevision string
}

func (f *File) revision() fileRevision {
	r := fileRevision{path: f.Path, size: f.offset, end: f.offset - int64(len(f.partial)),
		ino: f.ino, mtime: f.readMtime, firstHash: f.firstHash, gen: f.gen, lines: f.lines, indexed: f.indexed}
	if r.indexed != nil {
		r.indexRevision = r.indexed.revision
	}
	return r
}

func (f *File) indexedRevisionCheck() func() string {
	if f.indexed == nil || !f.indexed.read {
		return nil
	}
	return f.indexed.source.Revision
}

func (r fileRevision) extends(previous fileRevision) bool {
	return r.gen == previous.gen && r.ino == previous.ino && r.firstHash == previous.firstHash &&
		r.indexed == previous.indexed && r.size >= previous.size && r.end >= previous.end && r.lines >= previous.lines
}

func (r fileRevision) matches(st os.FileInfo, allowAppend bool) bool {
	return st.Mode().IsRegular() && inode(st) == r.ino &&
		(st.Size() == r.size && st.ModTime().Equal(r.mtime) || allowAppend && st.Size() > r.size)
}

func (r fileRevision) check(indexedRevision func() string) error {
	if r.indexed != nil {
		if indexedRevision != nil && indexedRevision() != r.indexRevision {
			return ErrSourceChanged
		}
		return nil
	}
	if r.lines == 0 && r.mtime.IsZero() {
		return nil // no refresh has ingested this file yet
	}
	fh, err := r.open()
	if err != nil {
		return err
	}
	return fh.Close()
}

func (r fileRevision) open() (*os.File, error) {
	st, err := statTranscript(r.path)
	if err != nil {
		return nil, err
	}
	if !r.matches(st, false) {
		return nil, ErrSourceChanged
	}
	fh, err := openSnapshotTranscript(r.path)
	if err != nil {
		return nil, err
	}
	st, err = statOpenedTranscript(fh)
	if err != nil || !r.matches(st, false) {
		_ = fh.Close()
		if err != nil {
			return nil, err
		}
		return nil, ErrSourceChanged
	}
	return fh, nil
}

// scan calls visit for complete nonempty lines, using a fixed endpoint even if a writer appends during the read.
func (r fileRevision) scan(from int64, seq int, allowAppend bool, visit func(int, []byte)) error {
	fh, err := r.open()
	if err != nil {
		return err
	}
	defer fh.Close()
	reader := bufio.NewReaderSize(io.NewSectionReader(fh, from, r.end-from), 1<<20)
	var large []byte
	for at := from; at < r.end; {
		chunk, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			large = append(large, chunk...)
			continue
		}
		if err == io.EOF {
			return ErrSourceChanged
		}
		if err != nil {
			return err
		}
		if len(large) != 0 {
			chunk = append(large, chunk...)
		}
		if seq == 1 && crc32.ChecksumIEEE(chunk[:len(chunk)-1]) != r.firstHash {
			return ErrSourceChanged
		}
		at += int64(len(chunk))
		if line := chunk[:len(chunk)-1]; len(bytes.TrimSpace(line)) != 0 {
			visit(seq, line)
		}
		large = large[:0]
		seq++
	}
	if seq != r.lines+1 {
		return ErrSourceChanged
	}
	st, err := statTranscript(r.path)
	if err != nil {
		return err
	}
	if !r.matches(st, allowAppend) {
		return ErrSourceChanged
	}
	return nil
}

func scanMeta(sources Sources) Meta {
	return Meta{Sidechain: sources.Sidechain, ClaudeReader: sources.Claude, facetAgent: sources.Agent}
}
