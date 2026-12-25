package desktop

import (
	"os"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type rolloutTurn struct {
	size   int64
	status string
	offset int64
	mtime  time.Time
}

// RolloutTurn follows complete lines and returns the fingerprint used for start receipts.
func (d *Catalog) RolloutTurn(path string) (string, int64) {
	previous, cached := d.rolloutTurns.Load(path)
	old, _ := previous.(rolloutTurn)
	size := int64(-1)
	if cached {
		size = old.size
	}
	st, err := os.Stat(path)
	if err != nil {
		return proto.StatusUnknown, size
	}
	status := proto.StatusDone
	var off int64
	if cached {
		if old.size == st.Size() && old.mtime.Equal(st.ModTime()) {
			return old.status, old.size
		}
		if st.Size() > old.size {
			status, off = old.status, old.offset
		}
	}
	status, off, err = codex.ReadTurnStatus(path, status, off, st.Size())
	if err != nil {
		return proto.StatusUnknown, size
	}
	d.rolloutTurns.Store(path, rolloutTurn{size: st.Size(), status: status, offset: off, mtime: st.ModTime()})
	return status, st.Size()
}
