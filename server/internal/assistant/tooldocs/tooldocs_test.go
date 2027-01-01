package tooldocs

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func sampleCatalog() Catalog {
	return Catalog{
		Tools: []proto.Tool{
			{
				Name:        "task_plan",
				Description: "Dispatch coding Agents.",
				InputSchema: json.RawMessage(`{"type":"object","required":["tasks"],"properties":{"tasks":{"type":"array"}}}`),
			},
			{
				Name:        "watch_register",
				Description: "Register a condition watcher.",
				InputSchema: json.RawMessage(`{"type":"object","required":["kind"],"properties":{"kind":{"type":"string"}}}`),
			},
			{
				Name:        "custom_ext_action",
				Description: "Run a custom extension action.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}}}`),
			},
		},
		Disabled: []string{"machine_redeploy"},
	}
}

func TestLookupLevel1ReturnsSchemaCoreAndTopicIndex(t *testing.T) {
	t.Parallel()
	store := New(Options{})
	cat := sampleCatalog()
	out, isErr := store.Lookup(cat, Request{Name: "task_plan"})
	if isErr {
		t.Fatalf("unexpected error: %s", out)
	}
	for _, want := range []string{
		"# task_plan",
		"## Input Schema",
		"```json\n" + string(cat.Tools[0].InputSchema) + "\n```",
		"## Core Guide",
		"When to use",
		"## Topics",
		"`dispatch-shapes`:",
		"`supervision-model`:",
		"`fields-and-examples`:",
		"`models-and-placement`:",
		"`scope-and-verification`:",
		`Call ` + "`tool_info`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("level-1 output missing %q:\n%s", want, out)
		}
	}
}

func TestLookupLevel2ReturnsPerToolAndSharedTopics(t *testing.T) {
	t.Parallel()
	store := New(Options{})
	for _, tc := range []struct {
		name, topic, want string
	}{
		{"task_plan", "models-and-placement", "<launcher>/<model>"},
		{"task_plan", "dispatch-shapes", "goal → group → task"},
		{"watch_register", "watch-specs-and-states", `"subject": "session_id"`},
	} {
		out, isErr := store.Lookup(sampleCatalog(), Request{Name: tc.name, Topic: tc.topic})
		if isErr {
			t.Fatalf("%s/%s: unexpected error: %s", tc.name, tc.topic, out)
		}
		if !strings.Contains(out, "# "+tc.name+" / "+tc.topic) || !strings.Contains(out, tc.want) {
			t.Errorf("%s/%s missing %q:\n%s", tc.name, tc.topic, tc.want, out)
		}
	}
}

func TestContextPolicyGuideIsSharedByAuthorizedTools(t *testing.T) {
	t.Parallel()
	store := New(Options{})
	for _, name := range []string{"task_plan", "agent_send", "a2a_create", "persona_settings"} {
		cat := Catalog{Tools: []proto.Tool{{Name: name}}}
		index, failed := store.Lookup(cat, Request{Name: name})
		if failed || !strings.Contains(index, "`context-policy`:") {
			t.Fatalf("%s has no context policy topic", name)
		}
		guide, failed := store.Lookup(cat, Request{Name: name, Topic: "context-policy"})
		if failed || !strings.Contains(guide, "auto_compact_tokens") || !strings.Contains(guide, "context_policy_requires_rebind") {
			t.Fatalf("%s could not resolve the context policy guide", name)
		}
	}
}

func TestLookupEnforcesPermissionsAndTeachingErrors(t *testing.T) {
	t.Parallel()
	store := New(Options{})
	cat := sampleCatalog()

	// Empty name lists authorized tools only.
	out, isErr := store.Lookup(cat, Request{})
	if !isErr || !strings.Contains(out, "task_plan") || strings.Contains(out, "machine_redeploy") {
		t.Fatalf("empty name: isErr=%v out=%q", isErr, out)
	}

	// Owner-disabled tool gives policy refusal.
	out, isErr = store.Lookup(cat, Request{Name: "machine_redeploy"})
	if !isErr || out != `"machine_redeploy" is disabled by the owner's tool policy.` {
		t.Fatalf("disabled tool: isErr=%v out=%q", isErr, out)
	}

	// Unauthorized tool does not leak embedded docs and lists only authorized tools.
	out, isErr = store.Lookup(cat, Request{Name: "persona_settings"})
	if !isErr || !strings.Contains(out, "not available in this session") || strings.Contains(out, "keys-and-risks") ||
		!strings.Contains(out, "custom_ext_action") {
		t.Fatalf("unauthorized tool: isErr=%v out=%q", isErr, out)
	}

	// Unknown topic lists available topics for the tool.
	out, isErr = store.Lookup(cat, Request{Name: "task_plan", Topic: "no-such-topic"})
	if !isErr || !strings.Contains(out, "Unknown topic") || !strings.Contains(out, "dispatch-shapes") || !strings.Contains(out, "fields-and-examples") {
		t.Fatalf("unknown topic: isErr=%v out=%q", isErr, out)
	}

	// Path traversal segments are rejected as unknown topics.
	for _, bad := range []string{"../_shared/asking-the-owner", "_shared", ".secret", "a/b"} {
		out, isErr = store.Lookup(cat, Request{Name: "task_plan", Topic: bad})
		if !isErr || !strings.Contains(out, "Unknown topic") {
			t.Errorf("bad topic %q: isErr=%v out=%q", bad, isErr, out)
		}
	}
}

func TestLookupDynamicToolFallbackAndLocalOverlay(t *testing.T) {
	t.Parallel()
	local := t.TempDir()
	store := New(Options{LocalDir: local})
	cat := sampleCatalog()

	// Dynamic tool with no embedded docs falls back cleanly to its live description.
	out, isErr := store.Lookup(cat, Request{Name: "custom_ext_action"})
	if isErr || !strings.Contains(out, "Run a custom extension action.") || !strings.Contains(out, "No reference topics") {
		t.Fatalf("dynamic fallback: isErr=%v out=%q", isErr, out)
	}

	// Add local SKILL.append.md and a new local reference topic to task_plan, plus override a shared topic.
	writeLocal := func(rel, content string) {
		t.Helper()
		full := filepath.Join(local, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeLocal("task_plan/SKILL.append.md", "## Local note\n\nAlways verify workspace locks.\n")
	writeLocal("task_plan/references/team-runbook.md", "---\nsummary: Local operational checklist for task_plan.\n---\n\n# Team Runbook\n\nCheck queue depth first.\n")
	writeLocal("task_plan/references/models-and-placement.append.md", "## Extra local tier\n\nPrefer fast-tier for dry runs.\n")
	writeLocal("_shared/dispatch-shapes.append.md", "## Local dispatch tip\n\nKeep batches under four tasks.\n")
	writeLocal("custom_ext_action/references/examples.md", "# Custom examples\n\nPass `{\"id\": \"demo\"}`.\n")

	// Level 1 picks up SKILL.append.md and new local topic immediately.
	l1, isErr := store.Lookup(cat, Request{Name: "task_plan"})
	if isErr || !strings.Contains(l1, "Always verify workspace locks.") || !strings.Contains(l1, "`team-runbook`: Local operational checklist for task_plan.") {
		t.Fatalf("local overlay level-1: isErr=%v out=%s", isErr, l1)
	}

	// Level 2 serves new local topic.
	l2, isErr := store.Lookup(cat, Request{Name: "task_plan", Topic: "team-runbook"})
	if isErr || !strings.Contains(l2, "Check queue depth first.") {
		t.Fatalf("local overlay new topic: isErr=%v out=%s", isErr, l2)
	}

	// Level 2 appends to embedded per-tool and shared topics.
	l2mod, isErr := store.Lookup(cat, Request{Name: "task_plan", Topic: "models-and-placement"})
	if isErr || !strings.Contains(l2mod, "<launcher>/<model>") || !strings.Contains(l2mod, "Prefer fast-tier for dry runs.") {
		t.Fatalf("local append per-tool: isErr=%v out=%s", isErr, l2mod)
	}
	l2shared, isErr := store.Lookup(cat, Request{Name: "task_plan", Topic: "dispatch-shapes"})
	if isErr || !strings.Contains(l2shared, "goal → group → task") || !strings.Contains(l2shared, "Keep batches under four tasks.") {
		t.Fatalf("local append shared: isErr=%v out=%s", isErr, l2shared)
	}

	// Dynamic tool picks up local reference topic.
	dynL1, isErr := store.Lookup(cat, Request{Name: "custom_ext_action"})
	if isErr || !strings.Contains(dynL1, "`examples`: Custom examples") {
		t.Fatalf("dynamic local topic L1: isErr=%v out=%s", isErr, dynL1)
	}
	dynL2, isErr := store.Lookup(cat, Request{Name: "custom_ext_action", Topic: "examples"})
	if isErr || !strings.Contains(dynL2, `{"id": "demo"}`) {
		t.Fatalf("dynamic local topic L2: isErr=%v out=%s", isErr, dynL2)
	}
}

func TestLocalOverlayBlocksSymlinkEscapeAndOversizedFiles(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.md")
	const secretText = "TOP_SECRET_OUTSIDE_LOCAL_DIR"
	if err := os.WriteFile(secretPath, []byte(secretText+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideRefs := filepath.Join(outside, "refs")
	if err := os.MkdirAll(outsideRefs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideRefs, "escaped.md"), []byte(secretText+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	local := t.TempDir()
	store := New(Options{LocalDir: local})
	cat := sampleCatalog()

	mustMkdir := func(rel string) string {
		t.Helper()
		full := filepath.Join(local, filepath.FromSlash(rel))
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		return full
	}

	// 1. Escaping symlinks for SKILL.md, references/*.md, _shared/*.md, and a references directory symlink.
	mustMkdir("task_plan/references")
	if err := os.Symlink(secretPath, filepath.Join(local, "task_plan", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretPath, filepath.Join(local, "task_plan", "references", "leak.md")); err != nil {
		t.Fatal(err)
	}
	mustMkdir("_shared")
	if err := os.Symlink(secretPath, filepath.Join(local, "_shared", "dispatch-shapes.md")); err != nil {
		t.Fatal(err)
	}
	mustMkdir("watch_register")
	if err := os.Symlink(outsideRefs, filepath.Join(local, "watch_register", "references")); err != nil {
		t.Fatal(err)
	}
	// 2. Malicious shared_topics traversal in SKILL.append.md and oversized local doc.
	if err := os.WriteFile(filepath.Join(local, "task_plan", "SKILL.append.md"),
		[]byte("---\nshared_topics:\n  - ../secret\n  - _shared/leases\n  - /etc/passwd\n---\n\nSafe local appendix.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(local, "task_plan", "references", "huge.md"),
		[]byte(strings.Repeat("x", maxLocalDocBytes+16)), 0o644); err != nil {
		t.Fatal(err)
	}

	// Embedded core and safe appendix load, while escaping symlinks and oversized files are ignored.
	l1, isErr := store.Lookup(cat, Request{Name: "task_plan"})
	if isErr || strings.Contains(l1, secretText) || !strings.Contains(l1, "Safe local appendix.") ||
		strings.Contains(l1, "`leak`") || strings.Contains(l1, "`huge`") {
		t.Fatalf("symlink/oversized guard failed on task_plan L1: isErr=%v\n%s", isErr, l1)
	}
	if out, isErr := store.Lookup(cat, Request{Name: "task_plan", Topic: "leak"}); !isErr || strings.Contains(out, secretText) {
		t.Fatalf("escaping reference symlink leaked: isErr=%v out=%q", isErr, out)
	}
	if out, isErr := store.Lookup(cat, Request{Name: "task_plan", Topic: "dispatch-shapes"}); isErr || strings.Contains(out, secretText) || !strings.Contains(out, "goal → group → task") {
		t.Fatalf("escaping _shared symlink overrode embedded doc: isErr=%v out=%q", isErr, out)
	}
	if out, isErr := store.Lookup(cat, Request{Name: "watch_register"}); isErr || strings.Contains(out, secretText) || strings.Contains(out, "`escaped`") {
		t.Fatalf("escaping references dir symlink leaked: isErr=%v out=%q", isErr, out)
	}
	if out, isErr := store.Lookup(cat, Request{Name: "watch_register", Topic: "escaped"}); !isErr || strings.Contains(out, secretText) {
		t.Fatalf("escaping references dir topic leaked: isErr=%v out=%q", isErr, out)
	}
	for _, badName := range []string{"../secret", "_shared", "task_plan/../secret", "a/b"} {
		if out, isErr := store.Lookup(cat, Request{Name: badName}); !isErr || strings.Contains(out, secretText) {
			t.Errorf("bad name %q: isErr=%v out=%q", badName, isErr, out)
		}
	}
}

func TestEmbeddedDocsAreEnglishCompleteAndValid(t *testing.T) {
	t.Parallel()
	cjk := regexp.MustCompile(`[\x{3040}-\x{30ff}\x{3400}-\x{4dbf}\x{4e00}-\x{9fff}\x{f900}-\x{faff}]`)
	root := EmbeddedFS()
	sharedFiles := map[string]bool{}
	if entries, err := fs.ReadDir(root, "_shared"); err != nil {
		t.Fatalf("missing _shared dir: %v", err)
	} else {
		for _, e := range entries {
			if name, ok := topicFileName(e.Name()); ok {
				sharedFiles[name] = true
			}
		}
	}

	fileCount := 0
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fileCount++
		if !strings.HasSuffix(p, ".md") {
			t.Errorf("%s: only .md files belong in tool_docs", p)
			return nil
		}
		raw, err := fs.ReadFile(root, p)
		if err != nil {
			t.Errorf("read %s: %v", p, err)
			return nil
		}
		text := string(raw)
		if !strings.HasSuffix(text, "\n") {
			t.Errorf("%s: missing trailing newline", p)
		}
		if cjk.MatchString(text) {
			t.Errorf("%s: contains CJK text; embedded tool_docs must be English-only", p)
		}
		meta, body := parseMarkdown(text)
		if strings.TrimSpace(body) == "" {
			t.Errorf("%s: empty markdown body", p)
		}
		for _, shared := range meta.sharedTopics {
			if !sharedFiles[shared] {
				t.Errorf("%s: references missing _shared topic %q", p, shared)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if fileCount < 45 {
		t.Fatalf("expected comprehensive tool_docs coverage, found only %d files", fileCount)
	}

	requiredTools := []string{
		"task_plan", "task_review",
		"todo_list", "todo_get", "todo_create", "todo_update",
		"agent_send", "agent_read", "agents_list", "agent_archive",
		"machines_list", "machine_exec", "machine_redeploy",
		"interaction_answer", "ask_escalate", "report_to_supervisor",
		"a2a_create", "a2a_send", "a2a_read", "a2a_sessions",
		"watch_register", "watch_list", "watch_cancel",
		"lease_acquire", "lease_renew", "lease_release", "lease_list",
		"knowledge_search", "knowledge_read", "knowledge_patch", "knowledge_create", "knowledge_scan",
		"decision_request", "decision_get", "decision_complete",
		"persona_settings", "persona_call", "tool_info",
		"schedule_followup", "schedule_update", "schedule_cancel", "schedule_state_set", "list_followups",
		"browser_look", "browser_run", "computer_state", "computer_run",
		"inbox_list", "inbox_get", "inbox_mark", "session_rollover",
	}
	for _, name := range requiredTools {
		if _, ok := readEmbedded("tool_docs/" + name + "/SKILL.md"); !ok {
			t.Errorf("missing embedded SKILL.md for core tool %q", name)
		}
	}
}
