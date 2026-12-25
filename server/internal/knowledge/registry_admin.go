package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

type RegistryEntry struct {
	Name    string   `json:"name,omitempty"`
	Domain  string   `json:"domain,omitempty"`
	Aliases []string `json:"aliases"`
}

type RegistryOverview struct {
	Domains   map[string]RegistryEntry `json:"domains"`
	Projects  map[string]RegistryEntry `json:"projects"`
	Directory string                   `json:"registry_dir"`
}

type RegistryChange struct {
	TransactionOptions
	Kind   string
	Key    string
	Name   string
	Domain string
	Add    []string
	Remove []string
}

func loadNamed(root *os.Root, kind string) (map[string]RegistryEntry, error) {
	dir := path.Join(registryRoot, kind)
	items := map[string]RegistryEntry{}
	list, err := fs.ReadDir(root.FS(), dir)
	if errors.Is(err, os.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return nil, errors.New("could not read registry directory")
	}
	for _, entry := range list {
		if !entry.Type().IsRegular() || path.Ext(entry.Name()) != ".json" {
			continue
		}
		raw, _, err := readManagedFile(root, path.Join(dir, entry.Name()))
		var item RegistryEntry
		if err != nil || json.Unmarshal(raw, &item) != nil {
			return nil, errors.New("invalid named registry entry")
		}
		if item.Aliases == nil {
			item.Aliases = []string{}
		}
		items[strings.TrimSuffix(entry.Name(), ".json")] = item
	}
	return items, nil
}

func registryOverview(root *os.Root) (RegistryOverview, error) {
	domains, err := loadNamed(root, "domains")
	if err != nil {
		return RegistryOverview{}, err
	}
	projects, err := loadNamed(root, "projects")
	return RegistryOverview{domains, projects, registryRoot}, err
}

func (e *Engine) Registry(ctx context.Context) (RegistryOverview, error) {
	var out RegistryOverview
	err := e.view(ctx, func(r repo) error {
		if err := r.quiet(func() error {
			root, err := os.OpenRoot(r.Path)
			if err != nil {
				return errors.New("could not open knowledge checkout")
			}
			defer root.Close()
			out, err = registryOverview(root)
			return err
		}); err != nil {
			return err
		}
		for _, items := range []map[string]RegistryEntry{out.Domains, out.Projects} {
			for key, item := range items {
				item.Name = redact(item.Name, r.Path)
				item.Domain = redact(item.Domain, r.Path)
				for i, alias := range item.Aliases {
					item.Aliases[i] = redact(alias, r.Path)
				}
				items[key] = item
			}
		}
		return nil
	})
	return out, err
}

func (e *Engine) UpdateRegistry(ctx context.Context, c RegistryChange) (ChangeResult, error) {
	switch c.Kind {
	case "rebuild":
		return e.transact(ctx, c.TransactionOptions, func(ctx context.Context, r repo, root *os.Root, _ *ChangeResult) (map[string]update, error) {
			pages, err := e.corpus(ctx, r)
			if err != nil {
				return nil, err
			}
			return rebuildPlan(root, pages)
		})
	case "domain", "project":
		if c.Key == "" || registrySlug.MatchString(c.Key) {
			return ChangeResult{}, errors.New("registry key must be a lowercase slug")
		}
	default:
		return ChangeResult{}, errors.New("invalid registry operation")
	}
	return e.transact(ctx, c.TransactionOptions, func(_ context.Context, r repo, root *os.Root, _ *ChangeResult) (map[string]update, error) {
		known, err := registryOverview(root)
		if err != nil {
			return nil, err
		}
		group := known.Domains
		if c.Kind == "project" {
			group = known.Projects
		}
		entry := group[c.Key]
		if c.Name != "" {
			entry.Name = c.Name
		}
		if c.Domain != "" {
			entry.Domain = c.Domain
		}
		if c.Kind == "project" && known.Domains[entry.Domain].Name == "" {
			return nil, errors.New("project requires a registered domain")
		}
		if c.Kind == "domain" && entry.Name == "" {
			return nil, errors.New("a domain requires a display name")
		}
		for _, alias := range c.Remove {
			if !slices.Contains(entry.Aliases, alias) {
				return nil, errors.New("cannot remove an absent alias")
			}
		}
		entry.Aliases = slices.DeleteFunc(entry.Aliases, func(alias string) bool { return slices.Contains(c.Remove, alias) })
		for _, alias := range c.Add {
			if !validAlias(alias) {
				return nil, errors.New("invalid registry alias")
			}
			if !slices.Contains(entry.Aliases, alias) {
				entry.Aliases = append(entry.Aliases, alias)
			}
		}
		if entry.Aliases == nil {
			entry.Aliases = []string{}
		}
		for _, other := range []struct {
			kind   string
			values map[string]RegistryEntry
		}{{"domain", known.Domains}, {"project", known.Projects}} {
			for key, item := range other.values {
				if key == c.Key && other.kind == c.Kind {
					continue
				}
				for _, alias := range append([]string{c.Key}, entry.Aliases...) {
					if strings.EqualFold(alias, key) || slices.ContainsFunc(item.Aliases, func(a string) bool { return strings.EqualFold(alias, a) }) {
						return nil, errors.New("registry name or alias is already in use")
					}
				}
			}
		}
		name := path.Join(registryRoot, c.Kind+"s", c.Key+".json")
		old, mode, err := readManagedFile(root, name)
		if err != nil {
			return nil, err
		}
		data, err := encodeRegistry(entry, true)
		if err != nil {
			return nil, err
		}
		if redact(string(data), r.Path) != string(data) {
			return nil, errors.New("registry entry contains sensitive data")
		}
		if sameRegistry(old, data) {
			return nil, nil
		}
		return map[string]update{name: {before: old, after: data, mode: mode}}, nil
	})
}

func rebuildPlan(root *os.Root, pages []Page) (map[string]update, error) {
	changes := map[string]update{}
	wanted := map[string]bool{}
	for _, page := range pages {
		if page.Path == "profile.md" {
			continue
		}
		data, err := readPage(root, page.Path)
		if err != nil {
			return nil, err
		}
		source, err := parsePage(page.Path, string(data))
		if err != nil {
			return nil, err
		}
		entity, _, edges, err := projectRegistry(source)
		if err != nil {
			return nil, err
		}
		if entity != "" {
			wanted[entity] = true
		}
		if len(edges) > 0 {
			wanted[relationPath(source.Path)] = true
		}
		changes[page.Path] = update{before: data, after: data}
	}
	if err := planRegistry(root, changes); err != nil {
		return nil, err
	}
	for _, p := range pages {
		delete(changes, p.Path)
	}
	for _, group := range []struct{ dir, ext string }{{"entities", ".json"}, {"relations", ".jsonl"}} {
		dir := path.Join(registryRoot, group.dir)
		err := fs.WalkDir(root.FS(), dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				if name == dir && errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return errors.New("could not inspect generated registry records")
			}
			if !d.Type().IsRegular() || path.Ext(name) != group.ext || wanted[name] {
				return nil
			}
			raw, mode, err := readManagedFile(root, name)
			if err != nil {
				return err
			}
			changes[name] = update{before: raw, mode: mode}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return changes, nil
}
