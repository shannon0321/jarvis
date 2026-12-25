package conversationlog

import (
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"testing"
)

func TestRelayPageBindsUnknownFieldsToSurvivingIDs(t *testing.T) {
	const fixture = `{"from_seq":0,"more":false,"future":{"rev":9007199254740993},"items":[{"id":"a","label":"old"},{"id":"b","label":"kept"},{"id":"c","label":"retired"}]}`
	var page RelayPage
	if err := json.Unmarshal([]byte(fixture), &page); err != nil {
		t.Fatal(err)
	}
	rows := page.Values()
	page.SetItems([]proto.Item{{ID: "fold", Kind: proto.KindFold}, rows[1]})
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		From   *int `json:"from_seq"`
		More   *bool
		Future struct{ Rev int64 }
		Items  []struct{ ID, Label string }
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.From == nil || *result.From != 0 || result.More == nil || *result.More || result.Future.Rev != 9007199254740993 ||
		len(result.Items) != 2 || result.Items[0].ID != "fold" || result.Items[0].Label != "" || result.Items[1].Label != "kept" {
		t.Fatalf("fold projection: %s", raw)
	}
}
