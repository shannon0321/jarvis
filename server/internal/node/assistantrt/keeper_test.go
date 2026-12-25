package assistantrt

import (
	"slices"
	"testing"
	"time"
)

type keptTestProcess struct{ survives bool }

func (p *keptTestProcess) KeepOnReconnect() bool { return p.survives }

func TestKeeperTransfersOnlyEligibleProcessesAndFencesReplacement(t *testing.T) {
	keeper := NewKeeper[*keptTestProcess, string, string]()
	original := &keptTestProcess{survives: true}
	replacement := &keptTestProcess{survives: true}
	exited := &keptTestProcess{}
	recovering := func(id string) bool { return id == "main" }
	until := time.Unix(100, 0)
	stop := keeper.Keep("before", map[string]*keptTestProcess{"main": original, "ended": exited}, recovering,
		map[string]string{"main": "fallback"}, map[string]time.Time{"launcher": until})
	if !slices.Equal(stop, []*keptTestProcess{exited}) {
		t.Fatalf("processes to stop = %v", stop)
	}
	keeper.Keep("next", map[string]*keptTestProcess{"main": replacement}, recovering, nil, nil)
	keeper.Forget("main", original)
	if keeper.CarryRecovery("main", original, "stale") {
		t.Fatal("a replaced process carried a failure")
	}
	if !keeper.CarryRecovery("main", replacement, "current") {
		t.Fatal("a parked replacement could not carry its failure")
	}
	parked := keeper.Take()
	if len(parked.Processes) != 1 || parked.Processes["main"] != replacement || parked.RecoveryOwners["main"] != "current" {
		t.Fatalf("adopted wrong process or owner: %+v", parked)
	}
	if parked.Fallbacks["main"] != "fallback" || !parked.Unavailable["launcher"].Equal(until) {
		t.Fatalf("reconnect lost recovery metadata: %+v", parked)
	}
	if keeper.CarryRecovery("main", replacement, "stale") || len(keeper.Take().Processes) != 0 {
		t.Fatal("the process could be adopted twice")
	}
}
