package prompts

import (
	"encoding/json"
	"fmt"
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Names lists ordinary prompt templates; MCP definitions have their own inventory tests.
func Names() []string {
	if err := templates.parseAll(); err != nil {
		panic(fmt.Sprintf("prompts: %v", err))
	}
	var out []string
	for _, t := range templates.root.Templates() {
		if t.Name() != "" && !strings.HasPrefix(t.Name(), "mcp/") {
			out = append(out, t.Name())
		}
	}
	return out
}

// parseAll adds every template file to the set.
func (s *templateSet) parseAll() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") || strings.HasPrefix(path, "mcp/") {
			return err // MCP definitions are rendered and validated through mcpForLanguage (mcp.go)
		}
		return s.parse(strings.TrimSuffix(path, ".md"))
	})
}

// ToolNames lists every MCP tool defined here.
func ToolNames() []string {
	out := make([]string, 0, len(mcpTools()))
	for n := range mcpTools() {
		out = append(out, n)
	}
	return out
}

// Each prompt's output is pinned by the golden tests of the package that uses it (hub, kb, node: *_golden_test.go);
// these check the package's own rules.

// Every file ends with a newline (it is dropped), so adding one in an editor never changes a prompt.
func TestFilesEndWithANewline(t *testing.T) {
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".md") {
			t.Errorf("%s: only .md files belong here", path)
		}
		raw, _ := files.ReadFile(path)
		if !strings.HasSuffix(string(raw), "\n") {
			t.Errorf("%s does not end with a newline", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// templateComment is a template comment, trims included: {{/* … */}}, {{- /* … */ -}}.
var templateComment = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)

// Every template is used: rendered from Go here, or included by another template. Only code counts: the string literals
// of the Go files and the templates without their comments, so a name that a comment still mentions (an example, a
// removed caller) is no use.
func TestEveryTemplateIsUsed(t *testing.T) {
	var src strings.Builder
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir():
		case strings.HasSuffix(path, ".md"):
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			src.WriteString(templateComment.ReplaceAllString(string(raw), ""))
		case strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fset := token.NewFileSet()
			var s scanner.Scanner
			s.Init(fset.AddFile(path, -1, len(raw)), raw, func(pos token.Position, msg string) { t.Errorf("%s: %s", pos, msg) }, 0)
			for _, tok, lit := s.Scan(); tok != token.EOF; _, tok, lit = s.Scan() {
				if tok == token.STRING {
					src.WriteString(lit + "\n")
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	names := Names()
	if len(names) < 40 {
		t.Fatalf("only %d templates parsed", len(names))
	}
	for _, n := range names {
		if !strings.Contains(src.String(), `"`+n+`"`) {
			t.Errorf("template %s is never rendered or included", n)
		}
	}
}

// A template is parsed the first time it is rendered, with the templates it includes. On a fresh set, rendering any
// one of them parses every template it may run, read here from the printed trees of the fully parsed set, so no data
// and no branch reaches "no such template"; and only those, so a process holds only the prompts it writes (#2475).
func TestEachTemplateParsesItsIncludes(t *testing.T) {
	names := Names()
	included := map[string][]string{}
	for _, name := range names {
		for _, m := range templateNode.FindAllStringSubmatch(templates.root.Lookup(name).Root.String(), -1) {
			included[name] = append(included[name], m[1])
		}
	}
	if len(included) == 0 {
		t.Fatal("no template includes another")
	}
	for _, name := range names {
		fresh := newTemplateSet()
		if _, err := fresh.lookup(name); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		seen := map[string]bool{}
		for todo := []string{name}; len(todo) > 0; {
			n := todo[len(todo)-1]
			if todo = todo[:len(todo)-1]; seen[n] {
				continue
			}
			seen[n] = true
			if fresh.root.Lookup(n) == nil {
				t.Errorf("rendering %s did not parse %s, which it may run", name, n)
			}
			todo = append(todo, included[n]...)
		}
		parsed := 0
		for _, p := range fresh.root.Templates() {
			if p.Name() != "" {
				parsed++
			}
		}
		if parsed != len(seen) {
			t.Errorf("rendering %s parsed %d templates, not only the %d it may run", name, parsed, len(seen))
		}
	}
}

var templateNode = regexp.MustCompile(`\{\{template "([^"]+)"`)

// Templates are parsed while others render: on a fresh set, goroutines render templates that share includes, each
// the same as on the fully parsed set (run it with -race).
func TestFirstRendersRunConcurrently(t *testing.T) {
	cases := []struct {
		name string
		data any
	}{
		{"voice/instructions", VoiceInstructions{}},
		{"voice/report", VoiceReport{}},
		{"assistant/snapshot_workflow", SnapshotWorkflow{Name: "Review"}},
	}
	Names() // the package's set, every template parsed
	fresh := newTemplateSet()
	var wg sync.WaitGroup
	for g := range 4 {
		for i := range cases {
			c := cases[(i+g)%len(cases)]
			wg.Go(func() {
				if got, want := fresh.render(c.name, c.data), templates.render(c.name, c.data); got != want {
					t.Errorf("%s: a first render on a fresh set gives %q, the parsed set %q", c.name, got, want)
				}
			})
		}
	}
	wg.Wait()
}

// A field the data lacks is an error, not an empty string in a prompt.
func TestMissingFieldPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("rendering with the wrong data should panic")
		}
	}()
	render("inbox/draft", struct{ Owner string }{"x"})
}

func TestSmallPrompts(t *testing.T) {
	for got, want := range map[string]string{
		RenderReadonlyTaskPlanExit():    "This task is read-only. Stay in plan mode; do not request implementation approval. Return your findings and report completion to your supervisor with report_to_supervisor.",
		RenderPlanMode():                "This session is in plan mode: commands and changes to files are refused. Read and search as needed, then reply with your findings or a step-by-step plan of the changes you would make once plan mode ends.",
		RenderPlanFirstTaskConstraint(): "Before you change anything, write a short plan: the steps you will take and how you will check each one. Work through them in order, and before you finish, check every acceptance criterion yourself and fix what does not hold.",
		RenderQuestionCancelled():       "The user closed this question without answering. Continue without an answer; do not repeat this question.",
		RenderQuestionUserSpoke():       "The user did not pick an option: they wrote a new message in this conversation instead. It is delivered when you end this turn, so end the turn now and do not ask again in this turn. Read their message then: it may be the answer; if you still need one, ask again after reading it.",
		RenderRefused("他说不行"):           "(Not executed) 他说不行",
		RenderLauncherCheck():           "Reply with exactly one word: ok",
		RenderJSONOnly("system"):        "system\n\nReply with a single JSON object only, no prose, no code fences.",
		RenderCodexInstructions("mem"):  "Read or update shared memory on demand in `mem`, starting with `MEMORY.md`.\nUse decision_request with todo_id for owner choices on managed tasks.",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// Every MCP tool file is offered by some server code (named in a Go file outside this package), and has a
// description and an object schema.
func TestEveryMCPToolIsUsed(t *testing.T) {
	var src strings.Builder
	_ = filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") &&
			!strings.HasPrefix(path, filepath.Join("..", "prompts")) {
			raw, _ := os.ReadFile(path)
			src.Write(raw)
		}
		return nil
	})
	names := ToolNames()
	if len(names) < 20 {
		t.Fatalf("only %d MCP tools", len(names))
	}
	for _, n := range names {
		tool := Tool(n)
		if !strings.Contains(src.String(), `"`+n+`"`) {
			t.Errorf("MCP tool %s is never offered", n)
		}
		if strings.TrimSpace(tool.Description) == "" || !strings.HasPrefix(string(tool.InputSchema), `{"type":"object"`) {
			t.Errorf("%s: description %q, schema %s", n, tool.Description, tool.InputSchema)
		}
	}
}

// Gemini's GenerateContentRequest FunctionDeclaration validator rejects empty enum arrays and empty-string enum
// entries with 400 INVALID_ARGUMENT. Optional string resets (such as "") belong in description and runtime parsing,
// never in enum (#9696).
func TestMCPToolSchemasHaveNoEmptyEnum(t *testing.T) {
	for _, name := range ToolNames() {
		var schema any
		if err := json.Unmarshal(Tool(name).InputSchema, &schema); err != nil {
			t.Fatalf("%s: bad JSON schema: %v", name, err)
		}
		for _, bad := range emptySchemaEnums(schema, name) {
			t.Errorf("%s", bad)
		}
	}
	var sample any
	_ = json.Unmarshal([]byte(`{"type":"object","properties":{"enum":{"type":"string","enum":["ok"]},"bad":{"type":"string","enum":["","ok"]},"nested":{"type":"array","items":{"type":"string","enum":[]}}}}`), &sample)
	if got := emptySchemaEnums(sample, "sample"); !slices.Equal(got, []string{
		`sample.properties.bad.enum contains an empty string ""`,
		`sample.properties.nested.items.enum is empty`,
	}) {
		t.Fatalf("emptySchemaEnums(sample) = %v", got)
	}
}

// Strict JSON Schema model providers reject properties whose type is only implied by enum, const, nested structure
// or a composition. A reference is the explicit exception: its target is checked in $defs. Check every embedded tool,
// including tools offered only in specialized conversations.
func TestMCPToolSchemasDeclarePropertyTypes(t *testing.T) {
	for _, name := range ToolNames() {
		var schema any
		if err := json.Unmarshal(Tool(name).InputSchema, &schema); err != nil {
			t.Fatalf("%s: bad JSON schema: %v", name, err)
		}
		for _, bad := range missingSchemaTypes(schema, name, false) {
			t.Errorf("%s", bad)
		}
	}
	var sample any
	_ = json.Unmarshal([]byte(`{"type":"object","properties":{"bad":{"enum":["x"]},"nested":{"oneOf":[{"properties":{"kind":{"const":"x"}}}]}}}`), &sample)
	if got := missingSchemaTypes(sample, "sample", false); !slices.Equal(got, []string{
		"sample.properties.bad: type is not defined",
		"sample.properties.nested: type is not defined",
		"sample.properties.nested.oneOf[0]: type is not defined",
		"sample.properties.nested.oneOf[0].properties.kind: type is not defined",
	}) {
		t.Fatalf("missingSchemaTypes(sample) = %v", got)
	}
}

func missingSchemaTypes(node any, path string, requireType bool) []string {
	obj, ok := node.(map[string]any)
	if !ok {
		return nil
	}
	var out []string
	_, hasType := obj["type"]
	_, hasProperties := obj["properties"]
	_, hasItems := obj["items"]
	_, hasEnum := obj["enum"]
	_, hasConst := obj["const"]
	_, hasRef := obj["$ref"]
	if !hasType && (requireType || hasProperties || hasItems || hasEnum || hasConst) &&
		(!hasRef || hasProperties || hasItems || hasEnum || hasConst) {
		out = append(out, path+": type is not defined")
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v := obj[k]
		switch k {
		case "enum", "const":
			continue
		case "properties", "$defs", "definitions", "patternProperties", "dependentSchemas":
			children, ok := v.(map[string]any)
			if !ok {
				continue
			}
			childKeys := make([]string, 0, len(children))
			for ck := range children {
				childKeys = append(childKeys, ck)
			}
			slices.Sort(childKeys)
			for _, ck := range childKeys {
				out = append(out, missingSchemaTypes(children[ck], path+"."+k+"."+ck, k == "properties")...)
			}
		case "items":
			switch items := v.(type) {
			case []any:
				for i, item := range items {
					out = append(out, missingSchemaTypes(item, fmt.Sprintf("%s.items[%d]", path, i), true)...)
				}
			default:
				out = append(out, missingSchemaTypes(items, path+".items", true)...)
			}
		default:
			switch v := v.(type) {
			case map[string]any:
				out = append(out, missingSchemaTypes(v, path+"."+k, false)...)
			case []any:
				for i, item := range v {
					out = append(out, missingSchemaTypes(item, fmt.Sprintf("%s.%s[%d]", path, k, i), false)...)
				}
			}
		}
	}
	return out
}

func emptySchemaEnums(node any, path string) []string {
	obj, ok := node.(map[string]any)
	if !ok {
		return nil
	}
	var out []string
	if raw, has := obj["enum"]; has {
		vals, ok := raw.([]any)
		switch {
		case !ok:
			out = append(out, path+".enum is not an array")
		case len(vals) == 0:
			out = append(out, path+".enum is empty")
		default:
			for _, v := range vals {
				if s, ok := v.(string); ok && s == "" {
					out = append(out, fmt.Sprintf(`%s.enum contains an empty string ""`, path))
				}
			}
		}
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		switch k {
		case "enum":
			continue
		case "properties", "$defs", "definitions", "patternProperties":
			if children, ok := obj[k].(map[string]any); ok {
				childKeys := make([]string, 0, len(children))
				for ck := range children {
					childKeys = append(childKeys, ck)
				}
				slices.Sort(childKeys)
				for _, ck := range childKeys {
					out = append(out, emptySchemaEnums(children[ck], path+"."+k+"."+ck)...)
				}
			}
		default:
			switch v := obj[k].(type) {
			case map[string]any:
				out = append(out, emptySchemaEnums(v, path+"."+k)...)
			case []any:
				for i, item := range v {
					out = append(out, emptySchemaEnums(item, fmt.Sprintf("%s.%s[%d]", path, k, i))...)
				}
			}
		}
	}
	return out
}

func TestUnknownToolPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("an unknown tool should panic")
		}
	}()
	Tool("no_such_tool")
}

// The evening review reads the calendar for both completed meetings and tomorrow’s agenda (#4596).
func TestEveningRoutineReadsTheCalendar(t *testing.T) {
	got := RenderEveningRoutine()
	for _, want := range []string{"Which meetings I had today", "from the connected calendar", "tomorrow's schedule", "The earliest items tomorrow"} {
		if !strings.Contains(got, want) {
			t.Errorf("the evening routine does not say %q:\n%s", want, got)
		}
	}
}

func TestRolePromptsChangeOnlyTheReplyLanguage(t *testing.T) {
	t.Parallel()
	main := func(language string) string {
		return RenderAssistantRules(AssistantRules{Language: language, Fixed: true})
	}
	supervisor := func(language string) string {
		return RenderTaskLeader(TaskLeader{Language: language, CanPlan: true})
	}
	for name, render := range map[string]func(string) string{"main": main, "supervisor": supervisor} {
		english, chinese := render("en"), render("zh-Hans")
		expected := strings.NewReplacer(
			"Reply in English.", "Reply in Simplified Chinese.",
			"Write every compaction summary in English", "Write every compaction summary in Simplified Chinese",
		).Replace(english)
		if !strings.Contains(english, "Reply in English.") || chinese != expected {
			t.Errorf("%s changed more than the output-language instructions", name)
		}
	}
}

func TestScopedReadsKeepExecutionEvidenceAcrossRoles(t *testing.T) {
	t.Parallel()
	for _, lang := range []string{"en", "zh-Hans"} {
		main := RenderAssistantRules(AssistantRules{Language: lang})
		task := RenderTaskDoneWhen([]string{"Check the result"})
		for role, body := range map[string]string{"main": main, "worker": RenderTaskWorker() + "\n" + task, "supervisor": RenderTaskLeader(TaskLeader{Language: lang}) + "\n" + task, "command": Tool("machine_exec").Description} {
			for _, rule := range []string{"line ranges", "filters", "failure tails", "real exit codes", "failure evidence", "Never rerun builds, deployments or writes for logs"} {
				if strings.Count(body, rule) != 1 {
					t.Errorf("%s %s needs exactly one %q", lang, role, rule)
				}
			}
		}
		for _, guard := range []string{"Require explicit owner authorization", "Bypass mode does not replace authorization", "Wait for the answer", "delivery_gate=live", "before acceptance"} {
			if !strings.Contains(main, guard) {
				t.Errorf("%s missing %q", lang, guard)
			}
		}
	}
}

func TestMCPSourceSettingsMatchesMainSettingsSchema(t *testing.T) {
	t.Parallel()
	text := RenderMCPSourceSettings()
	var schema struct {
		Properties struct {
			Action struct {
				Enum []string `json:"enum"`
			} `json:"action"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(Tool("main_persona_settings").InputSchema, &schema); err != nil {
		t.Fatalf("main_persona_settings schema: %v", err)
	}
	for _, action := range []string{"set", "add", "remove", "import", "export", "revert", "probe", "reload"} {
		if !slices.Contains(schema.Properties.Action.Enum, action) {
			t.Errorf("main_persona_settings schema missing action %q", action)
		}
		if !strings.Contains(text, action) {
			t.Errorf("mcp_source_settings missing action %q", action)
		}
	}
	for _, want := range []string{
		"secret_refs",
		"op://",
		"raw",
		"wire_name",
		"read_only_hint",
		"discovered_tools",
		"revert_token",
		"0 cards",
		"built-in android capability",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("mcp_source_settings missing %q", want)
		}
	}
	for _, forbidden := range []string{"~/.persona", ".claude/", "persona-work"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("mcp_source_settings must not name %q", forbidden)
		}
	}
}
