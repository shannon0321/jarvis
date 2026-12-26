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

// A channel message is rewritten in its text alone, in the whole payload, and keeps some words if it had any.
func TestAChannelMessageIsRewrittenInItsTextAlone(t *testing.T) {
	t.Parallel()
	p := ChannelPayload{ChannelID: "c1", ChannelKind: "im", Kind: "answer", Text: "hello"}
	whole := `{"channel_id":"c1","channel_kind":"im","kind":"answer",`
	for raw, want := range map[string]string{
		whole + `"text":"hi"}`:                 "hi",
		whole + `"text":"hello","more":true}`:  "hello", // a key nobody knows changes nothing
		whole + `"text":" hello\n","chat":""}`: " hello\n",
	} {
		if text, ok := ChannelTransform(p, json.RawMessage(raw)); !ok || text != want {
			t.Errorf("%s: %q %v, want %q", raw, text, ok, want)
		}
	}
	for _, raw := range []string{
		`{"text":"hi"}`, // the rest dropped: the rules after it would not know the channel
		`{"channel_id":"c2","channel_kind":"im","kind":"answer","text":"hi"}`,
		`{"channel_id":"c1","channel_kind":"im","kind":"ask","text":"hi"}`,
		whole + `"text":"hi","attachments":1}`,
		whole + `"text":" \n"}`,
		`{"channel_id":"c1","channel_kind":"im","kind":"answer"}`,
		`["hi"]`, `null`, ``,
	} {
		if text, ok := ChannelTransform(p, json.RawMessage(raw)); ok {
			t.Errorf("%s: took %q", raw, text)
		}
	}
	// Pictures alone have no words to keep.
	pictures := ChannelPayload{ChannelID: "c1", ChannelKind: "im", Attachments: 1}
	if _, ok := ChannelTransform(pictures, json.RawMessage(`{"channel_id":"c1","channel_kind":"im","text":"","attachments":1}`)); !ok {
		t.Error("an empty message could not stay empty")
	}
}
