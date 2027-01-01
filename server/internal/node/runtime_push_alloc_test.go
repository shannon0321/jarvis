package node

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// runtimePushBudget is what a push of 300 sessions may allocate (TestRuntimeSessionsPushAllocatesOneList).
// 627,526 measured (666,020 before the rows' extras were read into a slice of their size, #4495); not checked with -race,
// whose instrumentation allocates.
const runtimePushBudget = 646_000

// runtimePush is a runtime.sessions push of rows sessions as the runtime SDK sends them (the fleet soak's machines: a
// title, a directory, a status, the last 200 characters said, a model), and a host with that runtime connected and no
// hub: what the push costs on its own.
func runtimePush(tb testing.TB, rows int) (*RuntimeHost, *runtimeConn, json.RawMessage) {
	tb.Helper()
	rh := NewRuntimeHost("test", "")
	rh.logger = log.New(io.Discard, "", 0)
	h := rh.reg.add(nil)
	h.hello = runtimeHello{Runtime: "load", Name: "Load"}
	h.hello.Caps.Send = true
	h.ready = true
	text := strings.Repeat("the quick brown fox jumps over the lazy dog. ", 5)[:200]
	list := make([]map[string]any, rows)
	for i := range list {
		list[i] = map[string]any{"session_id": listID(i), "title": fmt.Sprintf("Task %d", i), "cwd": fmt.Sprintf("/work/project-%d", i%12),
			"status": "done", "updated_at": listT0.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano), "rev": 40 + i,
			"space_id": fmt.Sprintf("/work/project-%d", i%12), "space_name": fmt.Sprintf("project-%d", i%12), "last_text": text, "model": "load-model"}
	}
	params, err := json.Marshal(map[string]any{"sessions": list})
	if err != nil {
		tb.Fatal(err)
	}
	return rh, h, params
}

// BenchmarkRuntimeSessionsPush is one runtime.sessions push of 50 and of 300 sessions, its list replacing the last.
func BenchmarkRuntimeSessionsPush(b *testing.B) {
	for _, rows := range []int{50, 300} {
		b.Run(fmt.Sprint(rows), func(b *testing.B) {
			rh, h, params := runtimePush(b, rows)
			rh.event(h, "runtime.sessions", params)
			if got := len(rh.reg.appendSessions(nil)); got != rows {
				b.Fatalf("kept %d sessions, want %d", got, rows)
			}
			b.ReportAllocs()
			for b.Loop() {
				rh.event(h, "runtime.sessions", params)
			}
		})
	}
}

// A push of 300 sessions is decoded into one slice the size of the last list and kept in it (#2950, after #2826): it was
// the rows grown from nil while decoding, then copied by normalizeRuntimeSessions, 2,238,500 bytes. The bound is the
// cost measured with the change, plus 3%.
func TestRuntimeSessionsPushAllocatesOneList(t *testing.T) {
	rh, h, params := runtimePush(t, 300)
	rh.event(h, "runtime.sessions", params)
	if raceEnabled {
		t.Skip("race instrumentation allocates")
	}
	if per := bytesPerRun(runtimePushBudget, 2, func() { rh.event(h, "runtime.sessions", params) }); per > runtimePushBudget {
		t.Errorf("a push of 300 sessions allocates %.0f bytes, want at most %d", per, runtimePushBudget)
	}
}

// The list a push replaces is left as it was: the next push is decoded into an array of its own, so rows read before
// it (appendSessions, row) are never written under their reader.
func TestRuntimeSessionsPushKeepsTheLastList(t *testing.T) {
	rh, h, params := runtimePush(t, 3)
	rh.event(h, "runtime.sessions", params)
	last := h.sessions
	want := slices.Clone(last)
	rh.event(h, "runtime.sessions", json.RawMessage(`{"sessions":[{"session_id":"other-1","title":"x"},{"session_id":"bad id"}]}`))
	if !reflect.DeepEqual(last, want) {
		t.Errorf("the list replaced was written over: %+v", last[0])
	}
	if len(h.sessions) != 1 || h.sessions[0].SessionID != "other-1" || cap(h.sessions) > 2*len(h.sessions)+8 {
		t.Errorf("kept %d sessions (capacity %d), want other-1 alone", len(h.sessions), cap(h.sessions))
	}
}

func TestRuntimeStartAndInputPreserveThePublishedSnapshot(t *testing.T) {
	n, _ := testNode(t)
	n.runtimes = newRuntimeRegistry()
	h := n.runtimes.add(nil)
	h.hello = runtimeHello{Runtime: "fixture"}
	h.ready = true
	n.runtimes.setSessions(h, []proto.Session{{SessionID: "example", Status: proto.StatusDone}})
	published := h.sessions

	if _, err := n.listStarted(h, proto.Session{SessionID: "example", Status: proto.StatusIdle}, "", runtimeAgyFields{}); err != nil {
		t.Fatal(err)
	}
	started := h.sessions
	n.noteRuntimeWorking(h, "example", nil)
	if published[0].Status != proto.StatusDone || started[0].Status != proto.StatusIdle || h.sessions[0].Status != proto.StatusWorking {
		t.Fatalf("published status %q, started %q, current %q", published[0].Status, started[0].Status, h.sessions[0].Status)
	}
}

// BenchmarkRuntimeInventoryDecode includes session fields and local references
// in the same push. Only the first row or the entire inventory changes.
func BenchmarkRuntimeInventoryDecode(b *testing.B) {
	const count = 300
	_, _, first := runtimePush(b, count)
	var data struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.Unmarshal(first, &data); err != nil {
		b.Fatal(err)
	}
	for _, changed := range []int{1, count} {
		b.Run(fmt.Sprintf("changed=%d", changed), func(b *testing.B) {
			var frames [2][]byte
			for j := range frames {
				for i, r := range data.Sessions {
					if i < changed {
						r["rev"] = 50 + i + j
					}
					if i%4 == 0 {
						r["codex_thread"] = listID(i + count)
					}
				}
				raw, err := json.Marshal(data)
				if err != nil {
					b.Fatal(err)
				}
				frames[j] = raw
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				rows, refs, err := decodeRuntimeSessions(frames[i%2], make([]proto.Session, 0, count+4), false)
				if err != nil || len(rows) != count || len(refs.threads) != count/4 || rows[0].Rev != int64(50+i%2) {
					b.Fatalf("wrong inventory: rows=%d, threads=%d, err=%v", len(rows), len(refs.threads), err)
				}
				i++
			}
		})
	}
}

func TestRuntimeRowExtrasReadsAsEachAlone(t *testing.T) {
	const id = "0e000000-0000-4000-8000-000000000001"
	const tr = "0e000000-0000-4000-8000-0000000000ff"
	const session = `{"session_id":"` + id + `","transcript":"` + tr + `"}`
	const thread = `{"session_id":"paseo-c1","codex_thread":"` + tr + `"}`
	const badID = `{"session_id":"bad id","transcript":"` + tr + `","codex_thread":"` + tr + `"}`
	for _, tc := range []struct {
		params             string
		transcript, thread bool
		unlisted           []string
	}{
		{`{"sessions":[` + session + `,` + badID + `,` + thread + `,{"session_id":"paseo-c2","codex_thread":"x"}]}`, true, true, nil},
		{`{"sessions":[` + session + `,` + thread + `,{"transcript":7}]}`, false, true, nil},
		{`{"sessions":[` + session + `,` + thread + `,{"codex_thread":7}]}`, true, false, nil},
		{`{"sessions":[{"session_id":"` + id + `"},{"session_id":"paseo-c1"},` + session + `,` + thread + `]}`, false, false, nil},
		{`{"sessions":[` + session + `,` + thread + `,{"session_id":"` + id + `"},{"session_id":"paseo-c1"}]}`, true, true, nil},
		{`{"sessions":[null,` + session + `,` + thread + `],"unlisted_transcripts":["` + tr + `","not an id","` + id + `"]}`, true, true, []string{tr, id}},
		{`{"sessions":[` + session + `],"unlisted_transcripts":"x"}`, true, false, nil},
		{`{"sessions":[{"session_id":"` + id + `","resume_argv":"legacy","transcript":"` + tr + `"}],"unlisted_transcripts":["` + tr + `"]}`, true, false, []string{tr}},
		{`{"sessions":[` + thread + `],"unlisted_transcripts":[]}`, false, true, []string{}},
		{`{"unlisted_transcripts":["x"]}`, false, false, []string{}},
		{`{"unlisted_transcripts":null}`, false, false, nil},
		{`{"sessions":[` + session + `],"sessions":[{}]}`, true, false, nil},
		{`{"sessions":[` + thread + `],"sessions":null,"sessions":[{"session_id":"paseo-c1"}]}`, false, false, nil},
		{`{"sessions":[` + session + `],"sessions":[],"sessions":[{"session_id":"` + id + `"}]}`, false, false, nil},
		{`{"sessions":[` + thread + `,{"codex_thread":7}],"sessions":[` + thread + `]}`, false, false, nil},
		{`{"sessions":null}`, false, false, nil},
		{`{}`, false, false, nil},
	} {
		rows, got, err := decodeRuntimeSessions([]byte(tc.params), make([]proto.Session, 0, 1), false)
		var want struct {
			Sessions []proto.Session `json:"sessions"`
		}
		want.Sessions = make([]proto.Session, 0, 1)
		if err != nil || json.Unmarshal([]byte(tc.params), &want) != nil || !reflect.DeepEqual(rows, want.Sessions) {
			t.Fatalf("%s: session mismatch: %v", tc.params, err)
		}
		var transcripts, threads map[string]string
		if tc.transcript {
			transcripts = map[string]string{id: tr}
		}
		if tc.thread {
			threads = map[string]string{"paseo-c1": tr}
		}
		if !maps.Equal(got.transcripts, transcripts) || !maps.Equal(got.threads, threads) ||
			got.unlistedSaid != (tc.unlisted != nil) || !maps.Equal(got.unlisted, unlistedSet(tc.unlisted)) {
			t.Errorf("%s: references %+v", tc.params, got)
		}
	}
}

func TestRuntimeInventoryRejectsInvalidPublicRows(t *testing.T) {
	rh, h, params := runtimePush(t, 2)
	rh.event(h, "runtime.sessions", params)
	for _, bad := range []string{`[`, `{"sessions":{}}`, `{"sessions":[{"session_id":"new"},{"title":7}]}`,
		`{"sessions":[{"session_id":"new","started_by_persona":"bad"}]}`,
		`{"sessions":[{"session_id":"new"}]} {}`, `{"sessions":[{"session_id":"new"}],"unknown":[1,]}`} {
		rh.event(h, "runtime.sessions", json.RawMessage(bad))
		if len(h.sessions) != 2 || h.sessions[0].SessionID != listID(0) {
			t.Fatalf("bad inventory replaced valid rows: %s", bad)
		}
	}
}

func TestRuntimeReferencesStayLocalAndFollowTheFirstRow(t *testing.T) {
	const ref = "0e000000-0000-4000-8000-0000000000ff"
	const legacyStarted = "started_by_" + compat.FormerName
	params := []byte(`{"sessions":[
		{"session_id":"first","agy_conversation":"primary","transcript":"` + ref + `","codex_thread":"` + ref + `","input_tokens":7,"` + legacyStarted + `":true,"started_by_persona":false,"aliases":["previous"]},
		{"session_id":"first","agy_conversation":"other","agy_root":"other"},
		{"session_id":"second","agy_root":null,"` + legacyStarted + `":true}
	],"unlisted_transcripts":["` + ref + `"]}`)
	rows, refs, err := decodeRuntimeSessions(params, nil, true)
	if err != nil || len(rows) != 3 || rows[0].StartedByPersona || !rows[2].StartedByPersona || !slices.Equal(rows[0].Aliases(), []string{"previous"}) ||
		rows[0].Facets == nil || rows[0].Facets.ContextTelemetry == nil || rows[0].Facets.ContextTelemetry.InputTokens == nil || *rows[0].Facets.ContextTelemetry.InputTokens != 7 {
		t.Fatalf("session fields: %+v, %v", rows, err)
	}
	if string(refs.agys["first"].Conversation) != `"primary"` || len(refs.agys["first"].Root) != 0 || string(refs.agys["second"].Root) != "null" ||
		refs.transcripts["first"] != ref || refs.threads["first"] != ref || !refs.unlisted[ref] {
		t.Fatalf("local references: %+v", refs)
	}
	rh, h, _ := runtimePush(t, 0)
	h.daemon = "remote"
	rh.event(h, "runtime.sessions", params)
	if len(h.sessions) != 2 || h.sessions[0].SessionID != "first" || len(h.transcripts)+len(h.codexThreads)+len(h.agys)+len(rh.reg.unlistedTranscripts()) != 0 {
		t.Fatal("remote inventory lost rows or claimed local references")
	}
}
