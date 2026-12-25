package sessionstream

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTextObservationsSurviveChunkingGrowthAndReplacement(t *testing.T) {
	streams := Text{}
	last := ""
	for _, next := range []string{"hello", "hello world", strings.Repeat("猫\n", 23000), "a different reply", ""} {
		var completed int
		for patch := range proto.TextPatches(last, next) {
			wire, err := json.Marshal(proto.SessionTextPatch{SessionID: "example", TextPatch: patch})
			if err != nil || len(wire) > 65536 {
				t.Fatalf("frame bytes=%d error=%v", len(wire), err)
			}
			if got, ok := streams.Apply("example", patch); ok {
				completed++
				if got != next {
					t.Fatalf("wrong restored observation, bytes=%d", len(got))
				}
			}
		}
		if completed != 1 {
			t.Fatalf("complete observations=%d", completed)
		}
		last = next
	}
	if _, ok := streams.Apply("example", proto.TextPatch{Offset: 5, Text: "oops"}); ok {
		t.Fatal("accepted an append without its prefix")
	}
}
