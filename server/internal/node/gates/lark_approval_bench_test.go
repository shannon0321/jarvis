package gates

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func BenchmarkGateWrite(b *testing.B) {
	config := []proto.CommandGate{{Command: "ex", Script: "example/scripts/ex.sh"}, {Command: "ex2"}}
	gate := New(Dependencies{})
	cmd := `for i in 1 2; do ex GET /messages/$i; done`
	b.ReportAllocs()
	for b.Loop() {
		for _, g := range config {
			gate.gateWrite([]proto.CommandGate{g}, cmd)
		}
		gate.gateWrite(config, cmd)
	}
}
