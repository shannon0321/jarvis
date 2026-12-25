package feishu

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// ValidClientID reports whether s is a UUID the Lark gateway accepts as a clientId (version 1-8, RFC variant, any case).
func ValidClientID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if ch != '-' {
				return false
			}
		case !('0' <= ch && ch <= '9' || 'a' <= ch && ch <= 'f' || 'A' <= ch && ch <= 'F'):
			return false
		}
	}
	return '1' <= s[14] && s[14] <= '8' && strings.ContainsRune("89abAB", rune(s[19]))
}

func MigratedReply(thread, itemID, last, text, clientID string, document bool, changes []connector.StatusChange) (connector.InboxReply, error) {
	if len(changes) > 0 && !document {
		return connector.InboxReply{}, i18n.ErrEnglish("inbox-errors.document_only")
	}
	return connector.InboxReply{Thread: thread, ItemID: itemID, Last: last, Text: text, ClientID: clientID, Changes: changes}, nil
}
