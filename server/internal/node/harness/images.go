package harness

import (
	"encoding/base64"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func WithAttachedImages(text string, paths []string) string {
	return strings.TrimSpace(strings.TrimSpace(text) + "\n\n<attached_images>\n" + strings.Join(paths, "\n") + "\n</attached_images>")
}

func SaveImages(dir string, now time.Time, nextID func() string, images []proto.Image) ([]string, error) {
	if len(images) == 0 {
		return nil, nil
	}
	dir = filepath.Join(dir, "uploads", now.Format("2006-01-02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var paths []string
	for _, img := range images {
		data, err := base64.StdEncoding.DecodeString(img.Data)
		if err != nil {
			return nil, fmt.Errorf("bad image data: %w", err)
		}
		ext := ".jpg"
		switch img.Mime {
		case "image/png":
			ext = ".png"
		case "image/heic":
			ext = ".heic"
		case "image/gif":
			ext = ".gif"
		case "image/webp":
			ext = ".webp"
		}
		p := filepath.Join(dir, nextID()[:8]+ext)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	return paths, nil
}

// ImagePathLine starts the line that repeats a photo's path in an <attached_images> block as text (KeepImagePaths).
// No space after the colon: older Claude Code (2.1.296) cuts a pasted line at every space before "/" and attaches each
// piece that is an image path, so "path: <path>" attached the picture a second time (#4361). Messages sent before
// still have "path: <path>"; the apps read both.
const ImagePathLine = "path:"

// KeepImagePaths gives each path in the <attached_images> block that ends text (the node's own, or one a client wrote
// after uploading the photos itself, as Android's composer does) a second line, "path:<path>". Claude Code's paste
// turns a line that is only a path to a readable image into an `[Image #n]` and drops it. The path: line stays text on
// Claude Code 2.1.316 and later, so the agent keeps the path; older versions drop it without attaching anything (they
// tell the model the picture's source path themselves). The apps take only lines starting with "/" or "~" as photos. A
// block with any other line (prose that ends in the tag, or path: lines already added) is left as it is. With words
// before it, the block makes Claude fold the paste into a `[Pasted text #n]` placeholder (longPaste).
func KeepImagePaths(text string) string {
	const open = "<attached_images>"
	rest, ok := strings.CutSuffix(strings.TrimRight(text, " \t\r\n"), "</attached_images>")
	i := strings.LastIndex(rest, open)
	if !ok || i < 0 || strings.TrimSpace(rest[i+len(open):]) == "" {
		return text
	}
	var b strings.Builder
	b.WriteString(rest[:i+len(open)] + "\n")
	for _, l := range strings.Split(rest[i+len(open):], "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if !filepath.IsAbs(l) && !strings.HasPrefix(l, "~") {
			return text
		}
		b.WriteString(l + "\n" + ImagePathLine + l + "\n")
	}
	return b.String() + "</attached_images>"
}
