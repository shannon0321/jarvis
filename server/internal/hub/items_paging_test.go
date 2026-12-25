package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hub/itemframes"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The hub hands the node (and through it a runtime) only the paging the app gave: an empty or missing before_seq,
// limit or turns is left out rather than sent as 0, which a runtime may refuse as a bad value on every page.
func TestSessionItemsForwardsOnlyTheGivenPaging(t *testing.T) {
	for _, c := range []struct {
		query string
		want  map[string]any
	}{
		{"before_seq=&turns=2&lazy_images=1", map[string]any{"session_id": "s1", "turns": 2.0, "lazy_images": true}},
		{"fold_work=1", map[string]any{"session_id": "s1", "fold_work": true}},
		{"", map[string]any{"session_id": "s1"}},
		{"user_inputs=1", map[string]any{"session_id": "s1", "user_inputs": true}},
		{"user_inputs=0", map[string]any{"session_id": "s1"}},
		{"before_seq=40&limit=50", map[string]any{"session_id": "s1", "before_seq": 40.0, "limit": 50.0}},
		{"before_seq=0", map[string]any{"session_id": "s1", "before_seq": 0.0}},
	} {
		var got map[string]any
		m := wireNode(t, func(p json.RawMessage) any {
			_ = json.Unmarshal(p, &got)
			if got["user_inputs"] == true {
				return map[string]any{"total": 0, "inputs": []any{}, "history": "fixture"}
			}
			return map[string]any{"items": []any{}, "has_more": false}
		})
		req := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items?"+c.query, nil)
		req.SetPathValue("sid", "s1")
		w := httptest.NewRecorder()
		(&Hub{}).sessionItems(w, req, m)
		if w.Code != 200 {
			t.Fatalf("?%s: %d %s", c.query, w.Code, w.Body)
		}
		g, _ := json.Marshal(got)
		e, _ := json.Marshal(c.want)
		if string(g) != string(e) {
			t.Errorf("?%s: the node got %s, want %s", c.query, g, e)
		}
	}
}

func TestSessionItemsRelaysFoldActivityAndNegotiatesExactRange(t *testing.T) {
	activity := &proto.FoldActivity{
		ReadFiles: 1, EditedFiles: 1, ReadPaths: []string{"a.go"}, EditedPaths: []string{"b.go"},
		Latest: &proto.FoldStep{Kind: "execute", Tool: "Bash", Label: "Check the build"},
	}
	for _, tc := range []struct {
		name, query                               string
		negotiated, oldNode, wantRange, wantItems bool
	}{
		{"newest", "fold_work=1&turns=2", true, false, false, true},
		{"newest from old node", "fold_work=1&turns=2", true, true, false, true},
		{"raw expansion", "from_seq=2&through_seq=7", true, false, false, true},
		{"legacy range with fold flag", "fold_work=1&from_seq=2&through_seq=7", false, false, false, true},
		{"folded range", "fold_work=1&from_seq=2&through_seq=7&from_id=start%230&through_id=end%230", true, false, true, true},
		{"folded range from old node", "fold_work=1&from_seq=2&through_seq=7&from_id=start%230&through_id=end%230", true, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := wireNode(t, func(raw json.RawMessage) any {
				var p map[string]any
				if err := json.Unmarshal(raw, &p); err != nil {
					t.Errorf("decode request: %v", err)
				}
				if (p["fold_range"] == true) != tc.wantRange {
					t.Errorf("fold range negotiation: %+v", p)
				}
				if tc.wantRange && (p["from_id"] != "start#0" || p["through_id"] != "end#0") {
					t.Errorf("edge blocks were not forwarded: %+v", p)
				}
				if p["through_seq"] != nil && (!tc.wantRange || tc.oldNode) {
					return itemframes.Page{Items: []proto.Item{{ID: "start#0", Kind: proto.KindToolUse, Seq: 2}}}
				}
				from, to := 2, 7
				result := itemframes.Page{Items: []proto.Item{
					{ID: "fold:start#0", Kind: proto.KindFold, Seq: 2, Fold: &proto.Fold{Tools: 3, ThroughSeq: to, Activity: activity}},
				}, FoldedRange: tc.wantRange, Span: itemSpan{History: "history", FromSeq: &from, ToSeq: &to}}
				if tc.oldNode {
					result.Items[0].Fold.Activity = nil
				}
				return result
			})
			req := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items?"+tc.query, nil)
			req.SetPathValue("sid", "s1")
			if tc.negotiated {
				req.Header.Set(featuresHeader, proto.FeatureSessionItemUpserts+", "+proto.FeatureFoldedWorkRange)
			}
			w := httptest.NewRecorder()
			(&Hub{}).sessionItems(w, req, m)
			var got itemframes.Page
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || (len(got.Items) > 0) != tc.wantItems ||
				got.FoldedRange != (tc.wantRange && !tc.oldNode) {
				t.Fatalf("HTTP %d: %s", w.Code, w.Body.Bytes())
			}
			if got.FoldedRange && (got.FromSeq == nil || *got.FromSeq != 2 || got.ToSeq == nil || *got.ToSeq != 7) {
				t.Fatalf("range coverage: %s", w.Body.Bytes())
			}
			if len(got.Items) > 0 && (got.Items[0].Fold != nil) != (!strings.Contains(tc.query, "through_seq") || tc.wantRange) {
				t.Fatalf("wrong work projection: %s", w.Body.Bytes())
			}
			if len(got.Items) > 0 && got.Items[0].Fold != nil {
				want := activity
				if tc.oldNode {
					want = nil
				}
				if !reflect.DeepEqual(got.Items[0].Fold.Activity, want) {
					t.Fatalf("activity relay: %s", w.Body.Bytes())
				}
				// An older reader still receives the previous fold fields.
				var legacy struct {
					Items []struct {
						Fold struct{ Tools int } `json:"fold"`
					} `json:"items"`
				}
				if json.Unmarshal(w.Body.Bytes(), &legacy) != nil || legacy.Items[0].Fold.Tools != 3 {
					t.Fatalf("old peer cannot read folded page: %s", w.Body.Bytes())
				}
			}
		})
	}
}

// Index mode has a position-only wire shape, including when no inputs exist. A node that ignores the flag
// must not silently become a zero count: older nodes keep the client's loaded-only compatibility rail.
func TestSessionItemsUserInputsWireShape(t *testing.T) {
	for _, c := range []struct {
		name     string
		response any
		status   int
		want     string
	}{
		{"empty", map[string]any{"total": 0, "inputs": []any{}, "history": "fixture"}, 200,
			`{"total":0,"inputs":[],"history":"fixture"}`},
		{"positions only", map[string]any{
			"total": 1, "inputs": []any{map[string]any{"id": "input-1#0", "seq": 7, "text": "synthetic body"}},
			"history": "fixture", "items": []any{map[string]any{"text": "synthetic body"}},
		}, 200, `{"total":1,"inputs":[{"id":"input-1#0","seq":7}],"history":"fixture"}`},
		{"older node", map[string]any{"items": []any{}, "has_more": false}, 502, ""},
		{"partial index", map[string]any{"total": 2, "inputs": []any{map[string]any{"id": "input-1#0", "seq": 7}}, "history": "fixture"}, 502, ""},
		{"null index", map[string]any{"total": 0, "inputs": nil, "history": "fixture"}, 502, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := wireNode(t, func(p json.RawMessage) any { return c.response })
			req := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items?user_inputs=1", nil)
			req.SetPathValue("sid", "s1")
			w := httptest.NewRecorder()
			(&Hub{}).sessionItems(w, req, m)
			if w.Code != c.status {
				t.Fatalf("got %d %s, want %d", w.Code, w.Body, c.status)
			}
			if c.status == 200 {
				var got any
				if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				body, _ := json.Marshal(got)
				var want any
				if err := json.Unmarshal([]byte(c.want), &want); err != nil {
					t.Fatal(err)
				}
				expected, _ := json.Marshal(want)
				if string(body) != string(expected) {
					t.Fatalf("got %s, want %s", body, expected)
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("the input index must not be cached")
				}
			}
		})
	}
}

// The private export can distinguish a strict local read from a cached reply or
// a terminal-only runtime's otherwise valid placeholder page.
func TestStrictExportTranscriptHubContract(t *testing.T) {
	for _, strict := range []bool{false, true} {
		for _, nodeAck := range []bool{false, true} {
			t.Run(fmt.Sprintf("strict=%t/node-ack=%t", strict, nodeAck), func(t *testing.T) {
				m := wireNodeRPC(t, func(_ context.Context, method string, raw json.RawMessage) (any, error) {
					var request map[string]any
					if err := json.Unmarshal(raw, &request); err != nil {
						return nil, err
					}
					if (request["strict_read"] == true) != strict || request["session_id"] != "s1" {
						t.Errorf("incorrect strict request: %s %v", method, request)
					}
					item := proto.Item{ID: "i#0", Seq: 1, Role: "assistant", Kind: "text", Text: "complete"}
					if method == "session.item" {
						if request["item_id"] != item.ID {
							t.Errorf("wrong full item id: %v", request)
						}
						return struct {
							proto.Item
							StrictRead      bool `json:"strict_read,omitempty"`
							SourceTextBytes int  `json:"source_text_bytes,omitempty"`
						}{item, nodeAck, len(item.Text)}, nil
					}
					return map[string]any{"items": []proto.Item{item}, "has_more": false,
						"history": "fixture", "from_seq": 0, "to_seq": 1, "strict_read": nodeAck}, nil
				})
				h := &Hub{}
				for _, target := range []struct {
					path string
					read func(http.ResponseWriter, *http.Request, *Machine)
				}{
					{"/items", h.sessionItems},
					{"/items/i%230/full", h.sessionItemFull},
				} {
					req := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1"+target.path, nil)
					if strict {
						req.URL.RawQuery = "strict=1"
					}
					req.SetPathValue("sid", "s1")
					req.SetPathValue("iid", "i#0")
					w := httptest.NewRecorder()
					target.read(w, req, m)
					if strict && !nodeAck {
						if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "node_outdated") {
							t.Fatalf("unsupported read yielded %d: %s", w.Code, w.Body)
						}
						continue
					}
					if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "complete") ||
						(strict && !strings.Contains(w.Body.String(), `"strict_read":true`)) {
						t.Fatalf("unexpected wire response %d: %s", w.Code, w.Body)
					}
				}
			})
		}
	}
}

func TestSessionItemsKeepsPayloadReferencesOnCoveredHTTPPage(t *testing.T) {
	from, to := 12, 13
	m := wireNode(t, func(json.RawMessage) any {
		return itemframes.Page{Span: itemSpan{History: "generation", FromSeq: &from, ToSeq: &to}, Items: []proto.Item{{
			ID: "result", Seq: to, Kind: proto.KindToolResult, Text: strings.Repeat("a", 4096), FullSize: 8192, Stored: &proto.StoredItem{ItemID: "result", History: "generation"},
		}}}
	})
	req := httptest.NewRequest("GET", "/api/v1/sessions/m1/s1/items?turns=6&lazy_images=1", nil)
	req.SetPathValue("sid", "s1")
	req.Header.Set(featuresHeader, proto.FeatureSessionItemUpserts)
	w := httptest.NewRecorder()
	(&Hub{}).sessionItems(w, req, m)
	var page itemframes.Page
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Partial || page.History != "generation" || *page.ToSeq != to || len(page.Items) != 1 || page.Items[0].FullSize != 8192 || page.Items[0].Stored == nil || page.Items[0].Stored.Complete {
		t.Fatalf("HTTP %d partial=%t items=%d", w.Code, page.Partial, len(page.Items))
	}
}
