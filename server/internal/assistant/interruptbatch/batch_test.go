package interruptbatch

import (
	"testing"
	"time"
)

func TestABatchCountsEachTaskOnceAsItsLatestCutSays(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	cuts := []Cut{
		{Receipt: "r1", TodoID: "a", Title: "Export", Machine: "box", Cause: "model_error", Resolution: "resumed", At: t0},
		{Receipt: "r2", TodoID: "b", Title: "Import", Machine: "box", Cause: "model_error", Resolution: Pending, At: t0.Add(time.Minute)},
		{Receipt: "r3", TodoID: "a", Title: "Export", Machine: "box", Cause: "model_error", Resolution: "rerouted", At: t0.Add(2 * time.Minute)},
	}
	if Distinct(cuts) != 2 {
		t.Fatalf("distinct %d", Distinct(cuts))
	}
	b := Of(cuts)
	if b.Cause != "model_error" || b.Machine != "box" || b.Total != 2 || b.Pending != 1 || b.Resolved != 1 ||
		len(b.Tasks) != 2 || b.Tasks[0].Receipt != "r2" || b.Tasks[1].Receipt != "r3" || b.Tasks[1].At != "2026-11-10T09:02:00Z" {
		t.Fatalf("batch %+v", b)
	}
	cuts[1].Machine = "desk"
	if Of(cuts).Machine != "" {
		t.Fatal("a batch over several computers names one")
	}
}

func TestFeedProjectsOnlyChangedInterruptionsAndPreservesUnownedFields(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	var f Feed
	f.Add("r1", "a", at, []byte(`{"state":"interrupted","title":"Read","error":"offline","group":"missing","batch":{"total":9},"files":[{"future":9007199254740993}],"extra":{"keep":false}}`))
	f.Add("r2", "b", at, []byte(`{"state":"interrupted","title":"Write","cause":"model_error","resolution":"pending"}`))
	f.Add("r3", "a", at.Add(time.Minute), []byte(`{"state":"done"}`))
	f.Add("bad", "c", at, []byte(`{"state":"interrupted"`))
	bodies := f.Project(func(_ Cut, wentOn bool) string {
		if wentOn {
			return "resumed"
		}
		return Pending
	}, func(message string) string {
		if message != "offline" {
			t.Fatalf("unexpected legacy cause %q", message)
		}
		return "model_error"
	})
	r, ok := Read(bodies["r1"])
	if !ok || len(bodies) != 1 || r.Cause != "model_error" || r.Group != "" || r.Batch != nil || r.Resolution != "resumed" {
		t.Fatalf("projection %s", bodies)
	}
	if string(r.Other) != `{"files":[{"future":9007199254740993}],"extra":{"keep":false}}` {
		t.Fatalf("unowned fields %s", r.Other)
	}
}
