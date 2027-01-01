// Package segmentjournal fences a physical operation across Node processes.
// The Manager stores the returned grant before it can send the operation.
package segmentjournal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

type Operation struct {
	Session  string `json:"session_id"`
	Client   string `json:"client_msg_id"`
	Start    string `json:"operation_id"`
	Dispatch string `json:"dispatch_id"`
	Reserve  bool   `json:"reserve_dispatch"`
}

// Bind each unguessable grant to the exact operation. No caller-supplied
// name is interpreted as a path.
func (op Operation) path(dir string) string {
	key, _ := json.Marshal([4]string{op.Start, op.Session, op.Client, op.Dispatch})
	hash := sha256.Sum256(key)
	return filepath.Join(dir, "segment-dispatch", hex.EncodeToString(hash[:]))
}

// Grant is side effect free with respect to the runtime. An orphan grant
// cannot be used unless the Manager durably won dispatch for it.
func (op Operation) Grant(dir string) (assistantwire.SegmentReceipt, error) {
	if dir == "" || op.Start == "" && (op.Session == "" || op.Client == "") {
		return assistantwire.SegmentReceipt{}, errors.New("missing segment operation identity")
	}
	op.Dispatch = rand.Text()
	path := op.path(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return assistantwire.SegmentReceipt{}, err
	}
	f, err := os.OpenFile(path+".reserved", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return assistantwire.SegmentReceipt{}, err
	}
	return assistantwire.SegmentReceipt{DispatchID: op.Dispatch}, f.Close()
}

// Begin and Reconcile compete for the same file. Even a delayed request
// cannot enter the runtime after a proven undispatched receipt.
func (op Operation) Begin(dir string) (bool, error) {
	path := op.path(dir)
	err := os.Rename(path+".reserved", path+".admitted")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// RequireNative records which attempts can only be settled by the adapter,
// including when the process disappears before replying.
func (op Operation) RequireNative(dir string) error {
	if op.NativeRequired(dir) {
		return nil
	}
	return managerconf.WriteFileAtomic(op.path(dir)+".native", []byte("pending"), 0600)
}

func (op Operation) NativeRequired(dir string) bool {
	_, err := os.Stat(op.path(dir) + ".native")
	return err == nil
}

func (op Operation) Reconcile(dir string) (assistantwire.SegmentReceipt, error) {
	path := op.path(dir)
	var receipt assistantwire.SegmentReceipt
	err := os.Rename(path+".reserved", path+".cancelled")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return receipt, err
	}
	if _, err := os.Stat(path + ".cancelled"); err == nil {
		return assistantwire.SegmentReceipt{Undispatched: true}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return receipt, err
	}
	if result, err := os.ReadFile(path + ".native"); err == nil {
		receipt.SessionID, receipt.DispatchID = op.Session, op.Dispatch
		switch string(result) {
		case "applied":
			receipt.Accepted, receipt.Applied = true, true
			return receipt, nil
		case "cancelled":
			return assistantwire.SegmentReceipt{Cancelled: true}, nil
		case "pending":
			// The RPC result can prove admission or refusal, never application.
		default:
			return receipt, errors.New("invalid native segment receipt")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return receipt, err
	}
	raw, err := os.ReadFile(path + ".result")
	if errors.Is(err, os.ErrNotExist) {
		return receipt, nil
	}
	if err != nil {
		return receipt, err
	}
	err = json.Unmarshal(raw, &receipt)
	if receipt.DispatchID != "" {
		receipt.Applied = false
	}
	return receipt, err
}

func (op Operation) Finish(dir string, receipt assistantwire.SegmentReceipt) error {
	path := op.path(dir)
	f, err := os.OpenFile(path+".admitted", os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(receipt)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(path+".admitted", path+".result")
}

// Native persists final evidence independently of the RPC acknowledgement,
// which can arrive before or after the native event.
func (op Operation) Native(dir string, cancelled bool) error {
	result := "applied"
	if cancelled {
		result = "cancelled"
	}
	return managerconf.WriteFileAtomic(op.path(dir)+".native", []byte(result), 0600)
}
