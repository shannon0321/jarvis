package imessage

import (
	"context"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// Keep modes: which conversations go to Persona.
const (
	// KeepContacts: one where someone is in this Mac's contacts, or the user has written: what a person would call a
	// conversation, without the codes, banks and parcels that come from numbers nobody saved.
	KeepContacts = "contacts"
	KeepAll      = "all"
)

// ErrTooManyAssociations means a read would exceed its bounded expansion of message-to-chat associations.
var ErrTooManyAssociations = errors.New("too many message-to-chat associations")

func anyNamed(people []Person) bool {
	for _, p := range people {
		if p.Name != "" {
			return true
		}
	}
	return false
}

// wrote says which conversations the user has written in, ever.
func (r *Reader) wrote(ctx context.Context, convs []*conversation) (map[string]bool, error) {
	var chats []int64
	owner := map[int64]string{}
	for _, cv := range convs {
		for _, id := range cv.chats {
			chats = append(chats, id)
			owner[id] = cv.id
		}
	}
	var rows []struct {
		Chat int64 `json:"chat"`
	}
	if err := r.query(ctx, r.chatDB(), `SELECT DISTINCT j.chat_id AS chat FROM chat_message_join j JOIN message m ON m.ROWID = j.message_id
WHERE j.chat_id IN (`+ints(chats)+`) AND m.is_from_me = 1`, &rows); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, row := range rows {
		out[owner[row.Chat]] = true
	}
	return out, nil
}

var (
	codeWords = lazyre.New(`(?i)验证码|校验码|动态码|确认码|动态密码|安全码|激活码|\bcode\b|\botp\b|passcode|\bpin\b`) // i18n-ignore: matches verification code labels in received messages
	codeDigit = lazyre.New(`\b\d{4,8}\b`)
)

// MaskCodes hides the digits of a message that is about a code (verification code 123456 → verification code ••••): what Persona keeps
// and gives to models does not carry one-time codes.
func MaskCodes(s string) string {
	if !codeWords.MatchString(s) {
		return s
	}
	return codeDigit.ReplaceAllString(s, "••••")
}
