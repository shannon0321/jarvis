package settingslist

import (
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"strings"
	"testing"
	"time"
)

func TestDirectoryDoesNotExposeValues(t *testing.T) {
	t.Parallel()
	settings := []assistantwire.Setting{{Key: "app.test", Current: "private", Value: "example", Actions: []string{"get"}}, {Key: "other"}}
	var book readview.Book
	out, err := (Query{Prefix: "app."}).Render(settings, book.Bind(t.Context(), "reader"), time.Unix(100, 0))
	if err != nil || strings.Contains(out, "private") || strings.Contains(out, "example") || strings.Contains(out, "other") || !strings.Contains(out, "app.test get") {
		t.Fatal(out, err)
	}
}

func TestIndexGroupsDomainsWithoutValues(t *testing.T) {
	t.Parallel()
	settings := []assistantwire.Setting{
		{Key: "ui.theme", Current: "dark"}, {Key: "assistant.notes", Current: "secret note"}, {Key: "assistant.launcher"},
		{Key: "assistant.machine"}, {Key: "assistant.inbox_post"}, {Key: "launchers"},
	}
	var book readview.Book
	out, err := (Query{}).Render(settings, book.Bind(t.Context(), "reader"), time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"- assistant: 4 keys (assistant.inbox_post, assistant.launcher, assistant.machine, …)",
		"- launchers: 1 key (launchers)",
		"- ui: 1 key (ui.theme)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("index lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "dark") || strings.Contains(out, "secret note") || strings.Contains(out, "assistant.notes") {
		t.Fatalf("index shows a value or more keys than it names:\n%s", out)
	}
}
