package assistant

// Golden tests for the inbox's prompts (testdata/prompts/inbox_*.golden): UPDATE_GOLDEN=1 writes them.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func goldenCall(t *testing.T, name string, c capturedCall) {
	t.Helper()
	golden(t, name+".system", c.System)
	golden(t, name+".user", c.User)
}

// goldenInbox is an inbox whose sources describe Telegram's kinds in the extension's own words (kind_descriptions,
// #1704: the hub's template had the same).
func goldenInbox(t *testing.T) *inboxHub {
	t.Helper()
	h := readyInboxHub(t)
	kinds := map[string]string{}
	for kind, d := range map[string]string{"dm": "Telegram 里有人私聊用户，还没读", "mention": "Telegram 群里 @ 了用户，或回复了用户的消息"} {
		kinds[kind] = d
	}
	if err := h.InboxCollected(t.Context(), assistantwire.InboxRound{Sources: []assistantwire.InboxSource{{ID: "telegram", Kinds: kinds}}}); err != nil {
		t.Fatal(err)
	}
	h.inbox.WaitForTaskRouting()
	return h
}

func goldenItems(t *testing.T) map[string]*inbox.InboxItem {
	t.Helper()
	at := time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC)
	return map[string]*inbox.InboxItem{
		"dm": {ID: "lark:f2:1", Kind: inbox.KindDM, Title: "张三", Context: "张三：1013 合了吗？", Summary: "张三问 1013 是否合入", UpdatedAt: at,
			Lark: &inbox.InboxLark{FeedID: "f2"}},
		"mention": {ID: "lark:f1:1", Kind: inbox.KindMention, Title: "发布群", Context: "张三：@我 周五灰度能提前吗", UpdatedAt: at,
			Lark: &inbox.InboxLark{FeedID: "f1", IsGroup: true}},
		"group": {ID: "lark:f3:1", Kind: inbox.KindGroup, Title: "闲聊群", Context: "李四：午饭吃啥", UpdatedAt: at, Lark: &inbox.InboxLark{FeedID: "f3"}},
		"bot":   {ID: "lark:f9:1", Kind: inbox.KindBot, Title: "告警机器人", Context: "告警：示例服务 5xx 升高", UpdatedAt: at, Lark: &inbox.InboxLark{FeedID: "f9"}},
		"doc_rows": {ID: "doc:1", Kind: inbox.KindDoc, Title: "排期表", Context: "表格「排期表」第 3 行 @我：状态 进行中", UpdatedAt: at,
			Doc: &inbox.InboxDoc{URL: "https://example.feishu.cn/sheets/AbC", Rows: []inbox.DocRow{{}}}},
		"doc_plain": {ID: "doc:2", Kind: inbox.KindDoc, Title: "设计文档", Context: "评论：这里要改吗", UpdatedAt: at,
			Doc: &inbox.InboxDoc{URL: "https://example.feishu.cn/docx/AbC"}},
		"moment": {ID: "moment:1", Kind: inbox.KindMoment, Title: "我的帖子", Context: "王五评论：写得好", UpdatedAt: at,
			Moment: &inbox.InboxMoment{PostID: "p1", Notice: "comment"}},
		"mail_direct": {ID: "mail:1", Kind: inbox.KindMail, Title: "季度汇报", Context: "来信：请周五前提交", UpdatedAt: at,
			Mail: &inbox.InboxMail{AccountID: "acc1", Mailbox: "INBOX", UIDs: []uint32{7, 9}, Direct: true, From: assistantwire.MailAddress{Email: "Sender@Example.com"}}},
		"mail_cc": {ID: "mail:2", Kind: inbox.KindMail, Title: "周报", Context: "抄送：本周进展", UpdatedAt: at,
			Mail: &inbox.InboxMail{AccountID: "acc1", Mailbox: "INBOX"}},
		"github_review": {ID: "github:1", Source: "github", Kind: "review_requested", Title: "Add the example",
			Context: "GitHub PR example-org/example-repo#12：Add the example\n状态：open · 作者 alice · 等这些人 review：me", UpdatedAt: at,
			Connector: &inbox.InboxConnector{Thread: "example-org/example-repo#12", Label: "请你 review", URL: "https://github.com/example-org/example-repo/pull/12",
				ReplyTo: "评论到 example-org/example-repo#12（仓库可见的人都能看到）", CanReply: true, RuleTier: inbox.TierAction}},
		"imessage_dm": {ID: "imessage:1", Source: "imessage", Kind: "dm", Title: "张三", UpdatedAt: at,
			Context: "我（10-30 07:58）：在吗\n张三（10-30 07:59）：示例：周五下午三点见，地方你定",
			Connector: &inbox.InboxConnector{Thread: "imessage-0123456789ab", OpenURL: "sms:+15550100", ReplyTo: "在「信息」里回复（Persona 不替你发）",
				RuleTier: inbox.TierAction}},
		"imessage_group": {ID: "imessage:2", Source: "imessage", Kind: "group", Title: "周末徒步", UpdatedAt: at,
			Context: "李四（10-30 08:01）：示例：明天十点出发", Connector: &inbox.InboxConnector{Thread: "imessage-ba9876543210", Label: "群聊", RuleTier: inbox.TierFYI}},
		"telegram_dm": {ID: "telegram:u1", Source: "telegram", Kind: "dm", Title: "示例用户", UpdatedAt: at,
			Context:   "示例用户（Telegram 私聊）\n2026-10-30 07:58 我：在吗\n2026-10-30 07:59 示例用户：示例：周五下午三点见",
			Connector: &inbox.InboxConnector{Thread: "u1", Label: "私聊", OpenURL: "tg://resolve?domain=example", RuleTier: inbox.TierAction}},
		"telegram_mention": {ID: "telegram:c2", Source: "telegram", Kind: "mention", Title: "示例群", UpdatedAt: at,
			Context:   "示例群（Telegram 群）\n2026-10-30 08:01 另一个示例用户：@example 示例方案你怎么看？",
			Connector: &inbox.InboxConnector{Thread: "c2", Label: "@你", OpenURL: "https://t.me/c/2/12", RuleTier: inbox.TierAction}},
	}
}

func TestGoldenInboxDraft(t *testing.T) {
	ctx := context.Background()
	items := goldenItems(t)
	for _, c := range []struct {
		name, item, owner, notes, instruction string
	}{
		{"plain", "dm", "", "", ""},
		{"owner_notes_instruction", "mail_direct", "示例用户", " 我在示例公司做后端 ", " 说周四给 "},
	} {
		h := goldenInbox(t)
		model, calls := captureModel(t, "好的")
		h.in.models[purposeDraft] = model
		h.f.hello.Owner, h.f.hello.OwnerNotes = c.owner, c.notes
		it := items[c.item]
		putItems(t, h.Service, it)
		if _, err := h.inbox.DraftReply(ctx, it.ID, c.instruction); err != nil {
			t.Fatal(err)
		}
		goldenCall(t, "inbox_draft."+c.name, onlyCall(t, calls()))
	}
}

// A draft uses About me as the user edited it in the app, not the config file's notes it replaced (#5769).
func TestInboxDraftUsesEditedAboutMe(t *testing.T) {
	ctx := context.Background()
	h := goldenInbox(t)
	model, calls := captureModel(t, "好的")
	h.in.models[purposeDraft] = model
	h.f.hello.OwnerNotes = "config file notes"
	edited := "  notes edited in the app  "
	setSettings(t, h.Service, func(v *Settings) { v.Notes = &edited })
	it := goldenItems(t)["dm"]
	putItems(t, h.Service, it)
	if _, err := h.inbox.DraftReply(ctx, it.ID, ""); err != nil {
		t.Fatal(err)
	}
	system := onlyCall(t, calls()).System
	if !strings.Contains(system, "notes edited in the app") || strings.Contains(system, "config file notes") {
		t.Fatalf("the draft should know About me as edited in the app:\n%s", system)
	}
}
