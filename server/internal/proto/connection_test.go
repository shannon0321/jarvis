package proto

import (
	"strings"
	"testing"
)

func TestNativeDecisionHasOnlyTwoExactFields(t *testing.T) {
	good := `{"allow":true,"action":"` + strings.Repeat("a", 64) + `"}`
	if !ExactConnectionDecision([]byte(good)) {
		t.Fatal("valid")
	}
	for _, bad := range []string{good + good, strings.Replace(good, "allow", "Allow", 1), `{"always":false,` + good[1:], `{"allow":false,` + good[1:], `{"allow":true}`} {
		if ExactConnectionDecision([]byte(bad)) {
			t.Fatal("mixed decision")
		}
	}
}
