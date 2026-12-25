package codex

import (
	"crypto/sha256"
	"encoding/hex"
)

func PathTag(home string) string {
	h := sha256.Sum256([]byte(home))
	return hex.EncodeToString(h[:6])
}
