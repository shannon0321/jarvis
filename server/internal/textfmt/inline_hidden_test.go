package textfmt

import (
	"strings"
	"testing"
)

func TestSearchMarkdownHidesInlineScriptAndStyle(t *testing.T) {
	cases := []struct{ input, want string }{
		{`Visible <script>hidden_script_needle</script> answer`, "Visible answer"},
		{`Visible <STYLE media="screen">hidden_style_needle</STYLE> answer`, "Visible answer"},
		{`Visible <script class="x">hidden **formatted** and ` + "`code`" + ` <b>body</b></script> answer`, "Visible answer"},
		{`Visible <script/>hidden</script> answer`, "Visible answer"},
		{`Visible <script><!-- </script> --> answer`, "Visible --> answer"},
		{"Visible <script>hidden\n\nstill hidden\n\n</script> answer", "Visible\nanswer"},
		{"Visible <script>hidden\n\nlast hidden", "Visible"},
		{"Visible <script>hidden\n\n<div>\n</script>after\n</div>\n\nvisible", "Visible\nafter\nvisible"},
		{`Visible <script>hidden</style>still hidden</script> after`, "Visible after"},
		{`Visible <b title="<script>">safe</b> after`, "Visible safe after"},
		{`Visible <b>important</b> answer`, "Visible important answer"},
		{"Show `<script>example</script>` now", "Show <script>example</script> now"},
		{"```html\n<script>example</script>\n```", "<script>example</script>"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			if got := SearchMarkdown(tc.input); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSearchMarkdownKeepsOrdinaryPreviewUnchanged(t *testing.T) {
	input := `Visible <script>script_text</script> after`
	if got := PlainMarkdown(input); !strings.Contains(got, "script_text") {
		t.Fatalf("ordinary preview behavior changed: %q", got)
	}
}

func TestTranscriptProseStripsPersonaEnvelopes(t *testing.T) {
	full := "<persona-envelope>{\"v\":1,\"channel\":\"supervision\",\"kind\":\"supervise\"}</persona-envelope>\nVisible text"
	if got := TranscriptProse(full); got != "Visible text" {
		t.Fatalf("TranscriptProse(full) = %q, want %q", got, "Visible text")
	}
	clipped := "Visible text\n<persona-envelope>{\"v\":1,\"channel\":\"supervision\""
	if got := TranscriptProse(clipped); got != "Visible text" {
		t.Fatalf("TranscriptProse(clipped) = %q, want %q", got, "Visible text")
	}
}

func TestSupervisionFrameEndsBothLiveAndStoredReplies(t *testing.T) {
	t.Parallel()
	for _, frame := range []string{"<persona-supervision task=\"example\"/>", `<persona-envelope>{"v":1,"channel":"supervision","kind":"supervise"}</persona-envelope>`} {
		text := "Ready.\nuser\n" + frame + "\nInvented result"
		if live, stored := LiveReply(text), ReplyPreview(text); live != "Ready." || stored != live {
			t.Errorf("live=%q stored=%q", live, stored)
		}
	}
}

func TestReplyCanNameAFrameWithoutOpeningOne(t *testing.T) {
	t.Parallel()
	const report = "The example `user\\n<USER_REQUEST>` names the frame. See `<ADDITIONAL_METADATA>`."
	if got, cut := CutPromptEcho(report); cut || got != report {
		t.Fatalf("clipped the explanation: %q", got)
	}
	if got, cut := CutPromptEcho(report + "\nuser\n<USER_REQUEST>private"); !cut || got != report {
		t.Fatalf("missed the next frame: %q", got)
	}
}
