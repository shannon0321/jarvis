package reuse

import (
	"strings"
	"unicode/utf8"
)

// TitleSimilarity is how alike two short titles are: the Dice coefficient of their character bigrams (spaces and
// punctuation dropped, letters folded), 0 to 1.
func TitleSimilarity(a, b string) float64 {
	ga, gb := bigrams(a), bigrams(b)
	if len(ga) == 0 || len(gb) == 0 {
		return 0
	}
	common := 0
	left := map[string]int{}
	for _, g := range gb {
		left[g]++
	}
	for _, g := range ga {
		if left[g] > 0 {
			left[g]--
			common++
		}
	}
	return 2 * float64(common) / float64(len(ga)+len(gb))
}

func bigrams(s string) []string {
	var r []rune
	for _, c := range strings.ToLower(s) {
		if c == ' ' || c == '\t' || utf8.RuneLen(c) == 1 && !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') ||
			strings.ContainsRune("，。、：；！？「」（）《》【】·…—", c) { // i18n-ignore: CJK punctuation a title is compared without
			continue
		}
		r = append(r, c)
	}
	out := make([]string, 0, len(r))
	for i := 0; i+1 < len(r); i++ {
		out = append(out, string(r[i:i+2]))
	}
	return out
}

// SameModel reports whether two model names are one model: a context size in brackets does not count, and a name that is
// not known is no difference.
func SameModel(a, b string) bool {
	base := func(name string) string {
		name, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(name)), "[")
		return name
	}
	a, b = base(a), base(b)
	return a == "" || b == "" || a == b
}
