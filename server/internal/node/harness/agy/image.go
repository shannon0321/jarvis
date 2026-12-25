package agy

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const agyMaxImageBytes = 1152 << 10

type agyMedia struct {
	Mime string `json:"mime_type"`
	URI  string `json:"uri"`
	Data string `json:"data"`
}

func (media agyMedia) isImage() bool {
	switch media.Mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return media.URI != "" || media.Data != ""
	}
	return false
}

func (media agyMedia) image(brain *os.Root) (*proto.Image, error) {
	var data []byte
	var err error
	if media.URI != "" {
		data, err = agyReadImageFile(brain, media.URI)
	} else if len(media.Data) <= base64.StdEncoding.EncodedLen(agyMaxImageBytes) {
		data, err = base64.StdEncoding.Strict().DecodeString(media.Data)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil || len(data) == 0 || len(data) > agyMaxImageBytes || http.DetectContentType(data) != media.Mime ||
		(media.Mime == "image/webp" && (len(data) < 15 || string(data[8:15]) != "WEBPVP8")) {
		return nil, fmt.Errorf("Antigravity image unavailable")
	}
	return &proto.Image{Mime: media.Mime, Data: base64.StdEncoding.EncodeToString(data)}, nil
}

func (media agyMedia) placeholder(source Ref) *proto.Image {
	return &proto.Image{Mime: media.Mime, Lazy: true, Size: media.size(source)}
}

// size is how many bytes the picture is: its inline data decoded, else its file as it is on disk (a relative name
// is the conversation's brain's). 0 when that cannot be told. A request carrying the picture carries these bytes.
func (media agyMedia) size(source Ref) int {
	if media.Data != "" {
		return base64.StdEncoding.DecodedLen(len(media.Data))
	}
	name := agyImagePath(media.URI)
	if name == "" {
		return 0
	}
	if !filepath.IsAbs(name) {
		if source.Root == "" || !conversationID.MatchString(source.Conversation) {
			return 0
		}
		name = filepath.Join(source.Root, "brain", source.Conversation, name)
	}
	if info, err := os.Lstat(name); err == nil && info.Mode().IsRegular() {
		return int(info.Size())
	}
	return 0
}

func agyImagePath(ref string) string {
	name := ref
	if strings.HasPrefix(strings.ToLower(ref), "file://") {
		parsed, err := url.Parse(ref)
		if err != nil || parsed.User != nil || (parsed.Host != "" && !strings.EqualFold(parsed.Host, "localhost")) ||
			strings.ContainsAny(ref, "?#\\") || strings.Contains(strings.ToLower(parsed.EscapedPath()), "%2f") {
			return ""
		}
		name = parsed.Path
		if runtime.GOOS == "windows" {
			if strings.Contains(strings.ToLower(parsed.EscapedPath()), "%5c") {
				return ""
			}
			name = strings.TrimPrefix(name, "/")
		}
		if !filepath.IsAbs(name) {
			return ""
		}
	}
	name = filepath.FromSlash(name)
	if name == "" || strings.ContainsRune(name, 0) || strings.HasPrefix(filepath.ToSlash(name), "//") || strings.HasPrefix(name, `\\`) ||
		(!filepath.IsAbs(name) && !filepath.IsLocal(name)) {
		return ""
	}
	if runtime.GOOS == "windows" {
		if volume := filepath.VolumeName(name); volume != "" && !filepath.IsLocal(strings.TrimLeft(name[len(volume):], `\`)) {
			return ""
		}
	} else if first, _, _ := strings.Cut(name, "/"); strings.ContainsRune(first, ':') {
		if parsed, err := url.Parse(first); err == nil && parsed.Scheme != "" {
			return ""
		}
	}
	return filepath.Clean(name)
}

// in names a picture that the CLI keeps in the conversation's own folder relative to that folder. The export spells the
// CLI's default data root also when Persona runs it on another one; source is where the conversation really is.
func (media agyMedia) in(source Ref) agyMedia {
	if _, name, ok := strings.Cut(filepath.ToSlash(agyImagePath(media.URI)), "/brain/"+source.Conversation+"/"); ok {
		media.URI = filepath.FromSlash(name)
	}
	return media
}

func agyReadImageFile(brain *os.Root, ref string) ([]byte, error) {
	name := agyImagePath(ref)
	if name == "" {
		return nil, os.ErrInvalid
	}
	lstat, open := os.Lstat, openNoBlock
	if !filepath.IsAbs(name) {
		lstat = brain.Lstat
		open = func(name string) (*os.File, error) { return openRootFile(brain, name) }
	}
	info, err := lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > agyMaxImageBytes {
		return nil, os.ErrInvalid
	}
	file, err := open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Size() > agyMaxImageBytes {
		return nil, os.ErrInvalid
	}
	return io.ReadAll(io.LimitReader(file, agyMaxImageBytes+1))
}

// userUploadPaths projects the native media attached to this exact USER_INPUT.
// The CLI puts its path list after USER_REQUEST, where UserText removes metadata.
func userUploadPaths(raw json.RawMessage, source Ref) []string {
	var media []agyMedia
	if json.Unmarshal(raw, &media) != nil {
		return nil
	}
	var paths []string
	for i, entry := range media {
		if path, _ := entry.userUpload(source, i); path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}

// userUpload resolves CLI copies against the reader's conversation.
// Numbered copies encode their slot. Timestamp-only copies use media order.
func (media agyMedia) userUpload(source Ref, index int) (string, int) {
	path, own := agyImagePath(media.URI), agyImagePath(media.in(source).URI)
	if !media.isImage() || filepath.Dir(own) != ".user_uploaded" {
		return "", -1
	}
	name := filepath.Base(own)
	stem, generated := strings.CutPrefix(strings.TrimSuffix(name, filepath.Ext(name)), "uploaded_media_")
	number, _, numbered := strings.Cut(stem, "_")
	n, err := strconv.Atoi(number)
	if !generated || err != nil || n < 0 {
		return path, -1
	}
	if numbered {
		index = n
	}
	return filepath.Join(source.Root, "brain", source.Conversation, own), index
}
