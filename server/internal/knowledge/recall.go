package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path"
	"slices"
	"strings"
)

type recallCase struct {
	ID            string   `json:"id"`
	Query         string   `json:"query"`
	Class         string   `json:"class"`
	Category      string   `json:"category"`
	ExpectedPaths []string `json:"expected_paths"`
}

type recallFile struct {
	Cases []recallCase `json:"cases"`
}

func recallName(page string) string {
	return path.Join("benchmarks/recall/cases", strings.TrimSuffix(page, ".md")+".json")
}

func loadRecall(root *os.Root, name string) (recallFile, []byte, error) {
	var file recallFile
	if err := checkParents(root, name); err != nil {
		return file, nil, err
	}
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return file, nil, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return file, nil, errors.New("recall fixture must be a regular file")
	}
	raw, err := root.ReadFile(name)
	if err != nil || json.Unmarshal(raw, &file) != nil {
		return file, nil, errors.New("could not read saved recall questions")
	}
	return file, raw, nil
}

func createRecallCase(page, query string) recallCase {
	key := sha256.Sum256([]byte(page + "\x00" + query))
	return recallCase{ID: "recall_" + hex.EncodeToString(key[:6]), Query: query, Class: "positive",
		Category: "verified_write", ExpectedPaths: []string{page}}
}

func planRecall(root *os.Root, c Change, result ChangeResult, changes map[string]update) error {
	from := recallName(c.Paths[0])
	file, original, err := loadRecall(root, from)
	if err != nil {
		return err
	}
	file.Cases = slices.DeleteFunc(file.Cases, func(saved recallCase) bool { return slices.Contains(result.Lost, saved.Query) })
	switch c.Operation {
	case "retire", "remove":
		for _, page := range c.Paths {
			name := recallName(page)
			_, raw, err := loadRecall(root, name)
			if err != nil {
				return err
			}
			if raw != nil {
				changes[name] = update{before: raw, mode: 0600}
			}
		}
		return nil
	case "move":
		if original == nil {
			return nil
		}
		to := recallName(c.Paths[1])
		if _, old, err := loadRecall(root, to); err != nil || old != nil {
			return errors.New("recall fixture already exists at the destination")
		}
		for i, existing := range file.Cases {
			file.Cases[i] = createRecallCase(c.Paths[1], existing.Query)
		}
		changes[from] = update{before: original, mode: 0600}
		from, original = to, nil
	default:
		for _, proof := range result.Recall {
			if !slices.ContainsFunc(file.Cases, func(saved recallCase) bool { return saved.Query == proof.Query }) {
				file.Cases = append(file.Cases, createRecallCase(c.Paths[0], proof.Query))
			}
		}
	}
	if len(file.Cases) == 0 {
		if original != nil {
			changes[from] = update{before: original, mode: 0600}
		}
		return nil
	}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if !slices.Equal(original, data) {
		changes[from] = update{before: original, after: data, mode: 0600}
	}
	return nil
}

func savedQuestions(root *os.Root, c Change) ([]string, error) {
	if c.Operation != "patch" && c.Operation != "upsert" && c.Operation != "move" {
		return nil, nil
	}
	saved, _, err := loadRecall(root, recallName(c.Paths[0]))
	if err != nil {
		return nil, err
	}
	questions := make([]string, 0, len(saved.Cases))
	for _, proof := range saved.Cases {
		if !slices.Contains(c.Verify, proof.Query) {
			questions = append(questions, proof.Query)
		}
	}
	return questions, nil
}

type RecallChange struct {
	TransactionOptions
	Source      string
	Destination string
	Queries     []string
}

func (e *Engine) Recall(ctx context.Context, page string) ([]RecallResult, error) {
	result := []RecallResult{}
	if !pagePath(page) || !strings.HasPrefix(page, "knowledge/") {
		return result, errors.New("recall requires an authored page")
	}
	err := e.view(ctx, func(r repo) error {
		var file recallFile
		var corpus searchSnapshot
		if err := r.quiet(func() error {
			root, err := os.OpenRoot(r.Path)
			if err != nil {
				return errors.New("could not open knowledge checkout")
			}
			defer root.Close()
			if file, _, err = loadRecall(root, recallName(page)); err != nil || len(file.Cases) == 0 {
				return err
			}
			corpus, err = e.indexed(ctx, r)
			return err
		}); err != nil {
			return err
		}
		for _, c := range file.Cases {
			if err := ctx.Err(); err != nil {
				return err
			}
			result = append(result, rankOf(corpus.ranker(), redact(c.Query, r.Path), page, e.now()))
		}
		return nil
	})
	return result, err
}

func (e *Engine) EditRecall(ctx context.Context, c RecallChange) (ChangeResult, error) {
	if len(c.Queries) == 0 || !pagePath(c.Source) || !strings.HasPrefix(c.Source, "knowledge/") ||
		c.Destination != "" && (!pagePath(c.Destination) || !strings.HasPrefix(c.Destination, "knowledge/") || c.Source == c.Destination) {
		return ChangeResult{}, errors.New("valid recall pages and at least one query are required")
	}
	return e.transact(ctx, c.TransactionOptions, func(ctx context.Context, r repo, root *os.Root, result *ChangeResult) (map[string]update, error) {
		source := recallName(c.Source)
		before, old, err := loadRecall(root, source)
		if err != nil {
			return nil, err
		}
		requested := map[string]bool{}
		for _, query := range c.Queries {
			if redact(query, r.Path) != query {
				return nil, errors.New("recall query contains sensitive data")
			}
			requested[query] = true
		}
		kept, moving := []recallCase{}, []recallCase{}
		for _, entry := range before.Cases {
			if requested[entry.Query] {
				moving = append(moving, entry)
			} else {
				kept = append(kept, entry)
			}
		}
		if len(moving) != len(requested) {
			return nil, errors.New("a recall query is not saved for the source page")
		}
		if c.Destination == "" && len(kept) == 0 {
			return nil, errors.New("keep at least one saved recall question")
		}
		changes := map[string]update{}
		var data []byte
		if len(kept) > 0 {
			data, err = encodeRegistry(recallFile{Cases: kept}, true)
			if err != nil {
				return nil, err
			}
		}
		changes[source] = update{before: old, after: data, mode: 0600}
		if c.Destination == "" {
			return changes, nil
		}
		destination := recallName(c.Destination)
		target, targetRaw, err := loadRecall(root, destination)
		if err != nil {
			return nil, err
		}
		corpus, err := e.indexed(ctx, r)
		if err != nil {
			return nil, err
		}
		for _, entry := range moving {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			found := rankOf(corpus.ranker(), entry.Query, c.Destination, e.now())
			result.Recall = append(result.Recall, found)
			if !found.Matched {
				return nil, errors.New("destination page did not match the recall query")
			}
			if !slices.ContainsFunc(target.Cases, func(c recallCase) bool { return c.Query == entry.Query }) {
				target.Cases = append(target.Cases, createRecallCase(c.Destination, entry.Query))
			}
		}
		targetData, err := encodeRegistry(target, true)
		if err != nil {
			return nil, err
		}
		if !sameJSON(targetRaw, targetData) {
			changes[destination] = update{before: targetRaw, after: targetData, mode: 0600}
		}
		return changes, nil
	})
}
