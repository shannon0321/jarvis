package hub

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The chat's stream across a lost watch, a manager restart and a hub switch (spec/fixtures/sync/stream.json), made by
// a real hub, bus and manager with a played node: every `items` and `watching` frame a case lists is what this hub
// sends for the steps before it, and it sends no other. The web app replays the same frames
// (web/src/views/chat/sync/sync-scenarios.test.tsx).

type streamCase struct {
	Name string `json:"name"`
	Chat struct {
		MachineID string `json:"machine_id"`
		SessionID string `json:"session_id"`
	} `json:"chat"`
	Start struct {
		Hub struct {
			History string       `json:"history"`
			Lines   []proto.Item `json:"lines"`
			ToSeq   int          `json:"to_seq"`
		} `json:"hub"`
	} `json:"start"`
	Steps []struct {
		Hub *struct {
			Append  []proto.Item    `json:"append"`
			Stream  string          `json:"stream"`
			Restart json.RawMessage `json:"restart"`
		} `json:"hub"`
		Socket *struct {
			Drop bool            `json:"drop"`
			Open json.RawMessage `json:"open"`
		} `json:"socket"`
		Frames map[string][]map[string]any `json:"frames"`
	} `json:"steps"`
}

func streamCases(t *testing.T) (features []string, cases []streamCase) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "fixtures", "sync", "stream.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Features []string     `json:"features"`
		Cases    []streamCase `json:"cases"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	return file.Features, file.Cases
}

// streamPage follows one chat as the web app does: a cursor from each update, and a new subscribe after an item_reset.
type streamPage struct {
	*app
	machine, session string
	covered          int
	cursor           string
	read             int
}

func (p *streamPage) open(t *testing.T, mh *testHub, tok string) {
	t.Helper()
	p.app, p.read = dialApp(t, mh, tok), 0
	p.send(t, map[string]any{"type": "client_hello", "platform": "web", "features": []string{proto.FeatureSessionWatching, proto.FeatureSessionItemUpserts}})
	p.subscribe(t)
}

func (p *streamPage) subscribe(t *testing.T) {
	t.Helper()
	msg := map[string]any{"type": "subscribe", "machine_id": p.machine, "session_id": p.session, "since_seq": p.covered}
	if p.cursor != "" {
		msg["item_cursor"] = p.cursor
	}
	p.send(t, msg)
}

func streamFrame(m map[string]any) bool { return m["type"] == "items" || m["type"] == "watching" }

// frames returns the chat's next n stream frames, in the order they came.
func (p *streamPage) frames(t *testing.T, n int) []map[string]any {
	t.Helper()
	out := []map[string]any{}
	for len(out) < n {
		m, at := p.wait(t, "a frame of the chat's stream", p.read, func(m map[string]any) bool {
			return streamFrame(m) && m["session_id"] == p.session
		})
		p.read = at + 1
		if cursor, ok := m["item_cursor"].(string); ok {
			p.cursor = cursor
		}
		if to, ok := m["to_seq"].(float64); ok {
			p.covered = max(p.covered, int(to))
		}
		if m["item_reset"] == true {
			p.cursor = ""
			p.subscribe(t)
		}
		if m["item_cursor"] != nil {
			m = maps.Clone(m)
			m["item_cursor"] = "cursor" // opaque: a case only says which frames carry one
		}
		out = append(out, m)
	}
	return out
}

func TestStreamCasesAreWhatTheHubSends(t *testing.T) {
	opts := testHubOpts{watchRetryWaits: []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}}
	_, cases := streamCases(t)
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			machine, session := c.Chat.MachineID, c.Chat.SessionID
			node := newMeshNode("uid-"+machine, machine, session)
			node.resident, node.pushWatchedOnly = true, true
			node.items[session], node.history = c.Start.Hub.Lines, map[string]string{session: c.Start.Hub.History}
			machines, store, dir := []MachineConfig{{ID: machine, Name: "Hub machine", Kind: "ssh"}}, newMeshStore(), t.TempDir()
			mh := startTestHubOpts(t, hubA, "Dev", store, dir, machines, []*meshNode{node}, opts)
			tok, _ := mh.deviceToken(t, roleFull)
			online := func() {
				t.Helper()
				eventually(t, 10*time.Second, "the computer online", func() bool { return node.current() != nil && mh.machines(t, tok)[machine].Online })
			}
			online()
			page := &streamPage{machine: machine, session: session, covered: c.Start.Hub.ToSeq}
			page.open(t, mh, tok)
			for page.cursor == "" { // the backlog that opens the chat
				page.frames(t, 1)
			}
			for i, step := range c.Steps {
				if h := step.Hub; h != nil {
					if h.Restart != nil {
						mh.stop()
						mh = startTestHubOpts(t, hubA, "Dev", store, dir, machines, []*meshNode{node}, opts)
						online()
					}
					switch h.Stream {
					case "node_gone":
						node.mu.Lock()
						node.refuse[mh.h], node.failWatch = true, map[string]int{session: 3}
						conns := slices.Clone(node.conns)
						node.mu.Unlock()
						for _, conn := range conns {
							_ = conn.c.Close()
						}
						eventually(t, 10*time.Second, "the computer gone", func() bool { return node.current() == nil })
					case "manager_gone":
						mh.mgr.stop()
						mh.mgr = nil
					case "back":
						node.mu.Lock()
						node.refuse[mh.h] = false
						node.mu.Unlock()
						if mh.mgr == nil {
							mh.mgr = startTestManager(t, mh.h, mh.srv, map[string]func(context.Context) (net.Conn, error){machine: node.dialer(mh.h)})
						}
					}
					if len(h.Append) > 0 {
						node.write(session, h.Append...)
					}
				}
				if s := step.Socket; s != nil {
					if s.Drop {
						_ = page.conn.CloseNow()
					} else {
						page.open(t, mh, tok)
					}
				}
				for _, frames := range step.Frames {
					want := slices.DeleteFunc(slices.Clone(frames), func(m map[string]any) bool { return !streamFrame(m) })
					if got := page.frames(t, len(want)); !reflect.DeepEqual(got, want) {
						a, _ := json.MarshalIndent(got, "", "  ")
						b, _ := json.MarshalIndent(want, "", "  ")
						t.Fatalf("step %d: the hub sent\n%s\nthe case lists\n%s", i+1, a, b)
					}
				}
			}
			page.pongWithin(t, "end", "at the end")
			page.mu.Lock()
			remaining := slices.Clone(page.msgs[page.read:])
			page.mu.Unlock()
			for _, m := range remaining {
				if streamFrame(m) {
					t.Errorf("a frame the case does not list: %v", m)
				}
			}
		})
	}
}

// The web app replays every sync case with this hello, so the cases show what it does with a real hub only while the list
// holds each feature that hub has and the app reads. A feature the app does not read may be missing from it.
func TestStreamCasesListTheFeaturesTheWebReads(t *testing.T) {
	mh, _, _ := subscribeBox(t)
	listed, _ := streamCases(t)
	real := mh.h.features()
	for _, f := range listed {
		if !slices.Contains(real, f) {
			t.Errorf("spec/fixtures/sync/stream.json lists %q, which no hub does", f)
		}
	}
	unlisted := map[string]bool{}
	for _, f := range real {
		if !slices.Contains(listed, f) {
			unlisted[f] = true
		}
	}
	if len(unlisted) == 0 {
		return
	}
	quoted := regexp.MustCompile(`"[a-z0-9_.]+"`)
	err := filepath.WalkDir(filepath.Join("..", "..", "..", "web", "src"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".ts") && !strings.HasSuffix(path, ".tsx") || strings.Contains(path, ".test.") {
			return err
		}
		source, err := os.ReadFile(path)
		for _, word := range quoted.FindAll(source, -1) {
			if f := string(word[1 : len(word)-1]); unlisted[f] {
				delete(unlisted, f)
				t.Errorf("%s reads the hub's feature %q: list it in spec/fixtures/sync/stream.json", path, f)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
