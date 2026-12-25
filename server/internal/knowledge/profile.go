package knowledge

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var profileKey = lazyre.New(`^[a-z][a-z0-9_]*$`)

type Profile struct {
	Frontmatter map[string]any `json:"frontmatter"`
	Exists      bool           `json:"profile_exists"`
	Mounted     bool           `json:"mounted"`
}

func profilePublishMode(root *os.Root) (string, error) {
	data, _, err := readManagedFile(root, "profile.md")
	if err != nil {
		return "", err
	}
	raw, _, _, err := splitFrontmatter(string(data))
	if err != nil {
		return "", err
	}
	meta, err := pageMetadata(raw)
	if err != nil {
		return "", err
	}
	mode := meta["knowledge_publish"]
	if mode == nil || mode == "" {
		return "push", nil
	}
	if mode == "push" || mode == "local" {
		return mode.(string), nil
	}
	return "", errors.New("profile knowledge_publish must be push or local")
}

func (e *Engine) Frontmatter(ctx context.Context, name string) (map[string]any, error) {
	meta := map[string]any{}
	err := e.view(ctx, func(r repo) error {
		raw, err := r.page(ctx, name)
		if err != nil {
			return err
		}
		header, _, _, err := splitFrontmatter(redact(string(raw), r.Path))
		if err != nil {
			return err
		}
		meta, err = pageMetadata(header)
		return err
	})
	return meta, err
}

func (e *Engine) Profile(ctx context.Context) (Profile, error) {
	out := Profile{Frontmatter: map[string]any{}}
	if _, err := os.Stat(e.state); errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	err := e.view(ctx, func(r repo) error {
		out.Mounted = true
		raw, err := r.committed(ctx, "profile.md", func() ([]byte, error) {
			root, err := os.OpenRoot(r.Path)
			if err != nil {
				return nil, errors.New("could not open knowledge checkout")
			}
			defer root.Close()
			raw, _, err := readManagedFile(root, "profile.md")
			return raw, err
		})
		if err != nil || raw == nil {
			return err
		}
		out.Exists = true
		header, _, _, err := splitFrontmatter(redact(string(raw), r.Path))
		if err != nil {
			return err
		}
		out.Frontmatter, err = pageMetadata(header)
		return err
	})
	return out, err
}

func (e *Engine) EditProfile(ctx context.Context, key, value string) (bool, error) {
	if key != "" && !profileKey.MatchString(key) {
		return false, errors.New("invalid profile field")
	}
	if key == "knowledge_publish" && !slices.Contains([]string{"local", "push"}, value) {
		return false, errors.New("profile knowledge_publish must be push or local")
	}
	updated := false
	err := e.local(ctx, e.open, func(_ context.Context, r repo) error {
		root, err := os.OpenRoot(r.Path)
		if err != nil {
			return errors.New("could not open knowledge checkout")
		}
		defer root.Close()
		raw, mode, err := readManagedFile(root, "profile.md")
		if err != nil {
			return err
		}
		if raw == nil {
			return errors.New("profile has not been initialized")
		}
		if redact(value, r.Path) != value {
			return errors.New("profile input contains sensitive values")
		}
		var data []byte
		if key == "" {
			if clean := strings.TrimSpace(value); clean != "" {
				data = []byte(strings.TrimRight(string(raw), "\r\n") + "\n\n" + clean + "\n")
			}
		} else {
			header, body, _, err := splitFrontmatter(string(raw))
			if err != nil {
				return err
			}
			meta, err := pageMetadata(header)
			if err != nil {
				return err
			}
			if text, ok := meta[key].(string); ok && text == value {
				return nil
			}
			meta[key] = value
			if header, err = updateHeader(header, meta); err != nil {
				return err
			}
			data = assemblePage(header, body)
		}
		if data == nil || bytes.Equal(data, raw) {
			return nil
		}
		if err := applyFile(root, "profile.md", data, mode); err != nil {
			return errors.New("could not save the profile")
		}
		updated = true
		return nil
	})
	return updated, err
}
