package peerreceipt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
)

// LegacyTaken waits up to wait for the session's transcript (find: its path, "" while it has none — a session gets one
// with its first message) to show, past offset, that the session took a message with this text: the queue-operation
// it writes when it queues one, or the message's own line (a peer origin). A line's strings are compared decoded
// (JSON may escape <, > and & or not), on the body's start, so a long body still counts.
func LegacyTaken(ctx context.Context, find func() string, offset int64, needle string, wait time.Duration) bool {
	if needle == "" {
		return false
	}
	deadline := time.Now().Add(wait)
	for {
		if path := find(); path != "" && LegacySeen(path, offset, needle) {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// LegacySeen: a line past offset is a queue-operation, or a line with a peer origin, whose text has needle in it.
func LegacySeen(path string, offset int64, needle string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return false
	}
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		l, err := filemeta.ReadReceiptLine(br)
		if LegacyLineSeen(l, needle) {
			return true
		}
		if err != nil {
			return false
		}
	}
}

// LegacyHeldSeen: a line past offset is the notice Claude Code writes when it holds a peer message for approval at the
// computer, for one signed Persona: {"type":"system", "content":"Held peer message — from … (peer claims name:
// Persona) …"} (2.1.326). It is the evidence a message waits there (peerHeld); one held, refused or dropped without such
// a line is only not confirmed. The notice quotes only the start of the message, the same for every Persona message,
// so it tells that one of Persona's messages since offset was held, not which.
func LegacyHeldSeen(path string, offset int64, peerSender string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return false
	}
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		l, err := filemeta.ReadReceiptLine(br)
		if bytes.Contains(l, []byte(peerHeldNotice)) {
			var e struct {
				Type    string `json:"type"`
				Content string `json:"content"`
			}
			if json.Unmarshal(l, &e) == nil && e.Type == "system" && strings.HasPrefix(e.Content, peerHeldNotice) &&
				strings.Contains(e.Content, "(peer claims name: "+peerSender+")") {
				return true
			}
		}
		if err != nil {
			return false
		}
	}
}

// peerHeldNotice starts the transcript notice of a held peer message (LegacyHeldSeen).
const peerHeldNotice = "Held peer message"

// LegacyLineSeen: l is a queue-operation, or a line with a peer origin, whose text has needle in it.
func LegacyLineSeen(l []byte, needle string) bool {
	if !bytes.Contains(l, []byte(`"queue-operation"`)) && !bytes.Contains(l, []byte(`"peer"`)) {
		return false
	}
	var e struct {
		Type    string `json:"type"`
		Content string `json:"content"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Origin *struct {
			Kind string `json:"kind"`
			Body string `json:"body"`
		} `json:"origin"`
	}
	if json.Unmarshal(l, &e) != nil {
		return false
	}
	var said string
	_ = json.Unmarshal(e.Message.Content, &said)
	switch {
	case e.Type == "queue-operation" && strings.Contains(e.Content, needle):
		return true
	case e.Origin != nil && e.Origin.Kind == "peer" && (strings.Contains(e.Origin.Body, needle) || strings.Contains(said, needle)):
		return true
	}
	return false
}
