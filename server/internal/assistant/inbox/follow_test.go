package inbox

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

const inboxNowContractPath = "../../../../spec/fixtures/inbox/now.json"

type inboxNowContractCase struct {
	Name  string `json:"name"`
	Input struct {
		Item InboxItem `json:"item"`
	} `json:"input"`
	Expected struct {
		Now     string `json:"now"`
		Section string `json:"section"`
	} `json:"expected"`
}

func readInboxNowContract(t *testing.T) []inboxNowContractCase {
	t.Helper()
	raw, err := os.ReadFile(inboxNowContractPath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []inboxNowContractCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatalf("%s has no cases", inboxNowContractPath)
	}
	return fixture.Cases
}

// The manager and the apps share this table: the manager computes the key and section, the apps put the key in words.
func TestInboxNowContract(t *testing.T) {
	for _, tc := range readInboxNowContract(t) {
		t.Run(tc.Name, func(t *testing.T) {
			it := tc.Input.Item
			// The fixture's now is what an app receives, never an input to the manager's computation.
			it.Now, it.Status = "", ""
			if got := it.nowKey(); got != tc.Expected.Now {
				t.Fatalf("nowKey = %q, want %q", got, tc.Expected.Now)
			}
			if got := it.status(); got != tc.Expected.Section {
				t.Fatalf("status = %q, want %q", got, tc.Expected.Section)
			}
			listed := it.listed()
			if listed.Now != tc.Expected.Now {
				t.Fatalf("listed now = %q, want %q", listed.Now, tc.Expected.Now)
			}
			if listed.Status != tc.Expected.Section {
				t.Fatalf("listed status = %q, want %q", listed.Status, tc.Expected.Section)
			}
		})
	}
}

func TestInboxNowUnknownDoneByUsesAppFallback(t *testing.T) {
	doneAt := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	for _, doneBy := range []string{"", "from_a_newer_manager"} {
		it := &InboxItem{Tier: TierAction, DoneAt: &doneAt, DoneBy: doneBy}
		if got := it.nowKey(); got != "" {
			t.Fatalf("done_by %q: nowKey = %q, want an empty app-fallback key", doneBy, got)
		}
		if got := it.status(); got != "" {
			t.Fatalf("done_by %q: status = %q, want done", doneBy, got)
		}
	}
}
