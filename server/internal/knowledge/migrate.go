package knowledge

import (
	"context"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var (
	importedIdentity = lazyre.New(`^>[ \t]*entity_(?:id|type):[ \t]*\x60[^\x60]*\x60[ \t]*$`)
	importedDate     = lazyre.New(`\*\*最后确认\*\*:[ \t]*([0-9]{4}-[0-9]{2}-[0-9]{2})`)
)

func (e *Engine) Migrate(ctx context.Context, opts TransactionOptions) (ChangeResult, error) {
	if opts.DryRun && opts.Message == "" {
		opts.Message = "knowledge: review schema migration"
	}
	return e.transact(ctx, opts, func(ctx context.Context, r repo, root *os.Root, _ *ChangeResult) (map[string]update, error) {
		pages, err := e.corpus(ctx, r)
		if err != nil {
			return nil, err
		}
		type candidate struct {
			page   sourcePage
			meta   map[string]any
			before map[string]any
			body   string
			update update
		}
		renamed := map[string]string{}
		planned := []candidate{}
		for _, page := range pages {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if page.Path == "profile.md" {
				continue
			}
			raw, mode, err := readManagedFile(root, page.Path)
			if err != nil {
				return nil, err
			}
			p, err := parsePage(page.Path, string(raw))
			if err != nil {
				return nil, err
			}
			before, err := pageMetadata(p.header)
			if err != nil {
				return nil, err
			}
			meta := maps.Clone(before)
			delete(meta, "visibility")
			body := p.body
			if isCache(page.Path) {
				normalizeCache(meta)
				body = redact(body, r.Path)
			} else {
				old, newID := normalizeAuthored(meta)
				if old != "" && newID != "" && old != newID {
					renamed[old] = newID
				}
				evidence := metadataList(meta["source"])
				if slices.Contains(evidence, "migrated") {
					if m := importedDate.FindStringSubmatch(body); len(m) > 1 {
						if confirmed, ok := meta["last_confirmed"].(string); ok && m[1] < confirmed {
							meta["last_confirmed"] = m[1]
						}
					}
				}
				body = strings.Join(slices.DeleteFunc(strings.Split(body, "\n"), importedIdentity.MatchString), "\n")
			}
			planned = append(planned, candidate{page: p, meta: meta, before: before, body: body, update: update{before: raw, mode: mode}})
		}
		next := map[string]update{}
		for _, edit := range planned {
			current := metadataList(edit.meta["relations"])
			relations := slices.Clone(current)
			for i, raw := range relations {
				fields := strings.Split(raw, "|")
				for j, part := range fields {
					if newID := renamed[strings.TrimSpace(part)]; newID != "" {
						fields[j] = newID
					}
				}
				relations[i] = strings.Join(fields, "|")
			}
			if !slices.Equal(relations, current) {
				edit.meta["relations"] = relations
			}
			if key, ok := edit.meta["superseded_by"].(string); ok && renamed[key] != "" {
				edit.meta["superseded_by"] = renamed[key]
			}
			header := edit.page.header
			if !reflect.DeepEqual(edit.meta, edit.before) {
				if header, err = updateHeader(header, edit.meta); err != nil {
					return nil, err
				}
			}
			data := assemblePage(header, edit.body)
			if isCache(edit.page.Path) {
				data = []byte(redact(string(data), r.Path))
			}
			if slices.Equal(data, edit.update.before) {
				continue
			}
			if redact(string(data), r.Path) != string(data) {
				return nil, errors.New("migrated record would contain unredacted private values")
			}
			edit.update.after = data
			next[edit.page.Path] = edit.update
		}
		if err := planRegistry(root, next); err != nil {
			return nil, err
		}
		return next, nil
	})
}

func normalizeCache(meta map[string]any) {
	if old, ok := meta["source"]; ok {
		if _, exists := meta["sync_source"]; !exists {
			meta["sync_source"] = old
		}
		delete(meta, "source")
	}
	for _, field := range []string{"type", "role", "entity_type", "entity_id"} {
		delete(meta, field)
	}
}

func normalizeAuthored(meta map[string]any) (string, string) {
	kind, _ := meta["entity_type"].(string)
	role, _ := meta["role"].(string)
	old, _ := meta["entity_id"].(string)
	switch {
	case kind == "organization":
		kind = "team"
	case kind == "project" && role == "service":
		kind = "service"
	}
	next := old
	if spec, ok := kinds()[kind]; ok && kind != "feishu_doc" {
		meta["entity_type"], meta["type"], meta["role"] = kind, spec.Type, spec.Role
		if prefix, slug, valid := strings.Cut(old, ":"); valid && slug != "" && kind != "index" && prefix != kind {
			next = kind + ":" + slug
			meta["entity_id"] = next
		}
	}
	if meta["status"] == "current" {
		delete(meta, "status")
	}
	if raw, present := meta["source"]; present {
		var translated []string
		for _, value := range metadataList(raw) {
			for part := range strings.SplitSeq(value, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				for _, kind := range translateEvidence(part) {
					if !slices.Contains(translated, kind) {
						translated = append(translated, kind)
					}
				}
			}
		}
		if translated == nil {
			translated = []string{}
		}
		if !slices.Equal(translated, metadataList(raw)) || reflect.TypeOf(raw) == reflect.TypeOf("") {
			meta["source"] = translated
		}
	}
	return old, next
}

func translateEvidence(value string) []string {
	switch value {
	case "registry_migration":
		return []string{"migrated"}
	case "user", "screenshot":
		return []string{"user_confirmed"}
	case "meeting_summary", "issue":
		return []string{"doc"}
	case "code_and_command", "code_and_live_test", "code_and_test", "code_and_doc", "command_and_doc":
		return strings.Split(value, "_and_")
	default:
		return []string{value}
	}
}
