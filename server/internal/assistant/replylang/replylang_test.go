package replylang

import "testing"

func TestResolve(t *testing.T) {
	for _, c := range []struct{ setting, locale, want string }{
		{"", "zh-Hans", ""},
		{"", "en", "English"},
		{"", "", ""},
		{"English", "zh-Hans", "English"},
		{"Simplified Chinese", "en", "Simplified Chinese"},
		{"Klingon", "en", "English"}, // an unknown value is not a choice
	} {
		if got := Resolve(c.setting, c.locale); got != c.want {
			t.Errorf("Resolve(%q, %q) = %q, want %q", c.setting, c.locale, got, c.want)
		}
	}
}

func TestSet(t *testing.T) {
	if Set("") || Set("Klingon") || !Set("English") {
		t.Fatal("Set must be true for the choices only")
	}
}

// A task's own explicit reply direction wins over the setting; a language asked of the product does not.
func TestATasksReplyDirectionWins(t *testing.T) {
	for text, want := range map[string]string{
		"STRICT LANGUAGE RULE: Write ALL responses, progress summaries, commit messages and reports 100% in English ONLY.": "English",
		"Reply in English.":                        "English",
		"Please respond only in English":           "English",
		"Reply language: English":                  "English",
		"全程用英文回复。":                                 "English",
		"汇报请用英语":                                   "English",
		"请用中文回复":                                   "Simplified Chinese",
		"Answer in Simplified Chinese when done":   "Simplified Chinese",
		"The UI must be in English only":           "",
		"Write the docs in English":                "",
		"Do not reply in English":                  "",
		"不要用英文回复":                                  "",
		"Reply in English. Then reply in Chinese.": "",
		"Add en and zh-Hans strings":               "",
	} {
		if got := Requested(text); got != want {
			t.Errorf("Requested(%q) = %q, want %q", text, got, want)
		}
	}
	if got := ForTask("Simplified Chinese", "Fix the bug", "reply in English"); got != "English" {
		t.Errorf("ForTask = %q", got)
	}
	if got := ForTask("", "Fix the bug"); got != "" {
		t.Errorf("ForTask without a direction = %q", got)
	}
}
