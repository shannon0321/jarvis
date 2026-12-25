package assistant

import (
	"strings"
	"testing"
)

func TestInboxDraftChangesOnlyTheReplyLanguage(t *testing.T) {
	render := func(locale string) string {
		h := goldenInbox(t)
		model, calls := captureModel(t, "Draft body")
		h.in.models[purposeDraft] = model
		h.f.hello.Locale = locale
		it := goldenItems(t)["dm"]
		putItems(t, h.Service, it)
		if _, err := h.inbox.DraftReply(t.Context(), it.ID, ""); err != nil {
			t.Fatal(err)
		}
		return onlyCall(t, calls()).System
	}
	chinese, english := render("zh-Hans"), render("en")
	if !strings.Contains(chinese, "Simplified Chinese if unclear") ||
		english != strings.Replace(chinese, "Simplified Chinese if unclear", "English if unclear", 1) {
		t.Fatal("locale should change only the draft's fallback reply language")
	}
}
