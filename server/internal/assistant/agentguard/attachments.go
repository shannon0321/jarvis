package agentguard

import (
	"html"
	"path"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// AttachmentsMost is how many files one task or message carries.
const AttachmentsMost = 8

// AppUploadName matches a file uploaded by the app (node/upload.go): <stem>-YYYYMMDD-HHMMSS[-xxxx][.ext].
var AppUploadName = lazyre.New(`-\d{8}-\d{6}(-[0-9a-f]{4})?(\.[A-Za-z0-9]+)*$`)

// fileTag matches the tag the web app writes for a file sent with a message (web/src/lib/composer-files.ts fileXML; the
// old name is in messages from before it).
var fileTag = lazyre.New(`<(?:persona|jarvis)-file\s[^<>]*?\bpath="([^"<>]+)"[^<>]*>`)

// MentionedPaths are the paths a message names: those of its file tags, whole with the spaces and brackets a name may
// have, then those in its words (textPath).
func MentionedPaths(text string) []string {
	var out []string
	for _, m := range fileTag.FindAllStringSubmatch(text, -1) {
		out = append(out, html.UnescapeString(m[1]))
	}
	for _, m := range textPath.FindAllStringSubmatch(fileTag.ReplaceAllString(text, " "), -1) {
		out = append(out, strings.TrimRight(m[1], ".:"))
	}
	return out
}

// textPath matches an absolute or home-relative path in a prompt or message.
var textPath = lazyre.New(`(?:^|[\s"'“‘(（：:，,、])(~?/[^\s"'“”‘’()（）<>，。；、,;]+)`) // i18n-ignore: match literal path delimiters in user messages, including Chinese punctuation.

// ResolveAttachmentPath expands a leading ~/ against home and cleans the POSIX path.
func ResolveAttachmentPath(p, home string) string {
	if strings.HasPrefix(p, "~/") && home != "" {
		p = proto.ExpandHome(p, home)
	}
	return path.Clean(p)
}

var agyConversationID = lazyre.New(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// SavedAttachment reports whether clean (a cleaned absolute path) lives in a directory where Persona, Claude Code, or
// Antigravity keeps files the user uploaded in conversation self.
func SavedAttachment(uploads, home, homeReal, self, clean string) bool {
	if uploads != "" && strings.HasPrefix(clean, uploads) {
		return true
	}
	if self == "" {
		return false
	}
	if strings.Contains(clean, "/"+self+"/images/") {
		return true
	}
	return agyUserUploaded(home, homeReal, self, clean)
}

func agyUserUploaded(home, homeReal, self, clean string) bool {
	var raw, configSub string
	switch {
	case strings.HasPrefix(self, "agy-"):
		raw, configSub = strings.TrimPrefix(self, "agy-"), ".gemini/antigravity-cli"
	case strings.HasPrefix(self, "desktop-agy-"):
		raw, configSub = strings.TrimPrefix(self, "desktop-agy-"), ".gemini/antigravity"
	default:
		return false
	}
	if !agyConversationID.MatchString(raw) {
		return false
	}
	for _, base := range []string{home, homeReal} {
		if base == "" {
			continue
		}
		prefix := path.Join(base, configSub, "brain", raw, ".user_uploaded") + "/"
		if strings.HasPrefix(clean, prefix) && len(clean) > len(prefix) {
			return true
		}
	}
	return false
}

// IsPicturePath reports whether p has a picture extension (as the node saves them).
func IsPicturePath(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic":
		return true
	}
	return false
}
