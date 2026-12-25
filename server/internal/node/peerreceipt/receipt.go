package peerreceipt

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const retention = 24 * time.Hour
const limit = 2048
const scanLimit = 8 << 20

// Store keeps only a hashed session/input key and the native message ID. A
// reservation survives a process restart and fences duplicate socket writes.
type Store struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
}

type reservation struct {
	Key       string    `json:"key"`
	MessageID string    `json:"msg_id"`
	At        time.Time `json:"at"`
}

func New(dir string, now func() time.Time) *Store {
	return &Store{path: filepath.Join(dir, "claude-peer-receipts.json"), now: now}
}

func key(session, input string) string {
	hash := sha256.Sum256([]byte(session + "\x00" + input))
	return hex.EncodeToString(hash[:])
}

func (s *Store) read() ([]reservation, error) {
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []reservation
	err = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&rows)
	return rows, err
}

func (s *Store) Lookup(session, input string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, _ := s.read()
	return s.lookup(rows, key(session, input), s.now())
}

func (s *Store) lookup(rows []reservation, k string, now time.Time) string {
	for _, row := range rows {
		if row.Key == k && now.Sub(row.At) < retention {
			return row.MessageID
		}
	}
	return ""
}

// Reserve returns the previous native ID on a duplicate. No write may be
// attempted until a new reservation has been committed to disk.
func (s *Store) Reserve(session, input, msg string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.read()
	if err != nil {
		return "", err
	}
	now, k := s.now().UTC(), key(session, input)
	if prev := s.lookup(rows, k, now); prev != "" {
		return prev, nil
	}
	rows = slices.DeleteFunc(rows, func(row reservation) bool { return now.Sub(row.At) >= retention })
	if len(rows) >= limit {
		return "", errors.New("peer receipt store is full")
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".peer-receipt-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(append(rows, reservation{Key: k, MessageID: msg, At: now}))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), s.path)
	}
	return "", err
}

// Observe only accepts a native row for this message or the exact relay ID
// embedded by Persona in an incoming user message. Free-form hold notices
// and matching message prefixes cannot establish delivery.
func Observe(path, msgID, inputID string, relayID func(string) string) proto.InputReceipt {
	f, err := os.Open(path)
	if err != nil {
		return proto.InputReceipt{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return proto.InputReceipt{}
	}
	offset := max(st.Size()-scanLimit, 0)
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return proto.InputReceipt{}
	}
	sc := bufio.NewReaderSize(f, 64<<10)
	if offset > 0 {
		for {
			_, err := sc.ReadSlice('\n')
			if !errors.Is(err, bufio.ErrBufferFull) {
				break
			}
		}
	}
	var result proto.InputReceipt
	for {
		line, err := sc.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			line, err = readLongLine(sc, line)
		}
		if next := fromLine(line, msgID, inputID, relayID); next.State != "" && (result.State != proto.InputExpired || next.State == proto.InputVisible) {
			result = next
			if result.State == proto.InputVisible {
				return result
			}
		}
		if err != nil {
			return result
		}
	}
}

func readLongLine(r *bufio.Reader, first []byte) ([]byte, error) {
	line := bytes.Clone(first)
	for {
		next, err := r.ReadSlice('\n')
		if line != nil && len(line)+len(next) <= scanLimit {
			line = append(line, next...)
		} else {
			line = nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

func fromLine(line []byte, msgID, inputID string, relayID func(string) string) proto.InputReceipt {
	if !(msgID != "" && bytes.Contains(line, []byte(msgID))) && !(inputID != "" && bytes.Contains(line, []byte(inputID))) {
		return proto.InputReceipt{}
	}
	var e struct {
		Type, Subtype, UUID, Lane, State, Cause, Outcome, Operation, DeliveryID string
		MessageUUID                                                             string `json:"message_uuid"`
		CommandUUID                                                             string `json:"commandUuid"`
		Content                                                                 string
		Origin                                                                  struct {
			Kind, Body string
			MessageID  string `json:"msg_id"`
		}
		Message struct{ Content json.RawMessage }
	}
	if json.Unmarshal(line, &e) != nil {
		return proto.InputReceipt{}
	}
	if len(line) == 0 || line[len(line)-1] != '\n' {
		return proto.InputReceipt{}
	}
	matches := func(id string) bool { return msgID != "" && id == msgID }
	relay := func(text string) bool { return inputID != "" && relayID(strings.TrimSpace(text)) == inputID }
	switch {
	case e.Type == "system" && e.Subtype == "peer_message_hold" && e.Lane == "socket" && matches(e.MessageUUID):
		switch {
		case e.State == "held":
			reason := proto.InputReasonPermission
			if e.Cause == "no-mode-asserted" || e.Cause == "bypass-default" {
				reason = proto.InputReasonBypass
			}
			if e.Cause == "mode-mismatch" {
				reason = proto.InputReasonModeMismatch
			}
			return proto.InputReceipt{State: proto.InputHeld, Reason: reason}
		case e.State == "released":
			return proto.InputReceipt{State: proto.InputAccepted}
		case e.State == "dropped" && e.Outcome == "expired":
			return proto.InputReceipt{State: proto.InputExpired, Reason: proto.InputReasonExpired}
		case e.State == "dropped":
			return proto.InputReceipt{State: proto.InputUnconfirmed}
		}
	case e.Type == "queue-operation" && e.Operation == "enqueue" &&
		(matches(e.CommandUUID) || matches(e.DeliveryID) || relay(e.Content) || relayQueue(e.Content, relay)):
		return proto.InputReceipt{State: proto.InputAccepted}
	case e.Type == "user":
		if e.Origin.Kind == "peer" && (matches(e.Origin.MessageID) || matches(e.UUID) || relay(e.Origin.Body)) {
			return proto.InputReceipt{State: proto.InputVisible}
		}
		var spoken string
		_ = json.Unmarshal(e.Message.Content, &spoken)
		if relay(spoken) || relayQueue(spoken, relay) {
			return proto.InputReceipt{State: proto.InputVisible}
		}
		var blocks []struct{ Type, Text string }
		_ = json.Unmarshal(e.Message.Content, &blocks)
		for _, b := range blocks {
			if b.Type == "text" && relay(b.Text) {
				return proto.InputReceipt{State: proto.InputVisible}
			}
		}
	}
	return proto.InputReceipt{}
}

func relayQueue(content string, relay func(string) bool) bool {
	_, body, ok := strings.Cut(content, "<cross-session-message ")
	if !ok {
		return false
	}
	_, body, ok = strings.Cut(body, ">\n")
	words, _, closed := strings.Cut(body, "\n</cross-session-message>")
	return ok && closed && relay(words)
}
