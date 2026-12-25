package harness

import (
	"crypto/sha256"
	"encoding/hex"
)

func ShortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:16]
}
