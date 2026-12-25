package transcript

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
)

// A fixed set of private slots bounds disk usage. A collision, changed
// generation or damaged slot costs a scan. No transcript bodies are stored.
const maxSlot = 4 << 20

type offsetIndex struct {
	Fingerprint             [32]byte
	FirstHash               uint32
	End                     int64
	Codex                   bool
	Blocks                  []offsetBlock
	Notifications           []notification
	Bash, Ultra, Background []int
}

// Each block anchors 256 lines. Length deltas preserve exact line numbers
// for the branch, usage and task seeds without reading the prefix again.
type offsetBlock struct {
	At      int64
	Lengths []byte
}
type notification struct {
	Line int
	Key  string
}

func seedKey(id string) string {
	if id == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
}
func seedKeys(ids map[string]bool) map[string]bool {
	keys := make(map[string]bool, len(ids))
	for id := range ids {
		keys[seedKey(id)] = true
	}
	return keys
}

type windowSource interface {
	io.ReaderAt
	Name() string
	Stat() (os.FileInfo, error)
}

func fingerprint(fh windowSource, size int64) (sum [32]byte, ok bool) {
	st, err := fh.Stat()
	if err != nil || st.Size() != size || !st.Mode().IsRegular() {
		return sum, false
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "offsets-v1 %q %d %d %d", fh.Name(), inode(st), size, st.ModTime().UnixNano())
	buf := make([]byte, min(size, 4096))
	for _, off := range []int64{0, (size - int64(len(buf))) / 2, size - int64(len(buf))} {
		if _, err := fh.ReadAt(buf, off); err != nil {
			return sum, false
		}
		hash.Write(buf)
	}
	return [32]byte(hash.Sum(nil)), true
}

func (f *File) windowIndex(fh windowSource, size int64) (*window, uint32, int64, error) {
	var slot string
	var fingerprintBefore [32]byte
	if f.sources.IndexDir != nil {
		if dir, err := f.sources.IndexDir(); err == nil && dir != "" {
			if key, ok := fingerprint(fh, size); ok {
				fingerprintBefore = key
				slot = filepath.Join(dir, fmt.Sprintf("%02x.idx", sha256.Sum256([]byte(fh.Name()))[0]))
				if w, hash, end := readOffsets(slot, key, size); w != nil {
					return w, hash, end, nil
				}
			}
		}
	}
	starts, notif, bash, ultra, bg, first, end, err := scanLines(fh, size)
	if err != nil {
		return nil, 0, 0, err
	}
	w := &window{starts: starts, notif: notif, bash: bash, ultracode: ultra, background: bg, codex: isCodexLine(first)}
	hash := crc32.ChecksumIEEE(first)
	if slot != "" && len(starts) > 0 && len(starts) <= maxSlot {
		if key, ok := fingerprint(fh, size); ok && key == fingerprintBefore {
			writeOffsets(slot, key, w, hash, end)
		}
	}
	return w, hash, end, nil
}

func writeOffsets(slot string, key [32]byte, w *window, hash uint32, end int64) {
	idx := offsetIndex{Fingerprint: key, FirstHash: hash, End: end, Codex: w.codex, Bash: w.bash, Ultra: w.ultracode, Background: w.background}
	for _, s := range w.notif {
		idx.Notifications = append(idx.Notifications, notification{s.line, s.id})
	}
	for i, start := range w.starts {
		if i%256 == 0 {
			idx.Blocks = append(idx.Blocks, offsetBlock{At: start})
		}
		block := &idx.Blocks[len(idx.Blocks)-1]
		block.Lengths = binary.AppendUvarint(block.Lengths, uint64(w.lineStart(i+2, end)-start))
	}
	raw, err := json.Marshal(idx)
	if err != nil || len(raw)+32 > maxSlot {
		return
	}
	sum := sha256.Sum256(raw)
	tmp, err := os.CreateTemp(filepath.Dir(slot), ".offset-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(raw, sum[:]...))
	if closeErr := tmp.Close(); err == nil && closeErr == nil {
		_ = os.Rename(tmp.Name(), slot)
	}
}

func readOffsets(slot string, key [32]byte, size int64) (*window, uint32, int64) {
	fh, err := os.Open(slot)
	if err != nil {
		return nil, 0, 0
	}
	defer fh.Close()
	raw, err := io.ReadAll(io.LimitReader(fh, maxSlot+1))
	if err != nil || len(raw) <= 32 || len(raw) > maxSlot {
		return nil, 0, 0
	}
	body := raw[:len(raw)-32]
	sum := sha256.Sum256(body)
	var idx offsetIndex
	if !bytes.Equal(raw[len(body):], sum[:]) || json.Unmarshal(body, &idx) != nil || idx.Fingerprint != key || idx.End > size {
		return nil, 0, 0
	}
	w := &window{codex: idx.Codex, bash: idx.Bash, ultracode: idx.Ultra, background: idx.Background}
	var offset int64
	for _, b := range idx.Blocks {
		if b.At != offset {
			return nil, 0, 0
		}
		for len(b.Lengths) > 0 {
			length, n := binary.Uvarint(b.Lengths)
			if n <= 0 || length == 0 || length > uint64(size-offset) {
				return nil, 0, 0
			}
			w.starts = append(w.starts, offset)
			offset += int64(length)
			b.Lengths = b.Lengths[n:]
		}
	}
	if offset != idx.End || offset == 0 {
		return nil, 0, 0
	}
	for _, s := range idx.Notifications {
		w.notif = append(w.notif, notifSeed{s.Line, s.Key})
	}
	return w, idx.FirstHash, idx.End
}
