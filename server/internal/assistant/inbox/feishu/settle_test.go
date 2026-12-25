package feishu

import "testing"

func TestSettleMessagesReadsWhatIsWhole(t *testing.T) {
	t.Parallel()
	got := settleMessages(`{"more":true,"messages":[{"id":"a","pos":"1","mine":true},{"id":"b","pos":"2","text":"示例`)
	if len(got) != 1 || got[0].ID != "a" || !got[0].Mine {
		t.Fatalf("%+v", got)
	}
	if got := settleMessages(`not json`); got != nil {
		t.Fatalf("%+v", got)
	}
	if !PositionAfter("1000", "999") || PositionAfter("999", "1000") || PositionAfter("x", "1") || PositionAfter("1", "") {
		t.Fatal("PositionAfter")
	}
}
