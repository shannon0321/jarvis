package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// titleTopic takes markdown only for syntax at the start of a line and a paired inline wrap; the same characters
// mid-line are text (#3869). Tag blocks keep coming out whole.
func TestTitleTopic(t *testing.T) {
	for in, want := range map[string]string{
		"修复 C# 编译错误":                     "修复 C# 编译错误",
		"A* 寻路":                          "A* 寻路",
		"跟进 #3471":                       "跟进 #3471",
		"a>b":                            "a>b",
		"### 修复 C#":                      "修复 C#",
		"> 引用风格标题":                       "引用风格标题",
		"- 待办":                           "待办",
		"+ 加号列表":                         "加号列表",
		">x 无空格引用":                       "x 无空格引用",
		"`code` 包裹":                      "code 包裹",
		"**加粗**标题":                       "加粗标题",
		"**没闭合的加粗":                       "**没闭合的加粗", // a lone marker is not a wrap
		"`只有左反引号":                        "`只有左反引号",
		"⏰ 定时任务":                         "定时任务",
		"提醒 ⏰ 开会":                        "提醒 ⏰ 开会", // the clock only goes at the start of a line
		`<at id="u1">某人</at> 跟进`:         "跟进",
		`<at>某人 跟进`:                      `<at>某人 跟进`, // a tag without its closing pair is not a block, and the > stays
		"# A\n- B\n* C#":                 "A B C#",
		"> - 嵌套的引用列表":                    "嵌套的引用列表",
		"- # 修复 #3471":                   "修复 #3471",
		">>>> 多层引用":                      "多层引用",
		"####### 七级井号":                   "####### 七级井号", // seven hashes are not a heading
		"##no-space":                     "##no-space",
		strings.Repeat(">", 20000) + "x": "x", // a long quote chain is one anchored, linear match
		strings.Repeat("修", 20):          strings.Repeat("修", maxTitleTopic),
	} {
		if got := titleTopic(in); got != want {
			t.Errorf("titleTopic(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstSentenceTitle(t *testing.T) {
	for _, tc := range []struct {
		in   string
		max  int
		want string
	}{
		{"搜索的时候搜索框和顶栏叠在一起了。顺便看看弹窗", 14, "搜索的时候搜索框和顶栏叠在一"},
		{"Fix login crash. Also check logs", 32, "Fix login crash"},
		{"\n# **帮我**看下发布进度！\n第二行", 14, "帮我看下发布进度"},
		{"部署进度  \n 示例群", 14, "部署进度"},
		{"", 14, ""},
	} {
		if got := firstSentenceTitle(tc.in, tc.max); got != tc.want {
			t.Errorf("firstSentenceTitle(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
		}
	}
}

func TestHasNativeSessionTitle(t *testing.T) {
	for _, tc := range []struct {
		name string
		sess proto.Session
		want bool
	}{
		{"empty", proto.Session{}, false},
		{"prompt_source", proto.Session{Title: "Fix login crash", TitleSource: proto.TitleSourcePrompt}, false},
		{"placeholder", proto.Session{Title: "New conversation"}, false},
		{"native", proto.Session{Title: "Fix search bar overlap"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasNativeSessionTitle(tc.sess); got != tc.want {
				t.Fatalf("hasNativeSessionTitle(%+v) = %v, want %v", tc.sess, got, tc.want)
			}
		})
	}
}

const (
	searchAsk   = "搜索的时候搜索框和顶栏叠在一起了，帮我看看"
	searchReply = "是 safeAreaBar 和搜索框抽屉一起用导致的"
)

func titleService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.settings = &Settings{Timezone: "Asia/Shanghai"}
	return newTestService(t, f), f
}

// titleAfterTurn reuses a native CLI/runtime title directly, falls back to deterministic first-sentence truncation
// (or the extension hint) when no native title exists, preserves user renames, and makes zero model calls.
func TestTitleAfterTurnDeterministic(t *testing.T) {
	ctx := context.Background()
	started := time.Now()
	s, f := titleService(t)
	f.setSessions("server",
		proto.Session{SessionID: "native", Assistant: true, Title: "CLI generated title"},
		proto.Session{SessionID: "fallback", Assistant: true, Title: searchAsk, TitleSource: proto.TitleSourcePrompt},
		proto.Session{SessionID: "hinted", Assistant: true},
		proto.Session{SessionID: "renamed", Assistant: true},
	)
	f.setItems(
		proto.Item{Role: "user", Kind: proto.KindText, Text: searchAsk},
		proto.Item{Role: "assistant", Kind: proto.KindText, Text: searchReply},
	)
	shown := func(id string) (string, bool) {
		t.Helper()
		got, ok := s.conversationTitles()
		if !ok {
			t.Fatal("titles unread")
		}
		v, ok := got[id]
		return v.title, ok
	}

	// Native CLI title exists: hub leaves its own title empty so the native title is reused directly.
	s.titleNew("server", "native", started)
	s.titleAfterTurn(ctx, "server", "native")
	if got, ok := shown("native"); ok {
		t.Fatalf("native title overridden by hub: %q", got)
	}
	if by, _ := s.titleOf("native"); by != titleAuto {
		t.Fatalf("native titleBy = %q, want %q", by, titleAuto)
	}

	// Prompt-copied title: fall back to first-sentence truncation with zero model calls.
	s.titleNew("server", "fallback", started)
	s.titleAfterTurn(ctx, "server", "fallback")
	if got, _ := shown("fallback"); got != firstSentenceTitle(searchAsk, maxTitleTopic) {
		t.Fatalf("fallback title = %q, want %q", got, firstSentenceTitle(searchAsk, maxTitleTopic))
	}

	// No user message: fall back to the extension hint.
	f.setItems()
	s.titleNew("server", "hinted", started)
	s.titleHinted("server", "hinted", "部署进度  \n 示例群")
	s.titleAfterTurn(ctx, "server", "hinted")
	if got, _ := shown("hinted"); got != "部署进度 示例群" {
		t.Fatalf("hinted fallback = %q", got)
	}

	// User rename wins over automatic resolution.
	s.titleNew("server", "renamed", started)
	s.titleSet("server", "renamed", "我自己起的", titleByUser)
	s.titleAfterTurn(ctx, "server", "renamed")
	if got, _ := shown("renamed"); got != "我自己起的" {
		t.Fatalf("user title lost: %q", got)
	}
	if calls := f.modelCalls(); len(calls) != 0 {
		t.Fatalf("expected 0 model calls, got %d", len(calls))
	}
}

// An extension's rename is a hint (#3758): a conversation the hub started resolves after its first turn with zero
// model calls; one the hub never noted shows the hint until the user renames it; the user's rename always wins.
func TestAnExtensionsRenameIsAHint(t *testing.T) {
	ctx := context.Background()
	started := time.Now()
	s, f := titleService(t)
	f.setSessions("server", proto.Session{SessionID: "ext", Assistant: true}, proto.Session{SessionID: "old", Assistant: true},
		proto.Session{SessionID: "mine", Assistant: true})
	f.setItems(proto.Item{Role: "user", Kind: proto.KindText, Text: searchAsk}, proto.Item{Role: "assistant", Kind: proto.KindText, Text: searchReply})
	rename := func(id, title, ext string) {
		t.Helper()
		if _, err := s.Rename(ctx, RenameParams{MachineID: "server", SessionID: id, Params: map[string]any{"title": title}, Extension: ext}); err != nil {
			t.Fatal(err)
		}
	}
	shown := func(id string) (string, bool) {
		t.Helper()
		got, ok := s.conversationTitles()
		if !ok {
			t.Fatal("titles unread")
		}
		v, ok := got[id]
		return v.title, ok
	}
	sends := f.sent()

	s.titleNew("server", "ext", started)
	rename("ext", "/agent · 示例群 · 查一下周五发布的进度", "larkext")
	if by, _ := s.titleOf("ext"); by != titlePending {
		t.Fatalf("still waiting for the hub's name: %q", by)
	}
	if got, ok := shown("ext"); ok {
		t.Fatalf("the hub shows no title of its own yet (the node's is the hint): %q", got)
	}
	if f.sent() != sends+1 {
		t.Fatal("the node renames the session all the same")
	}
	s.titleAfterTurn(ctx, "server", "ext")
	wantExt := firstSentenceTitle(searchAsk, maxTitleTopic)
	if got, _ := shown("ext"); got != wantExt {
		t.Fatalf("named deterministically: %q, want %q", got, wantExt)
	}
	rename("ext", "/agent · 示例群 · 又一句", "larkext")
	if got, _ := shown("ext"); got != wantExt {
		t.Fatalf("a named conversation keeps its name: %q", got)
	}

	rename("old", "扩展起的名字", "larkext")
	if got, _ := shown("old"); got != "扩展起的名字" {
		t.Fatalf("one the hub never noted shows the hint: %q", got)
	}
	s.titleAfterTurn(ctx, "server", "old")
	rename("old", "我的名字", "")
	rename("old", "扩展又起的", "larkext")
	if got, _ := shown("old"); got != "我的名字" {
		t.Fatalf("the user's name stays: %q", got)
	}

	s.titleNew("server", "mine", started)
	rename("mine", "扩展的提示", "larkext")
	rename("mine", "我自己起的", "")
	s.titleAfterTurn(ctx, "server", "mine")
	if got, _ := shown("mine"); got != "我自己起的" {
		t.Fatalf("the user's rename before the first turn ended wins: %q", got)
	}
	if len(f.modelCalls()) != 0 {
		t.Fatalf("expected 0 model calls, got %d", len(f.modelCalls()))
	}
}
