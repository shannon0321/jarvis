package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type SourceRequest struct {
	Queries       []string `json:"queries,omitempty"`
	Documents     []string `json:"documents,omitempty"`
	Sources       []string `json:"sources,omitempty"`
	PageSize      int      `json:"page_size,omitempty"`
	MaxPages      int      `json:"max_pages,omitempty"`
	MaxDocs       int      `json:"max_docs,omitempty"`
	Force         bool     `json:"force,omitempty"`
	DryRun        bool     `json:"dry_run,omitempty"`
	PruneExcluded bool     `json:"prune_excluded,omitempty"`
}

type sourcePlan struct {
	Documents []struct {
		Path     string `json:"path"`
		Markdown string `json:"markdown"`
	} `json:"documents"`
	Remove []string `json:"remove"`
}

var curatorFields = []string{"domain", "project", "summary", "topics", "aliases", "relations", "summary_updated_at", "summary_source"}

func (e *Engine) SyncSource(ctx context.Context, name string, request SourceRequest, opts TransactionOptions) (ChangeResult, error) {
	plan, err := e.sourcePlan(ctx, name, request)
	if err != nil {
		return ChangeResult{}, err
	}
	opts.DryRun = request.DryRun
	if opts.Message == "" {
		opts.Message = "knowledge: synchronize external references"
	}
	return e.transact(ctx, opts, func(_ context.Context, r repo, root *os.Root, _ *ChangeResult) (map[string]update, error) {
		updates := map[string]update{}
		for _, doc := range plan.Documents {
			if !pagePath(doc.Path) || !isCache(doc.Path) || len(doc.Markdown) > 1<<20 {
				return nil, errors.New("source adapter returned an invalid cache path or size")
			}
			if _, duplicate := updates[doc.Path]; duplicate {
				return nil, errors.New("source adapter returned a duplicate page")
			}
			old, mode, err := readManagedFile(root, doc.Path)
			if err != nil {
				return nil, err
			}
			markdown, err := mergeSource(doc.Markdown, old, r.Path)
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(old, markdown) {
				updates[doc.Path] = update{before: old, after: markdown, mode: mode}
			}
		}
		for _, name := range plan.Remove {
			if !request.PruneExcluded || !pagePath(name) || !isCache(name) {
				return nil, errors.New("source adapter returned an unexpected cache removal")
			}
			if _, duplicate := updates[name]; duplicate {
				return nil, errors.New("source adapter updated and removed one path")
			}
			old, mode, err := readManagedFile(root, name)
			if err != nil {
				return nil, err
			}
			if old != nil {
				updates[name] = update{before: old, mode: mode}
			}
		}
		if err := planRegistry(root, updates); err != nil {
			return nil, err
		}
		return updates, nil
	})
}

func (e *Engine) sourcePlan(ctx context.Context, name string, request SourceRequest) (sourcePlan, error) {
	var plan sourcePlan
	file, err := os.Open(filepath.Join(e.state, "source-adapters.json"))
	if err != nil {
		return plan, errors.New("configure a local source adapter before synchronizing")
	}
	defer file.Close()
	var adapters map[string]string
	if json.NewDecoder(io.LimitReader(file, 16<<10)).Decode(&adapters) != nil ||
		!filepath.IsAbs(adapters[name]) {
		return plan, errors.New("source adapter requires an absolute executable path")
	}
	input, err := json.Marshal(request)
	if err != nil {
		return plan, err
	}
	cmd := exec.CommandContext(ctx, adapters[name])
	cmd.Stdin = bytes.NewReader(input)
	var stdout limitedSourceOutput
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return plan, errors.New("source adapter failed; cached knowledge was preserved")
	}
	decoder := json.NewDecoder(&stdout.buffer)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&plan); err != nil {
		return plan, errors.New("source adapter returned invalid JSON")
	}
	return plan, nil
}

type limitedSourceOutput struct{ buffer bytes.Buffer }

func (w *limitedSourceOutput) Write(data []byte) (int, error) {
	if w.buffer.Len()+len(data) > 12<<20 {
		return 0, errors.New("source adapter exceeded its output limit")
	}
	return w.buffer.Write(data)
}

func mergeSource(new string, old []byte, root string) ([]byte, error) {
	header, body, _, err := splitFrontmatter(redact(new, root))
	if err != nil {
		return nil, err
	}
	meta, err := pageMetadata(header)
	if err != nil {
		return nil, err
	}
	token, _ := meta["token"].(string)
	if token == "" || strings.Contains(token, "[REDACTED") {
		return nil, errors.New("source cache requires a document identifier")
	}
	allowed := []string{"title", "token", "url", "feishu_entity_type", "doc_type", "update_time", "last_synced_at", "sync_source", "total_length"}
	for key := range meta {
		if !slices.Contains(allowed, key) {
			delete(meta, key)
		}
	}
	if old != nil {
		h, _, _, err := splitFrontmatter(string(old))
		if err != nil {
			return nil, err
		}
		previous, err := pageMetadata(h)
		if err != nil {
			return nil, err
		}
		if previous["token"] != nil && previous["token"] != token {
			return nil, errors.New("source adapter tried to change the cache's identity")
		}
		for key, value := range previous {
			if slices.Contains(curatorFields, key) || !slices.Contains(allowed, key) {
				if !slices.Contains([]string{"type", "role", "entity_id", "entity_type", "source", "visibility"}, key) {
					meta[key] = value
				}
			}
		}
	}
	data, err := yaml.Marshal(meta)
	if err != nil {
		return nil, errors.New("could not encode source metadata")
	}
	out := assemblePage(strings.TrimSuffix(string(data), "\n"), body)
	if redact(string(out), root) != string(out) {
		return nil, errors.New("source metadata contains sensitive values")
	}
	return out, nil
}
