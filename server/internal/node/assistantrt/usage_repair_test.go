package assistantrt

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fixedUsageTime() time.Time { return time.Unix(1, 2) }

func allocatedPerRun(runs int, fn func()) float64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range runs {
		fn()
	}
	runtime.ReadMemStats(&after)
	return float64(after.TotalAlloc-before.TotalAlloc) / float64(runs)
}

// usageLine is an assistant reply of a Claude Code transcript with the given usage.
func usageLine(t *testing.T, id string, input int, sidechain bool, text string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"type": "assistant", "isSidechain": sidechain, "uuid": id,
		"message": map[string]any{"id": "msg_" + id, "role": "assistant", "model": "claude-opus-5-5",
			"content": []map[string]any{{"type": "text", "text": text}},
			"usage": map[string]any{"input_tokens": input, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0, "output_tokens": 25,
				"iterations": []map[string]any{{"input_tokens": input}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

// A transcript the way a gateway left it (#3300): zeros on the turn's replies, the turn's sum on the last one, then
// Claude Code's own refusals (synthetic, usage 0).
func gatewayTranscript(t *testing.T) string {
	user := `{"type":"user","message":{"role":"user","content":"整理一下这周的事"}}` + "\n"
	refusal := `{"type":"assistant","isApiErrorMessage":true,"message":{"model":"<synthetic>","role":"assistant","usage":{"input_tokens":0,"output_tokens":0},"content":[{"type":"text","text":"Prompt is too long · automatic compaction failed: no assistant message in summarization response"}]}}` + "\n"
	return user +
		usageLine(t, "a1", 0, false, "先查一下") +
		usageLine(t, "s1", 1_706_464, true, "a subagent's own") + // not the conversation's context: left alone
		usageLine(t, "a2", 1_706_464, false, `quoted: \"input_tokens\": 9999999`) +
		user + refusal
}

func TestRepairUsageZeroesTheImpossibleInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	orig := gatewayTranscript(t)
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := RepairUsage(path, 0, fixedUsageTime)
	if err != nil {
		t.Fatal(err)
	}
	if r.Lines != 1 || r.Largest != 1_706_464 || r.End != int64(len(orig)) {
		t.Fatalf("repair = %+v", r)
	}
	if b, _ := os.ReadFile(r.Backup); string(b) != orig {
		t.Fatalf("the backup is not the file as it was")
	}
	if st, _ := os.Stat(r.Backup); st.Mode().Perm() != 0o600 {
		t.Errorf("backup mode %v", st.Mode().Perm())
	}
	got, _ := os.ReadFile(path)
	if len(got) != len(orig) {
		t.Fatalf("size changed: %d -> %d", len(orig), len(got))
	}
	ol, gl := strings.Split(orig, "\n"), strings.Split(string(got), "\n")
	for i := range ol {
		if i != 3 && ol[i] != gl[i] {
			t.Errorf("line %d changed:\n%s\n%s", i+1, ol[i], gl[i])
		}
	}
	var e struct {
		Message struct {
			Content []struct{ Text string } `json:"content"`
			Usage   struct {
				Input      int `json:"input_tokens"`
				Iterations []struct {
					Input int `json:"input_tokens"`
				} `json:"iterations"`
			} `json:"usage"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(gl[3]), &e); err != nil {
		t.Fatalf("repaired line is not JSON: %v\n%s", err, gl[3])
	}
	if e.Message.Usage.Input != 0 || e.Message.Usage.Iterations[0].Input != 0 {
		t.Errorf("usage left: %+v", e.Message.Usage)
	}
	if e.Message.Content[0].Text != `quoted: \"input_tokens\": 9999999` { // text that looks like usage stays as it was
		t.Errorf("text changed: %q", e.Message.Content[0].Text)
	}
	if r, err := RepairUsage(path, 0, fixedUsageTime); err != nil || r.Lines != 0 || r.Backup != "" {
		t.Errorf("second repair = %+v, %v", r, err)
	}
}

// A check starts where the last one ended; a line being written is left for the next one.
func TestRepairUsageGoesOnFromTheLastCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	first := usageLine(t, "a1", 1_706_464, false, "x")
	_ = os.WriteFile(path, []byte(first), 0o600)
	r, _ := RepairUsage(path, 0, fixedUsageTime)
	if r.Lines != 1 {
		t.Fatalf("first = %+v", r)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	half := usageLine(t, "a3", 2_000_000, false, "z")
	_, _ = f.WriteString(usageLine(t, "a2", 3_000_000, false, "y") + half[:20])
	f.Close()
	r2, err := RepairUsage(path, r.End, func() time.Time { return fixedUsageTime().Add(time.Second) })
	if err != nil || r2.Lines != 1 || r2.Largest != 3_000_000 {
		t.Fatalf("second = %+v, %v", r2, err)
	}
	if st, _ := os.Stat(path); r2.End != st.Size()-20 {
		t.Errorf("end %d: the half line should be read again", r2.End)
	}
	if r3, _ := RepairUsage(path, 7, fixedUsageTime); r3.Lines != 0 || r3.End != r2.End { // not a line start: from the top, nothing left
		t.Errorf("third = %+v", r3)
	}
}

// What a conversation can really hold stays: under the 1M window, and no more than its transcript plus what a
// request brings along.
func TestPlausibleUsageIsKept(t *testing.T) {
	big := strings.Repeat("字", 300_000) // 900 KB of text
	data := usageLine(t, "a1", 950_000, false, big) + usageLine(t, "a2", 180_000, false, "short")
	if fx, _, _ := implausibleUsage(strings.NewReader(data), 0, int64(len(data))); len(fx) != 0 {
		t.Errorf("flagged %d plausible replies", len(fx))
	}
	small := usageLine(t, "a1", 600_000, false, "short") // 600k tokens from a 400-byte transcript
	if fx, _, _ := implausibleUsage(strings.NewReader(small), 0, int64(len(small))); len(fx) != 1 {
		t.Errorf("a context larger than its transcript was kept")
	}
}

// A copy that fails is removed: it is no backup, and on a full disk it holds the space.
func TestBackupCopyRemovesAFailedCopy(t *testing.T) {
	dir := t.TempDir()
	src, err := os.OpenFile(filepath.Join(dir, "s.jsonl"), os.O_CREATE|os.O_WRONLY, 0o600) // write-only: reads fail
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if _, err := src.WriteString(usageLine(t, "a1", 1_706_464, false, "x")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "s.jsonl.usage-backup-1")
	if err := backupCopy(src, dst, 100); err == nil {
		t.Fatal("copied from a file that cannot be read")
	}
	if _, err := os.Stat(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the failed copy is left: %v", err)
	}
}

// longTranscript is a long conversation's transcript of about size bytes: tool results, and replies whose usage has six
// digits but is plausible, so each of them is decoded and none is fixed.
func longTranscript(tb testing.TB, size int) string {
	tb.Helper()
	result := `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"` +
		strings.Repeat("x", 4000) + `"}]}}` + "\n"
	reply := `{"type":"assistant","isSidechain":false,"message":{"id":"msg_1","role":"assistant","content":[{"type":"tool_use",` +
		`"id":"toolu_1","name":"Bash","input":{"command":"ls"}}],"usage":{"input_tokens":3,"cache_creation_input_tokens":120,` +
		`"cache_read_input_tokens":150000,"output_tokens":25}}}` + "\n"
	path := filepath.Join(tb.TempDir(), "s.jsonl")
	f, err := os.Create(path)
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	for n := 0; n < size; n += len(result) + len(reply) {
		_, _ = w.WriteString(result)
		_, _ = w.WriteString(reply)
	}
	if err := w.Flush(); err != nil {
		tb.Fatal(err)
	}
	return path
}

// usageRaceEnabled: built with -race, whose sync.Pool drops a quarter of what is put back, so a line's regexp match
// can allocate a matcher of its own (usage_repair_race_test.go).
var usageRaceEnabled bool

// A process's first check reads the whole transcript a buffer at a time: a long conversation's 32 MB costs about the
// buffer, where it held all of it before (as much heap as the file is large, on each conversation's restart).
func TestRepairUsageStreamsTheTranscript(t *testing.T) {
	if usageRaceEnabled {
		t.Skip("-race allocates a regexp matcher per line on its own")
	}
	// TotalAlloc includes every goroutine. Run this check alone so unrelated work
	// left by earlier node tests cannot be charged to transcript repair.
	const child = "PERSONA_TEST_USAGE_ALLOCATION_RECEIPT"
	receipt := os.Getenv(child)
	if receipt == "" {
		receipt = filepath.Join(t.TempDir(), "allocation-passed")
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRepairUsageStreamsTheTranscript$", "-test.count=1", "-test.timeout=50s")
		cmd.Env = append(os.Environ(), child+"="+receipt)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated usage allocation check: %v\n%s", err, output)
		}
		if got, err := os.ReadFile(receipt); err != nil || string(got) != "passed" {
			t.Fatalf("allocation child did not complete the check: receipt %q, error %v", got, err)
		}
		return
	}
	path := longTranscript(t, 32<<20)
	per := allocatedPerRun(1, func() {
		if r, err := RepairUsage(path, 0, fixedUsageTime); err != nil || r.Lines != 0 {
			t.Errorf("repair = %+v, %v", r, err)
		}
	})
	if per > 1<<20 {
		t.Errorf("checking a 32 MB transcript allocates %.0f bytes, want under %d", per, 1<<20)
	}
	if !t.Failed() {
		if err := os.WriteFile(receipt, []byte("passed"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// BenchmarkRepairUsage is a process's first check of a long conversation's transcript, 64 MB.
func BenchmarkRepairUsage(b *testing.B) {
	path := longTranscript(b, 64<<20)
	b.ReportAllocs()
	for b.Loop() {
		if r, err := RepairUsage(path, 0, fixedUsageTime); err != nil || r.Lines != 0 {
			b.Fatalf("repair = %+v, %v", r, err)
		}
	}
}
