package handoffnote

import (
	"github.com/shannon0321/jarvis/server/internal/proto"
	"strings"
	"testing"
)

func TestHandoffAgesOnlyConsumedPairsWithinTheirSource(t *testing.T) {
	t.Parallel()
	var n Note
	n.AppendSpan([]proto.Item{hUser(1, "first"), hTool(2, "a", "read", "{}"), hResult(3, "a", "ok\n"+strings.Repeat("old-data", 1000), false, exitCode(0)), hSaid(4, "done"), hUser(5, "now"), hTool(6, "b", "read", "{}"), hResult(7, "b", "error evidence"+strings.Repeat("x", 5000), true, exitCode(1))}, "original")
	text := Build(n)
	if strings.Contains(text, "old-data") || !strings.Contains(text, "item_id") || !strings.Contains(text, "original") || !strings.Contains(text, "error evidence") {
		t.Fatal(text)
	}
	if !strings.Contains(n.Items[2].Text, "old-data") {
		t.Fatal("native bytes mutated")
	}
}
