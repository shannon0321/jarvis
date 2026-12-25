package transcript

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// inlineMediaRe matches a picture, sound or file written into a text as a base64 data URI.
var inlineMediaRe = lazyre.New(`(?i)data:(image/[a-z0-9.+-]+|application/octet-stream|audio/[a-z0-9.+-]+|video/[a-z0-9.+-]+)(?:;[^,\s]+)*;base64,[a-z0-9+/=\r\n]{16,}`)

// StripInlineMedia is s with each file written into it as a base64 data URI named by its type instead: its bytes say
// nothing to a model that reads s as text.
func StripInlineMedia(s string) string {
	if !strings.Contains(s, "base64,") {
		return s
	}
	return inlineMediaRe.ReplaceAllStringFunc(s, func(uri string) string {
		return "[attachment omitted: " + strings.ToLower(inlineMediaRe.FindStringSubmatch(uri)[1]) + "]"
	})
}
