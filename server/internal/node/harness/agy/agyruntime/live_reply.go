package agyruntime

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// turnCursor separates a newly admitted turn from the conversation's
// exported history. Its fields are stored in the session inventory.
type turnCursor struct {
	DispatchID     string    `json:"dispatch_id,omitempty"`
	SentAt         time.Time `json:"sent_at"`
	Before         int64     `json:"before"`
	ClientMessage  string    `json:"client_msg_id,omitempty"`
	PermissionMode string    `json:"applied_permission_mode,omitempty"`
	Priority       bool      `json:"priority,omitempty"`
	AfterInterrupt bool      `json:"after_interrupt,omitempty"`
}

func transcriptPath(data, cascade, name string) string {
	return filepath.Join(data, "brain", cascade, ".system_generated", "logs", name)
}

func lastExportedStep(data, cascade string) int64 {
	if data == "" || !isUUID(cascade) {
		return -1
	}
	last := int64(-1)
	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		for _, step := range tailSteps(transcriptPath(data, cascade, name)) {
			last = max(last, step.index)
		}
	}
	return last
}

type exportedStep struct {
	index int64
	kind  string
	at    time.Time
}

// tailSteps reads the steps at the end of an export, which only grows.
func tailSteps(path string) []exportedStep {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	raw := make([]byte, min(info.Size(), 64<<10))
	start := info.Size() - int64(len(raw))
	n, _ := f.ReadAt(raw, start)
	raw = raw[:n]
	if start != 0 {
		_, raw, _ = bytes.Cut(raw, []byte{'\n'})
	}
	var steps []exportedStep
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		var record struct {
			Index   *uint32   `json:"step_index"`
			Type    string    `json:"type"`
			Created time.Time `json:"created_at"`
		}
		if json.Unmarshal(line, &record) == nil && record.Index != nil {
			steps = append(steps, exportedStep{index: int64(*record.Index), kind: record.Type, at: record.Created})
		}
	}
	return steps
}
