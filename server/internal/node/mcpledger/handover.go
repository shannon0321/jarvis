package mcpledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

// Intent keeps the original operation, never a launcher ticket or a grant.
// A caller must authenticate again when it resumes the same request.
type Intent struct {
	Attempt string `json:"attempt"`
	Trace   string `json:"trace_id"`
	Session string `json:"session_id"`
	Name    string `json:"name"`
	Args    []byte `json:"args"`
}

func (i Intent) Identified() bool {
	return Valid(i.Attempt) && i.Session != "" && i.Trace != "" && i.Name != ""
}

type Receipt struct {
	Attempt string `json:"attempt"`
	Trace   string `json:"trace_id"`
	Session string `json:"session_id"`
	State   string `json:"state"`
}

const (
	Held      = "held"
	Completed = "completed"
	Failed    = "failed"
	Uncertain = "uncertain"
	notSent   = "not_sent" // transition only, never persisted as a result
)

var ErrReused = errors.New("different tool request for a retained attempt")

type savedTool struct {
	Intent
	State string `json:"state"`
}

type retained struct {
	Epoch      uint64               `json:"epoch"`
	Generation string               `json:"resident_generation"`
	Settled    bool                 `json:"settled,omitempty"`
	Calls      map[string]savedTool `json:"calls"`
}

// Handover serializes only the local journal. Its lock is independent of
// admission and is never held while waiting for a peer or a client.
type Handover struct {
	mu     sync.Mutex
	path   string
	box    *secretkey.Box
	record retained
}

func OpenHandover(dir string, epoch uint64, generation string) (*Handover, error) {
	h := &Handover{path: filepath.Join(dir, "manager-tools.sealed"), box: secretkey.New(filepath.Join(dir, "manager-tools.key"))}
	data, err := os.ReadFile(h.path)
	if err == nil {
		plain, err := h.box.Open(string(data))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(plain), &h.record); err != nil {
			return nil, err
		}
		if h.record.Epoch == epoch && h.record.Generation == generation && h.record.Calls != nil {
			return h, nil
		}
		for _, call := range h.record.Calls {
			if call.State == Uncertain || call.State == Held && !h.record.Settled {
				return nil, errors.New("previous tool handover is unresolved")
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	h.record = retained{Epoch: epoch, Generation: generation, Calls: make(map[string]savedTool)}
	return h, nil
}

// Record returns the retained state. An empty state is a read. A repeat
// cannot reset a result or erase an ambiguous prior dispatch.
func (h *Handover) Record(in Intent, state string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	was, ok := h.record.Calls[in.Attempt]
	if ok {
		if was.Name != in.Name || was.Session != in.Session || was.Trace != in.Trace || !bytes.Equal(was.Args, in.Args) {
			return "", ErrReused
		}
		if was.State == Completed || was.State == Failed || was.State == state || state == Held {
			return was.State, nil
		}
	}
	if state == "" {
		return was.State, nil
	}
	if state == notSent {
		state = Held
	}
	if !in.Identified() {
		return "", ErrReused
	}
	h.record.Calls[in.Attempt] = savedTool{Intent: in, State: state}
	if err := h.save(); err != nil {
		if ok {
			h.record.Calls[in.Attempt] = was
		} else {
			delete(h.record.Calls, in.Attempt)
		}
		return "", err
	}
	return state, nil
}

func (h *Handover) Receipts() []Receipt {
	h.mu.Lock()
	defer h.mu.Unlock()
	list := make([]Receipt, 0, len(h.record.Calls))
	for _, row := range h.record.Calls {
		list = append(list, Receipt{row.Attempt, row.Trace, row.Session, row.State})
	}
	slices.SortFunc(list, func(a, b Receipt) int { return strings.Compare(a.Attempt, b.Attempt) })
	return list
}

// SettleAbandoned marks a withdrawal journal settled on disk when zero
// uncertain dispatches remain, allowing subsequent handovers to open cleanly.
func (h *Handover) SettleAbandoned() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, call := range h.record.Calls {
		if call.State == Uncertain {
			return errors.New("cannot settle handover with uncertain tool receipts")
		}
	}
	if h.record.Settled {
		return nil
	}
	h.record.Settled = true
	if err := h.save(); err != nil {
		h.record.Settled = false
		return err
	}
	return nil
}

func (h *Handover) save() error {
	raw, err := json.Marshal(h.record)
	if err != nil {
		return err
	}
	sealed, err := h.box.Seal(string(raw))
	if err != nil {
		return err
	}
	dir := filepath.Dir(h.path)
	f, err := os.CreateTemp(dir, ".manager-tools-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.WriteString(sealed); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), h.path); err != nil {
		return err
	}
	return secretkey.SyncDir(dir)
}
