package codex

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestIsPromptTitleCoversContextBlocksImagesAndMarkdown(t *testing.T) {
	t.Parallel()
	const plain = "Explain how to keep the main checkout current and use a separate worktree for each change."
	const withContext = "<persona-context kind=\"context\" title=\"Quota dashboard\" url=\"persona://session/box/s-prior\" inline_label=\"@Quota dashboard\" inline_start=\"11\">\nAnother session: Quota dashboard\nRecent reply: Split UI and backend changes.\n</persona-context>\n\nPlease check @Quota dashboard context and optimize the quota utilization panel layout and metric labels."
	const withMarkdownContext = "<persona-context kind=\"context\" title=\"Trace review\" url=\"persona://session/box/s-trace\" inline_label=\"@Trace review\" inline_start=\"0\">\nAnother session: Trace review\nRecent reply: Summary below.\n\n---\n\n## Part One: Trace Sandbox Evaluation Status\n\n**Conclusion: All code changes and evaluator configs are merged and only the final service reload remains.**\n</persona-context>\n\n@Trace review please verify whether the reported issue is real."
	const shortWithImage = "Check why this chart is clipped\n\n<attached_images>\n/work/uploads/shot.jpg\n</attached_images>"
	const markdownPrompt = "## Task Summary\n\n**Fix** the export layout so wide tables and attached screenshots stay aligned."

	cases := []struct {
		name, title, first string
		want               bool
	}{
		{"plain exact", plain, plain, true},
		{"plain unicode ellipsis", "Explain how to keep the main checkout current and use a sep…", plain, true},
		{"plain ascii ellipsis", "Explain how to keep the main checkout current and use a sep...", plain, true},
		{"context stripped preview", "Please check @Quota dashboard context and optimize the quot…", withContext, true},
		{"context raw prefix preview", `<persona-context kind="context" title="Quota dashboard" url=…`, withContext, true},
		{"context embedded markdown preview", "Part One: Trace Sandbox Evaluation Status Conclusion: All c…", withMarkdownContext, true},
		{"context title attribute as custom title", "Quota dashboard", withContext, false},
		{"short prompt with attached images", "Check why this chart is clipped", shortWithImage, true},
		{"markdown stripped preview", "Task Summary Fix the export layout so wide tables and attac…", markdownPrompt, true},
		{"custom title", "Worktree maintenance", plain, false},
		{"unmarked prefix", "Explain how to keep the main checkout current", plain, false},
		{"short unrelated ellipsis", "Quota panel…", withContext, false},
		{"empty first", "Explain how to keep the main checkout…", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsPromptTitle(tc.title, tc.first); got != tc.want {
				t.Fatalf("IsPromptTitle(%q, ...) = %v, want %v", tc.title, got, tc.want)
			}
		})
	}
}

// A thread whose first message is a peer Agent's is titled by its sender's words, clipped, never by Persona's
// message-source block, envelope or note in front of them; Persona's naming may replace that title.
func TestPromptTitleOfAPeerMessageIsItsSendersWords(t *testing.T) {
	t.Parallel()
	const preview = "<persona-context kind=\"message-source\" title=\"\">\n{\"kind\":\"conversation\",\"conversation_id\":\"sess-a\",\"title\":\"a\",\"relay_id\":\"persona-a2a-x\"}\n</persona-context>\n" +
		"<persona-envelope>{\"v\":1,\"id\":\"persona-a2a-x\",\"channel\":\"a2a\",\"kind\":\"peer_message\",\"from_session\":\"sess-a\",\"title\":\"a\",\"machine\":\"e2e\"}</persona-envelope>\n" +
		"(Persona: this message comes from your peer, the Agent session “a”.)\n\nPlease write result.txt with two lines, then send me both values."
	var s companionSession
	if !s.promptTitleLocked(preview) || s.row.Title != "Please write result.txt with two lines, …" || s.row.TitleSource != proto.TitleSourcePrompt {
		t.Fatalf("title = %q (%v)", s.row.Title, s.row.TitleSource)
	}
	if s.promptTitleLocked("Fix the export layout") || s.row.Title != "Please write result.txt with two lines, …" {
		t.Fatalf("a later message retitled the session: %q", s.row.Title)
	}
}
