package apierr

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The node words a failed launch in its own language. A person reads it in theirs, a model in English, and both read
// which launcher it was and how it ended.
func TestAFailedLaunchIsWordedForItsReader(t *testing.T) {
	const detail = "exit status 1 after 1.2s: network check failed"
	data := map[string]any{"delivered": "none", "launcher": "work", "detail": detail}
	raw, _ := json.Marshal(data)
	english := "“work” ended before the Agent started (" + detail + "). Nothing was sent. Check that launcher on the computer, then try again."
	node := &rpc.Error{Code: proto.CodeLaunchFailed, Data: raw, Message: Sentence(i18n.Default, proto.CodeLaunchFailed, data)}
	for lang, want := range map[i18n.Lang]string{i18n.En: english, i18n.ZhHans: node.Message} {
		rec := httptest.NewRecorder()
		body := call(t, langWriter{rec, lang}, rec, node)
		if rec.Code != http.StatusConflict || body["code"] != proto.CodeLaunchFailed || body["error"] != want ||
			body["detail"] != detail || body["delivered"] != "none" {
			t.Errorf("%s: %d %v", lang, rec.Code, body)
		}
	}
	if got := English(node); got != english {
		t.Errorf("a model reads %q", got)
	}
}
