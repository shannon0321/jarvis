package eventdiag

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type fixedClock struct{ at time.Time }

func (f fixedClock) Now() time.Time { return f.at }

func TestRecordScrubsAndPersistsNotice(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var logs []string
	r := New(Dependencies{RootDir: root, Clock: fixedClock{now}, Logf: func(f string, args ...any) {
		logs = append(logs, fmt.Sprintf(f, args...))
	}})
	if r.Snapshot("example-session") != nil {
		t.Fatal("reported diagnostics before an observation")
	}
	secrets := []string{
		"sample-auth",
		"example-prompt with spaces",
		"quoted \\\"password",
		"sample-ticket",
		"sample-token",
		"sk-" + "fake",
		strings.Repeat("0123abcd", 4),
		strings.Repeat("Abc+/Def", 5) + "==",
	}
	raw := fmt.Sprintf(`event detail Bearer %s "password": "%s" "login_password": "%s" ticket=%s token=%s %s %s %s `, secrets[0], secrets[1], secrets[2], secrets[3], secrets[4], secrets[5], secrets[6], secrets[7])
	item, d := r.Record(Observation{
		SessionID: "example-session", Harness: "codex", TurnID: "t1", EventKind: "future.event",
		Reason: "cannot decode token=sample-token", RawExcerpt: raw + "\xff" + strings.Repeat("界", 900),
	})
	wantLog := filepath.Join(root, "diagnostics", "unhandled-events", "example-session.jsonl")
	if d.UnhandledCount != 1 || d.LastAt != now || d.LastEventKind != "future.event" || d.LastReason != "cannot decode token=<redacted>" || d.LogPath != wantLog || len(d.Recent) != 1 {
		t.Fatalf("diagnostics = %+v", d)
	}
	got := d.Recent[0]
	if got.At != now || got.Harness != "codex" || got.EventKind != "future.event" || got.TurnID != "t1" || got.Reason != d.LastReason {
		t.Fatalf("sample = %+v", got)
	}
	if !strings.HasPrefix(got.Excerpt, "event detail") || !strings.HasSuffix(got.Excerpt, "界") ||
		!utf8.ValidString(got.Excerpt) || len(got.Excerpt) < excerptLimit-2 || len(got.Excerpt) > excerptLimit {
		t.Fatalf("excerpt length %d or contents are wrong", len(got.Excerpt))
	}
	blob, err := os.ReadFile(wantLog)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(got.Excerpt, secret) || bytes.Contains(blob, []byte(secret)) {
			t.Error("credential survived redaction")
		}
	}
	if n := readSamples(t, wantLog); len(n) != 1 || n[0] != got {
		t.Fatalf("JSONL did not persist the sample: %+v", n)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{wantLog: 0600, filepath.Dir(wantLog): 0700, filepath.Dir(filepath.Dir(wantLog)): 0700} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != want {
				t.Errorf("%s mode = %o, want %o", filepath.Base(path), mode, want)
			}
		}
	}
	want := proto.ItemFacets{TurnID: "t1", Native: &proto.NativeRef{Agent: "codex", Type: "future.event"}, Notice: &proto.NoticeFacet{
		Code: proto.NoticeCodeUnknownEvent, Severity: proto.NoticeSeverityWarning,
		Args: map[string]string{"harness": "codex", "event": "future.event", "reason": d.LastReason, "path": wantLog},
	}}
	if item.Kind != proto.KindNotice || item.Role != "system" || item.TS != now || !reflect.DeepEqual(item.Facets, &want) {
		t.Fatalf("notice = %+v, facets = %+v", item, item.Facets)
	}
	if len(logs) != 1 || logs[0] != "eventdiag: harness=codex session=example-session kind=future.event reason=cannot decode token=<redacted>" {
		t.Fatalf("warnings = %v", logs)
	}
}

func TestRecorderKeepsEightIndependentRecentSamples(t *testing.T) {
	t.Parallel()
	r := New(Dependencies{RootDir: t.TempDir(), Clock: fixedClock{}, Logf: t.Logf})
	var d *proto.SessionDiagnostics
	for i := range 11 {
		_, d = r.Record(Observation{SessionID: "example-session", EventKind: fmt.Sprintf("event.%d", i)})
	}
	if d.UnhandledCount != 11 || d.LastEventKind != "event.10" || len(d.Recent) != 8 || d.Recent[0].EventKind != "event.3" || d.Recent[7].EventKind != "event.10" {
		t.Fatalf("diagnostics = %+v", d)
	}
	d.Recent[7].EventKind = "caller edit"
	snapshot := r.Snapshot("example-session")
	if snapshot.Recent[7].EventKind != "event.10" {
		t.Fatal("Record exposed the recorder's recent buffer")
	}
	snapshot.Recent[0].EventKind = "caller edit"
	if r.Snapshot("example-session").Recent[0].EventKind != "event.3" {
		t.Fatal("Snapshot exposed the recorder's recent buffer")
	}
}

func TestRecorderRetainsCompleteRecordsAfterRotation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	r := New(Dependencies{RootDir: root, Clock: fixedClock{}, Logf: t.Logf})
	const unsafe = "../../example-session"
	_, first := r.Record(Observation{SessionID: unsafe, EventKind: "old"})
	if first.LogPath == "" || filepath.Dir(first.LogPath) != filepath.Join(root, "diagnostics", "unhandled-events") || filepath.Base(first.LogPath) == "example-session.jsonl" {
		t.Fatalf("unsafe session path = %q", first.LogPath)
	}
	line, err := os.ReadFile(first.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first.LogPath, bytes.Repeat(line, logLimit/len(line)), 0600); err != nil {
		t.Fatal(err)
	}
	_, rotated := r.Record(Observation{SessionID: unsafe, EventKind: "new", RawExcerpt: strings.Repeat("界", 900)})
	_, next := r.Record(Observation{SessionID: unsafe, EventKind: "next"})
	if next.LogPath != first.LogPath || rotated.LogPath != first.LogPath || next.UnhandledCount != 3 {
		t.Fatalf("diagnostics after rotation = %+v", next)
	}
	info, err := os.Stat(next.LogPath)
	if err != nil || info.Size() > logLimit {
		t.Fatalf("size after rotation: %v, %v", info, err)
	}
	samples := readSamples(t, next.LogPath)
	if len(samples) != 2 || samples[0].EventKind != "new" || samples[1].EventKind != "next" {
		t.Fatalf("records after rotation = %+v", samples)
	}
}

func TestRecorderKeepsDiagnosticsWhenPersistenceFails(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "regular-file")
	if err := os.WriteFile(root, nil, 0600); err != nil {
		t.Fatal(err)
	}
	r := New(Dependencies{RootDir: root, Clock: fixedClock{}, Logf: t.Logf})
	item, d := r.Record(Observation{SessionID: "example-session", EventKind: "future.event"})
	if d.LogPath != "" || d.UnhandledCount != 1 || len(d.Recent) != 1 || item.Facets.Notice.Code != proto.NoticeCodeUnknownEvent {
		t.Fatalf("notice and diagnostics after write failure = %+v, %+v", item.Facets.Notice, d)
	}
}

func TestRecorderSerializesConcurrentRecordsBySession(t *testing.T) {
	t.Parallel()
	r := New(Dependencies{RootDir: t.TempDir(), Clock: fixedClock{}, Logf: t.Logf})
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			sessionID := fmt.Sprintf("session-%d", i%2)
			r.Record(Observation{SessionID: sessionID, EventKind: fmt.Sprintf("event.%d", i)})
			r.Snapshot(sessionID)
		})
	}
	wg.Wait()
	for _, sessionID := range []string{"session-0", "session-1"} {
		d := r.Snapshot(sessionID)
		rows := readSamples(t, d.LogPath)
		if d.UnhandledCount != 16 || len(rows) != 16 || !reflect.DeepEqual(d.Recent, rows[8:]) {
			t.Fatalf("%s: diagnostics = %+v, log records = %d", sessionID, d, len(rows))
		}
	}
}

func readSamples(t *testing.T, path string) []proto.UnhandledEventSample {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var samples []proto.UnhandledEventSample
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var sample proto.UnhandledEventSample
		if err := json.Unmarshal(scanner.Bytes(), &sample); err != nil {
			t.Fatal(err)
		}
		samples = append(samples, sample)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return samples
}

func TestSessionDiagnosticsWireSample(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := proto.Session{Facets: &proto.SessionFacets{
		Diagnostics: &proto.SessionDiagnostics{
			UnhandledCount: 1, LastEventKind: "example.event", LastReason: "Unknown event kind", LastAt: at,
			LogPath: "diagnostics/unhandled-events/example-session.jsonl",
			Recent: []proto.UnhandledEventSample{{
				At: at, Harness: "codex", TurnID: "t4", EventKind: "example.event", Reason: "Unknown event kind", Excerpt: "{}",
			}},
		},
		InteractiveTerminal: &proto.InteractiveTerminal{
			ID: "terminal-1", PaneID: "w1:p2", Command: "example setup", Title: "Setup confirmation", PromptHint: "Confirm the setup in the terminal.", StartedAt: at,
		},
	}}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Facets json.RawMessage `json:"facets"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	type wireCase struct {
		Name       string          `json:"name"`
		Definition string          `json:"definition"`
		Sample     json.RawMessage `json:"sample"`
	}
	doc := struct {
		Cases []wireCase `json:"cases"`
	}{Cases: []wireCase{{Name: "session with diagnostics and an interactive terminal", Definition: "SessionFacets", Sample: wire.Facets}}}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join("..", "..", "..", "..", "spec", "fixtures", "turn-model", "diagnostics.json")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatal("session diagnostics wire sample differs; run TestSessionDiagnosticsWireSample with UPDATE_GOLDEN=1")
	}
}
