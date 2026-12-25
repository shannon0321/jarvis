package knowledge

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var markdownLink = lazyre.New(`\]\(([^()\s]+\.md)(#[^()]*)?\)`)

func planLinks(root *os.Root, pages []Page, c Change, changes map[string]update) error {
	if c.Operation != "move" && c.Operation != "remove" {
		return nil
	}
	from := c.Paths[0]
	to := ""
	if c.Operation == "move" {
		to = c.Paths[1]
	}
	for _, p := range pages {
		if !strings.HasPrefix(p.Path, "knowledge/") || p.Path == from && to == "" {
			continue
		}
		raw, err := readPage(root, p.Path)
		if err != nil {
			return err
		}
		name, rendered := p.Path, raw
		if p.Path == from {
			name, rendered = to, changes[to].after
		}
		before := string(rendered)
		missing := false
		after := markdownLink.ReplaceAllStringFunc(before, func(link string) string {
			fields := markdownLink.FindStringSubmatch(link)
			target := fields[1]
			if path.IsAbs(target) || strings.Contains(target, ":") {
				return link
			}
			absolute := path.Join(path.Dir(p.Path), target)
			if absolute == from {
				if to == "" {
					missing = true
					return link
				}
				absolute = to
			} else if name == p.Path {
				return link
			}
			relative, err := filepath.Rel(filepath.FromSlash(path.Dir(name)), filepath.FromSlash(absolute))
			if err != nil {
				missing = true
				return link
			}
			return "](" + filepath.ToSlash(relative) + fields[2] + ")"
		})
		if missing {
			return errors.New("knowledge removal would leave a broken document link")
		}
		if before == after {
			continue
		}
		if p.Path == from {
			moved := changes[to]
			moved.after = []byte(after)
			changes[to] = moved
			continue
		}
		info, err := root.Lstat(p.Path)
		if err != nil {
			return errors.New("could not inspect a linked document")
		}
		changes[p.Path] = update{before: raw, after: []byte(after), mode: info.Mode().Perm()}
	}
	return nil
}

func retypeDestination(name, kind string) (string, error) {
	if folder := entityFolder(kind); folder != "" && kind != "index" && kind != "feishu_doc" {
		if kind == "decision" || kind == "qa" {
			return path.Join("knowledge", folder, path.Base(name)), nil
		}
		return path.Join("knowledge", "entities", folder, path.Base(name)), nil
	}
	return "", errors.New("retype requires a valid authored entity type")
}

func rewriteEntityReferences(root *os.Root, pages []Page, c Change, changes map[string]update) error {
	source, target := c.Paths[0], c.Paths[1]
	old, err := parsePage(source, string(changes[source].before))
	if err != nil {
		return err
	}
	resolved, err := parsePage(target, string(changes[target].after))
	if err != nil {
		return err
	}
	previous, next := old.Metadata.EntityID, resolved.Metadata.EntityID
	if previous == "" || next == "" {
		return errors.New("could not resolve the retyped entity")
	}
	pattern := regexp.MustCompile(`(^|[^\p{L}\p{N}_:-])` + regexp.QuoteMeta(previous) + `([^\p{L}\p{N}_-]|$)`)
	for _, page := range pages {
		if page.Path == "profile.md" {
			continue
		}
		name := page.Path
		if name == source {
			name = target
		}
		change, planned := changes[name]
		if !planned {
			raw, mode, err := readManagedFile(root, name)
			if err != nil {
				return err
			}
			change = update{before: raw, after: raw, mode: mode}
		}
		data := pattern.ReplaceAll(change.after, []byte("${1}"+next+"${2}"))
		if bytes.Equal(data, change.after) {
			continue
		}
		change.after = data
		changes[name] = change
	}
	return nil
}
