// Package tooldocs serves two-level English tool documentation for tool_info(name, topic?):
// embedded core guides (SKILL.md) and reference topics (references/*.md and _shared/*.md),
// merged with an optional local override directory (such as ~/.persona/tool_docs).
package tooldocs

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const maxLocalDocBytes = 256 << 10 // 256 KiB cap per local markdown file

//go:embed all:tool_docs
var embedded embed.FS

// Options configures a Store. LocalDir may be empty to disable local overrides.
type Options struct {
	LocalDir string
}

// Store serves embedded two-level tool docs with an optional local filesystem overlay.
type Store struct {
	localDir string
}

// New constructs a Store. It holds no mutable state and is safe for concurrent use.
func New(opts Options) *Store {
	return &Store{localDir: strings.TrimSpace(opts.LocalDir)}
}

// Catalog is the caller's authorized tool inventory for one session.
type Catalog struct {
	Tools    []proto.Tool
	Disabled []string
}

// Request is the strict input to tool_info(name, topic?).
type Request struct {
	Name  string `json:"name"`
	Topic string `json:"topic,omitempty"`
}

// Topic describes one level-2 reference topic in a tool's topic index.
type Topic struct {
	Name    string
	Summary string
	Body    string
}

// Document is the resolved two-level documentation for one tool.
type Document struct {
	Core   string
	Topics []Topic
}

// Lookup answers one tool_info(name, topic?) query strictly within cat.Tools.
func (s *Store) Lookup(cat Catalog, req Request) (string, bool) {
	name := strings.TrimSpace(req.Name)
	topic := strings.TrimSpace(req.Topic)
	if name == "" {
		return missingToolError("tool_info requires a tool name.", cat.Tools), true
	}
	idx := slices.IndexFunc(cat.Tools, func(t proto.Tool) bool { return t.Name == name })
	if idx < 0 {
		if slices.Contains(cat.Disabled, name) {
			return fmt.Sprintf("%q is disabled by the owner's tool policy.", name), true
		}
		return missingToolError(fmt.Sprintf("Tool %q is not available in this session.", name), cat.Tools), true
	}
	tool := cat.Tools[idx]
	doc := s.Resolve(tool.Name, tool.Description)
	if topic == "" {
		return renderLevel1(tool, doc), false
	}
	if !validSegment(topic) {
		return unknownTopicError(tool.Name, topic, doc.Topics), true
	}
	for _, t := range doc.Topics {
		if t.Name == topic {
			return fmt.Sprintf("# %s / %s\n\n%s", tool.Name, t.Name, t.Body), false
		}
	}
	return unknownTopicError(tool.Name, topic, doc.Topics), true
}

// Resolve merges embedded docs and any local overlay for toolName.
func (s *Store) Resolve(toolName, fallbackDescription string) Document {
	local := s.openLocalRoot()
	if local != nil {
		defer local.Close()
	}
	var core string
	var shared []string
	if validSegment(toolName) {
		if raw, ok := readEmbedded("tool_docs/" + toolName + "/SKILL.md"); ok {
			meta, body := parseMarkdown(raw)
			core = body
			shared = appendUnique(shared, meta.sharedTopics...)
		}
		if raw, ok := readLocalFile(local, toolName, "SKILL.md"); ok {
			meta, body := parseMarkdown(raw)
			core = body
			shared = appendUnique(shared, meta.sharedTopics...)
		}
		if raw, ok := readLocalFile(local, toolName, "SKILL.append.md"); ok {
			meta, body := parseMarkdown(raw)
			shared = appendUnique(shared, meta.sharedTopics...)
			core = appendMarkdown(core, body)
		}
	}
	if strings.TrimSpace(core) == "" {
		core = strings.TrimSpace(fallbackDescription)
	}
	if core == "" {
		core = "No core guide is defined for this tool yet. Follow its input schema and any returned errors."
	}

	topicsByName := map[string]Topic{}
	// 1. Shared topics declared by SKILL.md (embedded, optionally overridden/appended locally).
	for _, name := range shared {
		if !validSegment(name) {
			continue
		}
		if t, ok := loadSharedTopic(local, name); ok {
			topicsByName[name] = t
		}
	}
	// 2. Embedded per-tool references.
	if validSegment(toolName) {
		dir := "tool_docs/" + toolName + "/references"
		if entries, err := fs.ReadDir(embedded, dir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				topicName, ok := topicFileName(e.Name())
				if !ok {
					continue
				}
				if raw, ok := readEmbedded(dir + "/" + e.Name()); ok {
					topicsByName[topicName] = buildTopic(topicName, raw)
				}
			}
		}
		// 3. Local per-tool references (override or add new topics, plus *.append.md).
		mergeLocalReferences(local, toolName, topicsByName)
	}

	names := make([]string, 0, len(topicsByName))
	for name := range topicsByName {
		names = append(names, name)
	}
	slices.Sort(names)
	topics := make([]Topic, 0, len(names))
	for _, name := range names {
		topics = append(topics, topicsByName[name])
	}
	return Document{Core: core, Topics: topics}
}

func loadSharedTopic(local *os.Root, topicName string) (Topic, bool) {
	var base string
	var summary string
	found := false
	if raw, ok := readEmbedded("tool_docs/_shared/" + topicName + ".md"); ok {
		t := buildTopic(topicName, raw)
		base, summary, found = t.Body, t.Summary, true
	}
	if raw, ok := readLocalFile(local, "_shared", topicName+".md"); ok {
		t := buildTopic(topicName, raw)
		base, summary, found = t.Body, t.Summary, true
	}
	if raw, ok := readLocalFile(local, "_shared", topicName+".append.md"); ok {
		meta, body := parseMarkdown(raw)
		if !found && meta.summary != "" {
			summary = meta.summary
		}
		base = appendMarkdown(base, body)
		found = true
	}
	if !found {
		return Topic{}, false
	}
	if summary == "" {
		summary = inferSummary(base, topicName)
	}
	return Topic{Name: topicName, Summary: summary, Body: base}, true
}

func mergeLocalReferences(local *os.Root, toolName string, out map[string]Topic) {
	if local == nil {
		return
	}
	entries, err := fs.ReadDir(local.FS(), path.Join(toolName, "references"))
	if err != nil {
		return
	}
	var appends []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if base, isAppend := strings.CutSuffix(name, ".append.md"); isAppend {
			if validSegment(base) {
				appends = append(appends, name)
			}
			continue
		}
		topicName, ok := topicFileName(name)
		if !ok {
			continue
		}
		raw, ok := readLocalFile(local, toolName, "references", name)
		if !ok {
			continue
		}
		out[topicName] = buildTopic(topicName, raw)
	}
	slices.Sort(appends)
	for _, name := range appends {
		topicName := strings.TrimSuffix(name, ".append.md")
		raw, ok := readLocalFile(local, toolName, "references", name)
		if !ok {
			continue
		}
		meta, body := parseMarkdown(raw)
		cur, exists := out[topicName]
		if !exists {
			cur = Topic{Name: topicName, Summary: meta.summary}
		}
		cur.Body = appendMarkdown(cur.Body, body)
		if cur.Summary == "" {
			cur.Summary = inferSummary(cur.Body, topicName)
		}
		out[topicName] = cur
	}
}

func renderLevel1(tool proto.Tool, doc Document) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n## Input Schema\n\n```json\n%s\n```\n\n## Core Guide\n\n%s\n\n## Topics\n\n",
		tool.Name, formatSchema(tool.InputSchema), doc.Core)
	if len(doc.Topics) == 0 {
		fmt.Fprintf(&b, "No reference topics are defined for `%s`.", tool.Name)
		return b.String()
	}
	for _, t := range doc.Topics {
		fmt.Fprintf(&b, "- `%s`: %s\n", t.Name, t.Summary)
	}
	fmt.Fprintf(&b, "\nCall `tool_info` with `{\"name\": %s, \"topic\": \"<topic>\"}` for detailed rules, examples, and pitfalls.",
		strconv.Quote(tool.Name))
	return b.String()
}

func formatSchema(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return `{"type":"object","properties":{}}`
	}
	var out bytes.Buffer
	if err := json.Indent(&out, trimmed, "", "  "); err != nil {
		return string(trimmed)
	}
	return out.String()
}

func missingToolError(prefix string, tools []proto.Tool) string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	slices.Sort(names)
	if len(names) == 0 {
		return prefix + " No Persona tools are currently available in this session."
	}
	return prefix + "\nAvailable tools: " + strings.Join(names, ", ") + "."
}

func unknownTopicError(toolName, topic string, topics []Topic) string {
	if len(topics) == 0 {
		return fmt.Sprintf("No reference topics are defined for %q. Call tool_info {\"name\": %s} for its schema and core guide.",
			toolName, strconv.Quote(toolName))
	}
	names := make([]string, 0, len(topics))
	for _, t := range topics {
		names = append(names, t.Name)
	}
	return fmt.Sprintf("Unknown topic %q for %q. Available topics: %s. Call tool_info {\"name\": %s} for the schema and topic index.",
		topic, toolName, strings.Join(names, ", "), strconv.Quote(toolName))
}

func readEmbedded(p string) (string, bool) {
	b, err := embedded.ReadFile(path.Clean(p))
	if err != nil {
		return "", false
	}
	return string(b), true
}

func (s *Store) openLocalRoot() *os.Root {
	if s.localDir == "" {
		return nil
	}
	root, err := os.OpenRoot(s.localDir)
	if err != nil {
		return nil
	}
	return root
}

func readLocalFile(root *os.Root, parts ...string) (string, bool) {
	if root == nil || len(parts) == 0 {
		return "", false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) {
			return "", false
		}
	}
	rel := path.Join(parts...)
	if !fs.ValidPath(rel) {
		return "", false
	}
	f, err := root.Open(rel)
	if err != nil {
		return "", false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxLocalDocBytes {
		return "", false
	}
	b, err := io.ReadAll(io.LimitReader(f, maxLocalDocBytes+1))
	if err != nil || len(b) > maxLocalDocBytes {
		return "", false
	}
	return string(b), true
}

func validSegment(s string) bool {
	if s == "" || len(s) > 96 || s[0] == '.' || s[0] == '_' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func topicFileName(filename string) (string, bool) {
	if strings.HasSuffix(filename, ".append.md") {
		return "", false
	}
	base, ok := strings.CutSuffix(filename, ".md")
	if !ok || !validSegment(base) {
		return "", false
	}
	return base, true
}

type frontMatter struct {
	summary      string
	sharedTopics []string
}

func parseMarkdown(raw string) (frontMatter, string) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	var meta frontMatter
	if !strings.HasPrefix(text, "---\n") {
		return meta, strings.TrimSpace(text)
	}
	rest := text[len("---\n"):]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		if strings.HasSuffix(rest, "\n---") {
			end = len(rest) - len("\n---")
		} else {
			return meta, strings.TrimSpace(text)
		}
	}
	header := rest[:end]
	body := rest[end+len("\n---"):]
	inShared := false
	for _, line := range strings.Split(header, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if inShared {
			if item, ok := strings.CutPrefix(trimmed, "- "); ok {
				if val := strings.Trim(strings.TrimSpace(item), `"'`); val != "" {
					meta.sharedTopics = append(meta.sharedTopics, val)
				}
				continue
			}
			inShared = false
		}
		if val, ok := strings.CutPrefix(trimmed, "summary:"); ok {
			meta.summary = strings.Trim(strings.TrimSpace(val), `"'`)
			continue
		}
		if val, ok := strings.CutPrefix(trimmed, "shared_topics:"); ok {
			val = strings.TrimSpace(val)
			if val == "" {
				inShared = true
				continue
			}
			val = strings.TrimPrefix(val, "[")
			val = strings.TrimSuffix(val, "]")
			for _, part := range strings.Split(val, ",") {
				if item := strings.Trim(strings.TrimSpace(part), `"'`); item != "" {
					meta.sharedTopics = append(meta.sharedTopics, item)
				}
			}
		}
	}
	return meta, strings.TrimSpace(body)
}

func buildTopic(name, raw string) Topic {
	meta, body := parseMarkdown(raw)
	summary := meta.summary
	if summary == "" {
		summary = inferSummary(body, name)
	}
	return Topic{Name: name, Summary: summary, Body: body}
}

func inferSummary(body, fallback string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
		if trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

func appendMarkdown(base, extra string) string {
	base = strings.TrimSpace(base)
	extra = strings.TrimSpace(extra)
	switch {
	case base == "":
		return extra
	case extra == "":
		return base
	default:
		return base + "\n\n" + extra
	}
}

func appendUnique(dst []string, items ...string) []string {
	for _, item := range items {
		if !slices.Contains(dst, item) {
			dst = append(dst, item)
		}
	}
	return dst
}

// EmbeddedFS returns the embedded tool_docs filesystem for validation tests.
func EmbeddedFS() fs.FS {
	sub, _ := fs.Sub(embedded, "tool_docs")
	return sub
}
