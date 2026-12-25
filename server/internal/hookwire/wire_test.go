package hookwire

import (
	"encoding/json"
	"testing"
)

func TestDecisionDecodesAnAdditiveResponse(t *testing.T) {
	t.Parallel()
	var d Decision
	err := json.Unmarshal([]byte(`{"action":"deny","reason":"policy","future_field":true}`), &d)
	if err != nil || d.Action != Deny || d.Reason != "policy" {
		t.Fatalf("decision %+v, error %v", d, err)
	}
}
