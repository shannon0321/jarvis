package db

import (
	"crypto/md5"
	"crypto/rand"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"modernc.org/sqlite"
)

func init() {
	sqlite.MustRegisterScalarFunction("persona_uuid", 0, func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		raw[6] = raw[6]&0x0f | 0x40
		raw[8] = raw[8]&0x3f | 0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", raw[:4], raw[4:6], raw[6:8], raw[8:10], raw[10:]), nil
	})
	sqlite.MustRegisterDeterministicScalarFunction("persona_membership_ref", 2, membershipRef)
}

// membershipRef preserves the opaque lifecycle key computed by PostgreSQL from a membership's ID and UTC timestamp.
func membershipRef(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	storedAt, ok := args[1].(string)
	if !ok {
		return nil, fmt.Errorf("membership timestamp must be text")
	}
	at, err := time.Parse(time.RFC3339Nano, storedAt)
	if err != nil {
		return nil, err
	}
	var id strings.Builder
	enc := json.NewEncoder(&id)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(args[0]); err != nil {
		return nil, err
	}
	jsonb := fmt.Sprintf(`[%s, "%s"]`, strings.TrimSuffix(id.String(), "\n"), at.UTC().Format("2006-01-02T15:04:05.999999999+00:00"))
	return fmt.Sprintf("%x", md5.Sum([]byte(jsonb))), nil
}
