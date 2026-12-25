package apierr

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A refusal a node worded for the apps reaches a model in English when its code has a sentence of ours. What has none
// stays as it is, and so does text that is English already.
func TestEnglishWordsARefusalByItsCode(t *testing.T) {
	const words = "终端正开着一个对话框" // i18n-ignore: a node's own wording
	wrapped := fmt.Errorf("send to box: %w", &rpc.Error{Code: "dialog_open", Message: words})
	if got, want := English(wrapped), "send to box: "+i18n.T(i18n.En, "rpc-errors.dialog_open"); got != want {
		t.Errorf("a known code: %q, want %q", got, want)
	}
	for _, code := range []string{"internal", "a_code_we_do_not_know"} {
		if got := English(&rpc.Error{Code: code, Message: words}); !strings.Contains(got, words) {
			t.Errorf("%s: the only reason there is was dropped: %q", code, got)
		}
	}
	if got := English(&rpc.Error{Code: "dialog_open", Message: "a dialog asks to trust this folder"}); !strings.Contains(got, "trust this folder") {
		t.Errorf("an English message was replaced: %q", got)
	}
	if got := English(errors.New("plain")); got != "plain" {
		t.Errorf("plain error: %q", got)
	}
}
