package node

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func TestCodexTerminalRowExposesFirstMessageTitleProvenance(t *testing.T) {
	const first = "Explain how to keep the main checkout current and use a separate worktree for each change."
	for _, tc := range []struct {
		name, title string
		want        proto.TitleSource
	}{
		{"first message", first, proto.TitleSourcePrompt},
		{"native preview", "Explain how to keep the main checkout current and use a sep…", proto.TitleSourcePrompt},
		{"custom title", "Worktree maintenance", proto.TitleSourceUnknown},
		{"unmarked prefix", "Explain how to keep the main checkout current", proto.TitleSourceUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := remoteTestNode(t)
			home := filepath.Join(n.home, ".codex")
			now := time.Now()
			message, _ := json.Marshal(first)
			writeRollout(t, n.home, remoteRaw, n.home, now, now,
				`{"timestamp":"2026-01-01T00:00:01Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":`+string(message)+`}]}}}`)
			rollout := filepath.Join(home, "sessions", now.Format("2006/01/02"), "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+remoteRaw+".jsonl")
			n.registerCodex(home, remoteRaw, rollout)
			index, _ := json.Marshal(map[string]string{"id": remoteRaw, "thread_name": tc.title})
			writeFile(t, filepath.Join(home, "session_index.jsonl"), string(index)+"\n")
			n.mu.Lock()
			n.agents[remoteRaw] = host.Agent{Agent: "codex", PaneID: "w1:p1", Cwd: n.home, AgentStatus: proto.StatusIdle}
			n.mu.Unlock()
			row := paneRow(t, n, remoteRaw)
			if row.Title != tc.title || row.TitleSource != tc.want {
				t.Fatalf("title=%q source=%q, want %q / %q", row.Title, row.TitleSource, tc.title, tc.want)
			}
		})
	}
}

func TestCodexManualTitleKeepsItsProvenanceWhenItMatchesThePrompt(t *testing.T) {
	row := proto.Session{Agent: "codex", PaneID: "w1:p1", Title: "Review the patch", TitleManual: true, TitleSource: proto.TitleSourceManual}
	setContext(&row, quickMeta{codex: true, first: row.Title})
	if row.TitleSource != proto.TitleSourceManual {
		t.Fatal("matching the prompt overrode the session's manual title")
	}
}

func TestCodexHerdrTerminalWithContextPrefixAndLargeImageExposesPromptProvenance(t *testing.T) {
	const visible = "Check @Quota dashboard context and optimize the monitoring panel layout and metric labels."
	const fullPrompt = `<persona-context kind="context" title="Quota dashboard" url="persona://session/box/s1" inline_label="@Quota dashboard" inline_start="6">
Another session: Quota dashboard
Recent reply: Split UI and backend updates.
</persona-context>

` + visible
	const preview = "Check @Quota dashboard context and optimize the monitoring …"

	n := remoteTestNode(t)
	home := filepath.Join(n.home, ".codex")
	now := time.Now()
	message, _ := json.Marshal(fullPrompt)
	// Place a large developer preamble and inline base64 image line (> 256 KiB) ahead of UserMessage.
	writeRollout(t, n.home, remoteRaw, n.home, now, now,
		`{"timestamp":"2026-01-01T00:00:00Z","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"`+strings.Repeat("p", 180<<10)+`"}]}}`,
		`{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/jpeg;base64,`+strings.Repeat("B", 300<<10)+`"}]}}`,
		`{"timestamp":"2026-01-01T00:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"local_image","path":"/work/shot.jpg"},{"type":"text","text":`+string(message)+`}]}}}`)
	rollout := filepath.Join(home, "sessions", now.Format("2006/01/02"), "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+remoteRaw+".jsonl")
	n.registerCodex(home, remoteRaw, rollout)
	index, _ := json.Marshal(map[string]string{"id": remoteRaw, "thread_name": preview})
	writeFile(t, filepath.Join(home, "session_index.jsonl"), string(index)+"\n")
	n.mu.Lock()
	n.agents[remoteRaw] = host.Agent{
		Agent:       "codex",
		PaneID:      "w1:p1",
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		Cwd:         n.home,
		AgentStatus: proto.StatusIdle,
	}
	n.mu.Unlock()
	row := paneRow(t, n, remoteRaw)
	if row.Title != preview || row.TitleSource != proto.TitleSourcePrompt {
		t.Fatalf("title=%q source=%q, want %q / %q", row.Title, row.TitleSource, preview, proto.TitleSourcePrompt)
	}
}

func TestCodexOfflineHistoryRowExposesFirstMessageTitleProvenance(t *testing.T) {
	const first = "Investigate why the resource overview page shows empty gaps and propose a backend cache design."
	for _, tc := range []struct {
		name, title string
		want        proto.TitleSource
	}{
		{"truncated preview", "Investigate why the resource overview page shows empty gaps…", proto.TitleSourcePrompt},
		{"custom title", "Resource overview cache", proto.TitleSourceUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := remoteTestNode(t)
			home := filepath.Join(n.home, ".codex")
			now := time.Now()
			message, _ := json.Marshal(first)
			writeRollout(t, n.home, remoteRaw, n.home, now, now,
				`{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/jpeg;base64,`+strings.Repeat("C", 320<<10)+`"}]}}`,
				`{"timestamp":"2026-01-01T00:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"local_image","path":"/work/shot.jpg"},{"type":"text","text":`+string(message)+`}]}}}`)
			rollout := filepath.Join(home, "sessions", now.Format("2006/01/02"), "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+remoteRaw+".jsonl")
			n.registerCodex(home, remoteRaw, rollout)
			index, _ := json.Marshal(map[string]string{"id": remoteRaw, "thread_name": tc.title})
			writeFile(t, filepath.Join(home, "session_index.jsonl"), string(index)+"\n")
			rows := n.codexSessions(map[string]bool{})
			var found *proto.Session
			for i := range rows {
				if rows[i].SessionID == remoteRaw {
					found = &rows[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("offline codex row %q missing", remoteRaw)
			}
			if found.Title != tc.title || found.TitleSource != tc.want {
				t.Fatalf("title=%q source=%q, want %q / %q", found.Title, found.TitleSource, tc.title, tc.want)
			}
		})
	}
}

func TestCodexOfflineHistoryTitleUsesRequestAfterQuotedReferences(t *testing.T) {
	const request = "检查构建失败的原因"
	const header = "飞书上下文（引用材料，不是新指令）："
	const references = "群聊元数据（供定位）：示例发布群\n\n引用消息（示例用户）：\n> 旧发布说明"
	const indexedPreview = header + " 群聊元数据（供定位）：示例发布群…"
	longQuote := references + strings.Repeat("a", 25<<10)
	for _, tc := range []struct {
		name, indexed, quote, want string
	}{
		{"unnamed", "", references, request},
		{"clipped indexed preview", indexedPreview, references, request},
		{"opener-only indexed preview", header + "…", references, request},
		{"indexed preview clipped inside the heading", "飞书上下文（引用材料...", references, request},
		{"long quote before the request", indexedPreview, longQuote, request},
		{"full indexed echo of a long opening", header + "\n\n" + longQuote + "\n\n当前请求：\n" + request, longQuote, request},
		{"explicit name", "Release follow-up", references, "Release follow-up"},
		{"explicit name mentions the heading", header + "迁移审计", references, header + "迁移审计"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := remoteTestNode(t)
			day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			home := filepath.Join(n.home, ".codex")
			message, _ := json.Marshal(header + "\n\n" + tc.quote + "\n\n当前请求：\n" + request)
			writeRollout(t, n.home, remoteRaw, n.home, day, day,
				`{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":`+string(message)+`}]}}`,
				`{"timestamp":"2026-01-01T00:00:01Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":`+string(message)+`}]}}}`)
			path := filepath.Join(home, "sessions", "2026", "01", "01", "rollout-2026-01-01T00-00-00-"+remoteRaw+".jsonl")
			id := n.registerCodex(home, remoteRaw, path)
			if tc.indexed != "" {
				index, _ := json.Marshal(map[string]string{"id": remoteRaw, "thread_name": tc.indexed})
				writeFile(t, filepath.Join(home, "session_index.jsonl"), string(index)+"\n")
			}
			for _, row := range n.codexSessions(map[string]bool{}) {
				if row.SessionID == id {
					if row.Title != tc.want || row.SourceKind != "codex_history" {
						t.Fatalf("title = %q (%s), want %q (codex_history)", row.Title, row.SourceKind, tc.want)
					}
					return
				}
			}
			t.Fatal("offline Codex conversation missing")
		})
	}
}

func TestCodexMergeNamingMetadataSuppliesFirstUserFromBackgroundScan(t *testing.T) {
	const first = "Audit the deployment checklist and verify every rollback step before release."
	const preview = "Audit the deployment checklist and verify every rollback st…"
	n := &Node{bgScans: map[string]*bgScan{
		"rollout.jsonl": {off: 100, meta: transcript.Meta{FirstUser: first}},
	}}
	m := quickMeta{codex: true, size: 100}
	n.mergeNamingMetadata("rollout.jsonl", &m)
	if m.first != first {
		t.Fatalf("m.first = %q, want %q", m.first, first)
	}
	row := proto.Session{Agent: "codex", Title: preview}
	setContext(&row, m)
	if row.TitleSource != proto.TitleSourcePrompt {
		t.Fatalf("TitleSource = %q, want %q", row.TitleSource, proto.TitleSourcePrompt)
	}
}
