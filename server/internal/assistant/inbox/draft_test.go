package inbox

import "testing"

func TestQuotesAny(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text, want string
	}{
		{"他觉得供应商不太可靠，先别答应。", "觉得供应商不太可靠"},
		{"他觉得供应商 不太 可靠", "觉得供应商不太可靠"},
		{"供应商挺好", ""},
		{"好的", ""},
	} {
		if got := quotesAny(c.text, []string{"好的", "觉得供应商不太可靠"}); got != c.want {
			t.Errorf("%q: %q, want %q", c.text, got, c.want)
		}
	}
}
