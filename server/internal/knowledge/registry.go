package knowledge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

const registryRoot = "knowledge_registry"

var registrySlug = lazyre.New(`[^a-z0-9_-]+`)

type entityRecord struct {
	EntityID     string   `json:"entity_id"`
	Type         string   `json:"type"`
	Name         string   `json:"name"`
	Aliases      []string `json:"aliases"`
	Domain       string   `json:"domain"`
	Project      string   `json:"project"`
	Path         string   `json:"path"`
	Heading      string   `json:"heading"`
	Topics       []string `json:"topics"`
	Summary      string   `json:"summary,omitempty"`
	Status       string   `json:"status,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
}

type relationRecord struct {
	Source        string   `json:"src"`
	Verb          string   `json:"rel"`
	Target        string   `json:"dst"`
	Evidence      []string `json:"evidence"`
	LastConfirmed string   `json:"last_confirmed"`
	Confidence    string   `json:"confidence"`
}

func entityFolder(entityType string) string {
	folders := map[string]string{"person": "collaborators", "team": "teams", "project": "projects", "service": "services",
		"repo": "repos", "infra": "infra", "tool": "tools", "runbook": "runbooks", "incident": "incidents", "decision": "decisions", "qa": "qa",
		"index": "indexes", "feishu_doc": "feishu_docs"}
	return folders[entityType]
}

func entityPath(entityType, id string) string {
	dir := entityFolder(entityType)
	if dir == "" {
		return ""
	}
	_, suffix, _ := strings.Cut(id, ":")
	slug := strings.NewReplacer("/", "_", " ", "_", ":", "_", "\\", "_").Replace(strings.TrimSpace(suffix))
	if slug == "" {
		return ""
	}
	return path.Join(registryRoot, "entities", dir, slug+".json")
}

func relationPath(page string) string {
	return path.Join(registryRoot, "relations", strings.TrimSuffix(page, ".md")+".jsonl")
}

func projectRegistry(p sourcePage) (string, entityRecord, []relationRecord, error) {
	m := p.Metadata
	if p.Path == "profile.md" || m.EntityID == "" {
		return "", entityRecord{}, nil, nil
	}
	name := entityPath(m.EntityType, m.EntityID)
	if name == "" {
		return "", entityRecord{}, nil, errors.New("knowledge entity has an invalid registry identity")
	}
	fields, err := pageMetadata(p.header)
	if err != nil {
		return "", entityRecord{}, nil, err
	}
	status, _ := fields["status"].(string)
	entity := entityRecord{EntityID: m.EntityID, Type: m.EntityType, Name: m.Title, Aliases: append([]string{}, m.Aliases...),
		Domain: m.Domain, Project: m.Project, Path: p.Path, Heading: m.Title, Topics: append([]string{}, m.Topics...),
		Summary: m.Summary, Status: status, SupersededBy: m.SupersededBy}
	unique := map[string]relationRecord{}
	for _, raw := range m.Relations {
		src, verb, dst := parseRelation(m.EntityID, raw)
		if src == "" || verb == "" || dst == "" {
			continue
		}
		unique[src+"\x00"+verb+"\x00"+dst] = relationRecord{Source: src, Verb: verb, Target: dst,
			Evidence: []string{p.Path}, LastConfirmed: m.LastConfirmed, Confidence: "frontmatter"}
	}
	edges := []relationRecord{}
	for _, key := range sortedKeys(unique) {
		edges = append(edges, unique[key])
	}
	return name, entity, edges, nil
}

func readManagedFile(root *os.Root, name string) ([]byte, fs.FileMode, error) {
	if err := checkParents(root, name); err != nil {
		return nil, 0, err
	}
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0600, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil, 0, errors.New("managed knowledge record is not a regular file")
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return nil, 0, errors.New("could not read a managed knowledge record")
	}
	return data, info.Mode().Perm(), nil
}

func planRegistry(root *os.Root, changed map[string]update) error {
	type desiredRecord struct {
		owner string
		data  []byte
	}
	desired := map[string]desiredRecord{}
	touched := map[string]bool{}
	for _, page := range sortedKeys(changed) {
		if !pagePath(page) {
			continue
		}
		edit := changed[page]
		touched[page] = true
		if edit.before != nil {
			old, err := parsePage(page, string(edit.before))
			if err != nil {
				return err
			}
			if name := entityPath(old.Metadata.EntityType, old.Metadata.EntityID); name != "" {
				if _, pending := desired[name]; !pending {
					desired[name] = desiredRecord{owner: page}
				}
			}
			desired[relationPath(page)] = desiredRecord{owner: page}
		}
	}
	for _, page := range sortedKeys(changed) {
		edit := changed[page]
		if !pagePath(page) || edit.after == nil {
			continue
		}
		document, err := parsePage(page, string(edit.after))
		if err != nil {
			return err
		}
		name, entity, relations, err := projectRegistry(document)
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}
		if previous, claimed := desired[name]; claimed && previous.data != nil && previous.owner != page {
			return errors.New("two knowledge pages claim the same registry identity")
		}
		data, err := encodeRegistry(entity, true)
		if err != nil {
			return err
		}
		desired[name] = desiredRecord{page, data}
		if len(relations) > 0 {
			var out bytes.Buffer
			writer := json.NewEncoder(&out)
			writer.SetEscapeHTML(false)
			for _, edge := range relations {
				if err := writer.Encode(edge); err != nil {
					return err
				}
			}
			desired[relationPath(page)] = desiredRecord{page, out.Bytes()}
		}
	}
	for _, name := range sortedKeys(desired) {
		item := desired[name]
		old, mode, err := readManagedFile(root, name)
		if err != nil {
			return err
		}
		if old != nil && strings.HasSuffix(name, ".json") {
			var existing entityRecord
			if json.Unmarshal(old, &existing) != nil || !touched[existing.Path] {
				return errors.New("registry record is owned by a different document")
			}
		}
		if sameRegistry(old, item.data) {
			continue
		}
		if item.data != nil && redact(string(item.data), "") != string(item.data) {
			return errors.New("generated knowledge registry contains sensitive values")
		}
		changed[name] = update{before: old, after: item.data, mode: mode}
	}
	return nil
}

func encodeRegistry(value any, indent bool) ([]byte, error) {
	var b bytes.Buffer
	writer := json.NewEncoder(&b)
	writer.SetEscapeHTML(false)
	if indent {
		writer.SetIndent("", "  ")
	}
	err := writer.Encode(value)
	return b.Bytes(), err
}

func sameRegistry(a, b []byte) bool {
	if slices.Equal(a, b) {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return slices.EqualFunc(bytes.Split(bytes.TrimSpace(a), []byte("\n")), bytes.Split(bytes.TrimSpace(b), []byte("\n")), func(x, y []byte) bool {
		var left, right bytes.Buffer
		return json.Compact(&left, x) == nil && json.Compact(&right, y) == nil && bytes.Equal(left.Bytes(), right.Bytes())
	}) || sameJSON(a, b)
}

func sameJSON(a, b []byte) bool {
	var left, right any
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
		return false
	}
	x, _ := json.Marshal(left)
	y, _ := json.Marshal(right)
	return bytes.Equal(x, y)
}
