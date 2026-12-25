package identity

import (
	"crypto/rand"
	"fmt"
)

// NewUUID returns a random version 4 UUID in lower-case, hyphenated form.
func NewUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// IsUUID reports whether id is a hyphenated UUID.
func IsUUID(id string) bool {
	const idLen = 36
	if len(id) != idLen {
		return false
	}
	for i := range idLen {
		c := id[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}
	return true
}
