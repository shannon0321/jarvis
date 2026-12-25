package liveframes

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestListHintsRespectGapsAndSequencedFrames(t *testing.T) {
	for _, test := range []string{"gap", "plain", "overflow"} {
		t.Run(test, func(t *testing.T) {
			var hints ListHints
			if hints.Hold([]byte(`{"revision":"0","type":"sessions_list"}`)) {
				t.Fatal("first hint held")
			}
			for i := range MaxChanged + 1 {
				frame := DetailedHint(fmt.Sprint(i), fmt.Sprint(i+1), []string{fmt.Sprintf(`["m","%d"]`, i)})
				if i == 1 {
					switch test {
					case "gap":
						frame = DetailedHint("unknown", "2", []string{`["another","id"]`})
					case "plain":
						frame = []byte(`{"revision":"2","type":"sessions_list"}`)
					}
				}
				if !hints.Hold(frame) {
					t.Fatal("missed window")
				}
				if test != "overflow" && i == 2 {
					break
				}
			}
			if hints.Hold([]byte(`{"event_seq":12,"revision":"x","type":"sessions_list"}`)) {
				t.Fatal("delayed event cursor")
			}
			if out := string(hints.Flush()); strings.Contains(out, "since") || strings.Contains(out, "changed") || !strings.Contains(out, "revision") {
				t.Fatalf("unsafe hint %s", out)
			}
		})
	}
}

func TestHintsCoalesceOnlyCompleteKnownEnvelopes(t *testing.T) {
	t.Parallel()
	hints := ListHints{next: time.Now().Add(time.Second)}
	for _, frame := range []string{
		`{"revision":"2","future":true,"type":"sessions_list"}`,
		`{"revision":"2","event_seq":0,"type":"sessions_list"}`,
		`{"revision":"2","type":"other"}`,
		`{"revision":"2","type":"other","type":"sessions_list"}`,
		`{"revision":"2","type":"sessions_list"}{}`,
	} {
		if hints.Hold([]byte(frame)) {
			t.Fatalf("coalesced %s", frame)
		}
	}
	if !hints.Hold([]byte(`{ "type" : "sessions_\u006cist", "revision": "3" }`)) {
		t.Fatal("missed a complete hint")
	}
}
