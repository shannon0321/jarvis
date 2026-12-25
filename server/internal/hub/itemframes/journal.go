package itemframes

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	JournalEntries = 256
	journalBytes   = 16 << 20
)

type Entry struct {
	address  [2]string
	Sequence uint64
	body     []byte
}

func (e Entry) Page() (Page, error) {
	var page Page
	err := json.Unmarshal(e.body, &page)
	return page, err
}

// Journal retains immutable encoded page revisions. Its caller serializes mutations and copies entry headers
// before encoding or sending a replay.
type Journal struct {
	epoch  string
	latest uint64
	floor  uint64
	bytes  int
	items  []Entry
}

func (j *Journal) Start(epoch string) { j.epoch = epoch }

func (j *Journal) Latest() uint64 { return j.latest }

func (j *Journal) Token(seq uint64) string { return fmt.Sprintf("%s:%d", j.epoch, seq) }

func (j *Journal) Cursor(token string) (uint64, bool) {
	epoch, offset, ok := strings.Cut(token, ":")
	seq, err := strconv.ParseUint(offset, 10, 64)
	return seq, ok && err == nil && epoch == j.epoch && seq >= j.floor && seq <= j.latest
}

// Append takes ownership of body. An unretained update expires older resume cursors.
func (j *Journal) Append(address [2]string, body []byte) uint64 {
	j.latest++
	if len(body) == 0 || len(body) > journalBytes {
		j.items, j.bytes, j.floor = nil, 0, j.latest
		return j.latest
	}
	j.items = append(j.items, Entry{address: address, Sequence: j.latest, body: body})
	j.bytes += len(body)
	for len(j.items) > JournalEntries || j.bytes > journalBytes {
		first := &j.items[0]
		j.floor, j.bytes = first.Sequence, j.bytes-len(first.body)
		*first = Entry{}
		j.items = j.items[1:]
	}
	return j.latest
}

func (j *Journal) Replay(address [2]string, after uint64) ([]Entry, bool) {
	if after < j.floor {
		return nil, false
	}
	var out []Entry
	for _, entry := range j.items {
		if entry.Sequence > after && entry.address == address {
			out = append(out, entry)
		}
	}
	return out, true
}

func (j *Journal) Purge(address [2]string) {
	j.items = slices.DeleteFunc(j.items, func(e Entry) bool {
		if e.address != address {
			return false
		}
		j.bytes -= len(e.body)
		return true
	})
}
