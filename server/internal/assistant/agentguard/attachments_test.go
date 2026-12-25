package agentguard

import (
	"path"
	"slices"
	"testing"
)

func TestSavedAttachmentAgyUserUploaded(t *testing.T) {
	t.Parallel()
	const (
		convID  = "826ce900-82df-4afe-bcea-5b666dd48055"
		otherID = "11111111-2222-4333-8444-555555555555"
		home    = "/home/me"
		real    = "/srv/home/me"
		uploads = "/home/me/.persona/uploads/"
	)

	allow := []struct {
		name string
		self string
		raw  string
	}{
		{"agy default home", "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/uploaded_media_1795942602267.jpg"},
		{"agy real home", "agy-" + convID, "/srv/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/uploaded_media_1795942602267.jpg"},
		{"agy nested upload", "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/sub/shot.png"},
		{"desktop agy upload", "desktop-agy-" + convID, "/home/me/.gemini/antigravity/brain/" + convID + "/.user_uploaded/shot.png"},
		{"claude images", convID, "/tmp/claude-1000/-home-me/" + convID + "/images/1.png"},
		{"persona uploads", "agy-" + convID, "/home/me/.persona/uploads/2026-11-29/shot.png"},
	}
	for _, tc := range allow {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if !SavedAttachment(uploads, home, real, tc.self, path.Clean(tc.raw)) {
				t.Fatalf("expected %q to be allowed for %q", tc.raw, tc.self)
			}
		})
	}

	deny := []struct {
		name string
		home string
		real string
		self string
		raw  string
	}{
		{"other conversation upload", home, real, "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + otherID + "/.user_uploaded/a.jpg"},
		{"same conversation transcript", home, real, "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.system_generated/logs/transcript_full.jsonl"},
		{"same conversation root artifact", home, real, "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/notes.md"},
		{"bare .user_uploaded dir", home, real, "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded"},
		{"bare .user_uploaded trailing slash", home, real, "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/"},
		{"path traversal to sibling", home, real, "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/../.system_generated/logs/transcript.jsonl"},
		{"path traversal to other conv", home, real, "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/../../" + otherID + "/.user_uploaded/a.jpg"},
		{"unanchored /tmp brain dir", home, real, "agy-" + convID, "/tmp/evil/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/a.jpg"},
		{"non-agy caller accessing agy upload", home, real, convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/a.jpg"},
		{"agy caller accessing desktop dir", home, real, "agy-" + convID, "/home/me/.gemini/antigravity/brain/" + convID + "/.user_uploaded/a.jpg"},
		{"invalid agy id", home, real, "agy-../escape", "/home/me/.gemini/antigravity-cli/brain/../escape/.user_uploaded/a.jpg"},
		{"empty homes fail closed", "", "", "agy-" + convID, "/home/me/.gemini/antigravity-cli/brain/" + convID + "/.user_uploaded/a.jpg"},
	}
	for _, tc := range deny {
		t.Run("deny/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if SavedAttachment(uploads, tc.home, tc.real, tc.self, path.Clean(tc.raw)) {
				t.Fatalf("expected %q to be denied for %q", tc.raw, tc.self)
			}
		})
	}
}

// A file's tag names it whole, whatever its name has in it; a path in the words ends at a space or punctuation.
func TestMentionedPaths(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		`Read this` + "\n" + `<persona-file kind="file" path="/home/me/.persona/uploads/2026-11-15/Q4 report (final), v2.pdf" name="Q4 report (final), v2.pdf" size="86"/>`: {
			"/home/me/.persona/uploads/2026-11-15/Q4 report (final), v2.pdf"},
		`<persona-file kind="file" path="/home/me/.persona/uploads/2026-11-15/a&amp;b.xlsx" name="a&amp;b.xlsx"/> and /tmp/c.txt.`: {
			"/home/me/.persona/uploads/2026-11-15/a&b.xlsx", "/tmp/c.txt"},
		`<jarvis-file kind="video" path="~/clip 1.mov"/>`: {"~/clip 1.mov"},
		`<persona-file kind="file" name="no path"/>`:      nil,
	} {
		if got := MentionedPaths(text); !slices.Equal(got, want) {
			t.Errorf("%s\n got %q\nwant %q", text, got, want)
		}
	}
	for _, delimiter := range []string{" ", "（", "：", "，", "、", "\""} {
		for _, ending := range []string{" ", "）", "，", "。", "；", "、", "\""} {
			if got := MentionedPaths("file" + delimiter + "/tmp/upload.txt" + ending + "next"); !slices.Equal(got, []string{"/tmp/upload.txt"}) {
				t.Errorf("delimiters %q %q: %v", delimiter, ending, got)
			}
		}
	}
}
