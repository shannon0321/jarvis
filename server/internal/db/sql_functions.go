package db

import (
	"crypto/md5"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"

	"modernc.org/sqlite"
)

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("persona_json_equal", 2, jsonEqualSQL)
	sqlite.MustRegisterDeterministicScalarFunction("persona_shift", 2, shiftTimestamp)
	sqlite.MustRegisterDeterministicScalarFunction("persona_time", 1, normalizeTimestamp)
	sqlite.MustRegisterDeterministicScalarFunction("persona_epoch", 1, unixTimestamp)
	sqlite.MustRegisterDeterministicScalarFunction("persona_from_unix", 1, fromUnix)
	sqlite.MustRegisterDeterministicScalarFunction("persona_local_day", 2, timestampDay)
	sqlite.MustRegisterDeterministicScalarFunction("persona_md5", 1, textDigest(func(s string) []byte {
		sum := md5.Sum([]byte(s))
		return sum[:]
	}))
	sqlite.MustRegisterDeterministicScalarFunction("persona_sha256", 1, textDigest(func(s string) []byte {
		sum := sha256.Sum256([]byte(s))
		return sum[:]
	}))
}

func textDigest(digest func(string) []byte) func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
	return func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		if args[0] == nil {
			return nil, nil
		}
		return hex.EncodeToString(digest(args[0].(string))), nil
	}
}

func sqlTime(v driver.Value) (time.Time, error) {
	s, ok := v.(string)
	if !ok {
		return time.Time{}, fmt.Errorf("parse timestamp from %T", v)
	}
	return time.Parse(time.RFC3339Nano, s)
}

func normalizeTimestamp(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	if args[0] == nil {
		return nil, nil
	}
	t, err := sqlTime(args[0])
	if err != nil {
		return nil, err
	}
	return t.UTC().Format(clockLayout), nil
}

func shiftTimestamp(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	if args[0] == nil || args[1] == nil {
		return nil, nil
	}
	t, err := sqlTime(args[0])
	if err != nil {
		return nil, err
	}
	var d time.Duration
	switch secs := args[1].(type) {
	case float64:
		d = time.Duration(math.Round(secs * float64(time.Second)))
	case int64:
		d = time.Duration(secs) * time.Second
	default:
		return nil, fmt.Errorf("shift timestamp by %T", secs)
	}
	return t.Add(d).UTC().Format(clockLayout), nil
}

func unixTimestamp(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	if args[0] == nil {
		return nil, nil
	}
	t, err := sqlTime(args[0])
	if err != nil {
		return nil, err
	}
	return t.Unix(), nil
}

func fromUnix(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	if args[0] == nil {
		return nil, nil
	}
	moment := time.Unix(args[0].(int64), 0).UTC()
	if moment.Year() < 1 || moment.Year() > 9999 {
		return nil, fmt.Errorf("UTC timestamp out of range")
	}
	return moment.Format(clockLayout), nil
}

func timestampDay(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	if args[0] == nil {
		return nil, nil
	}
	t, err := sqlTime(args[0])
	if err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(args[1].(string))
	if err != nil {
		return nil, err
	}
	return t.In(zone).Format(time.DateOnly), nil
}

func jsonEqualSQL(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
	if args[0] == nil || args[1] == nil {
		return args[0] == nil && args[1] == nil, nil
	}
	var left, right any
	for i, dest := range []*any{&left, &right} {
		raw, ok := args[i].(string)
		if !ok {
			return nil, fmt.Errorf("compare JSON from %T", args[i])
		}
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(dest); err != nil {
			return nil, err
		}
	}
	return reflect.DeepEqual(left, right), nil
}
