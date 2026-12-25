package modelcatalog

import (
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"testing"
)

func TestRequestReusesOnlyIdenticalCatalogProbes(t *testing.T) {
	t.Parallel()
	var b Batch
	scope := Scope{Launcher: "sample", Permission: "plan"}
	call := assistantwire.DeviceCall{Device: "a", Method: assistantwire.DeviceLaunchersModels, Params: json.RawMessage(`{"name":"sample","revision":"1"}`)}
	count := 0
	run := func(b *Batch) {
		_, err := Probe(b.Context(t.Context(), scope), call, func() (json.RawMessage, error) { count++; return json.RawMessage("{}"), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		run(&b)
	}
	if count != 1 {
		t.Fatalf("3 probes produced %d reads", count)
	}
	run(new(Batch))
	scope.Permission = "edit"
	run(&b)
	call.Device = "b"
	run(&b)
	call.Params = json.RawMessage(`{"name":"sample","revision":"2"}`)
	run(&b)
	call.Params = json.RawMessage(`{"name":"sample","refresh":true}`)
	run(&b)
	run(&b)
	call.Params = json.RawMessage("{}")
	call.Method = assistantwire.DeviceSessionSend
	run(&b)
	run(&b)
	if count != 9 {
		t.Fatalf("merged distinct operations: %d", count)
	}
}
