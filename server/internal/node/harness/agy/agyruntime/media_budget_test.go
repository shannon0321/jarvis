package agyruntime

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestMediaBudgetNoticesFireOncePerShare(t *testing.T) {
	t.Parallel()
	budget := int64(DefaultMediaBudget)
	if notice, level := mediaNotice(budget*49/100, budget, mediaNoticeNone); notice != "" || level != mediaNoticeNone {
		t.Fatalf("below the warning share: %q, %d", notice, level)
	}
	warn, level := mediaNotice(budget*55/100, budget, mediaNoticeNone)
	if level != mediaNoticeWarned || !strings.Contains(warn, "Stop reading raw images") || !strings.Contains(warn, "54%") {
		t.Fatalf("warning: %q, %d", warn, level)
	}
	if again, same := mediaNotice(budget*70/100, budget, level); again != "" || same != level {
		t.Fatalf("the warning came twice: %q", again)
	}
	hard, level := mediaNotice(budget*85/100, budget, level)
	if level != mediaNoticeHard || !strings.Contains(hard, "successor") || !strings.Contains(hard, "24.0 MiB") {
		t.Fatalf("hard: %q, %d", hard, level)
	}
	if again, _ := mediaNotice(budget, budget, level); again != "" {
		t.Fatalf("the hard notice came twice: %q", again)
	}
	if direct, level := mediaNotice(budget*90/100, budget, mediaNoticeNone); level != mediaNoticeHard || !strings.Contains(direct, "successor") {
		t.Fatalf("a conversation past both shares at once gets the hard notice only: %q", direct)
	}
}

func TestTheMediaLedgerCountsTheConversationsPictures(t *testing.T) {
	t.Parallel()
	history := []proto.Item{
		{Kind: proto.KindText, Text: "look"},
		{Kind: proto.KindImage, Image: &proto.Image{Lazy: true, Size: 9 << 20}},
		{Kind: proto.KindImage, Image: &proto.Image{Lazy: true, Size: 9 << 20}},
	}
	r := &Runtime{cfg: RuntimeConfig{MediaBudget: DefaultMediaBudget, History: func(id string) (*agy.Projection, error) {
		if id != "conv" {
			t.Fatalf("history of %q", id)
		}
		return new(agy.Projection).WithItems(history), nil
	}}}
	s := row{nativeRow: nativeRow{Conversation: "conv"}}
	if notice, level, _ := r.inputNotices(s, 0); level != mediaNoticeWarned || notice == "" {
		t.Fatalf("18 MiB of 24: %q, %d", notice, level)
	}
	s.MediaNotice = mediaNoticeHard
	if notice, _, _ := r.inputNotices(s, 0); notice != "" {
		t.Fatalf("a conversation told already: %q", notice)
	}
	if MediaBudget(func(string) string { return "1048576" }) != 1<<20 || MediaBudget(func(string) string { return "x" }) != DefaultMediaBudget {
		t.Fatal("budget configuration")
	}
}

// A compaction takes the pictures before it out of the requests. A conversation that holds none after one is not told to
// stop, whatever its history shows, and is told again once new ones fill the budget.
func TestACompactionStartsThePictureCountAgain(t *testing.T) {
	t.Parallel()
	look := func(mib int) proto.Item {
		return proto.Item{Kind: proto.KindImage, Image: &proto.Image{Lazy: true, Size: mib << 20}}
	}
	var history []proto.Item
	r := &Runtime{cfg: RuntimeConfig{MediaBudget: DefaultMediaBudget, History: func(string) (*agy.Projection, error) { return new(agy.Projection).WithItems(history), nil }}}
	s := row{nativeRow: nativeRow{Conversation: "conv"}}
	for _, step := range []struct {
		name   string
		add    proto.Item
		level  int
		notice string
	}{
		{"22 MiB of 24", look(22), mediaNoticeHard, "successor"},
		{"compacted", proto.Item{Kind: proto.KindNotice, Compact: &proto.Compact{Trigger: "auto"}}, mediaNoticeNone, ""},
		{"9 MiB since", look(9), mediaNoticeNone, ""},
		{"13 MiB since", look(4), mediaNoticeWarned, "Stop reading raw images"},
		{"14 MiB since", look(1), mediaNoticeWarned, ""},
	} {
		history = append(history, step.add)
		notice, level, _ := r.inputNotices(s, 0)
		if level != step.level || !strings.Contains(notice, step.notice) || (step.notice == "") != (notice == "") {
			t.Errorf("%s: level %d with %.60q, want %d with %q", step.name, level, notice, step.level, step.notice)
		}
		s.MediaNotice = level
	}
}
