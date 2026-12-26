package supervision

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestReadVerdictOptionalVerifiedAt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, field string
		want        time.Time
		wantError   bool
	}{
		{name: "omitted"},
		{name: "empty", field: `,"verified_at":""`},
		{name: "whitespace", field: `,"verified_at":" \t\n "`},
		{name: "valid", field: `,"verified_at":"2025-02-03T04:05:06Z"`, want: time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)},
		{name: "invalid", field: `,"verified_at":"tomorrow"`, wantError: true},
		{name: "padded timestamp", field: `,"verified_at":" 2025-02-03T04:05:06Z "`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := `{"todo_id":"t","verification":[{"criterion":1,"subject_fingerprint":"sha:1"` + tc.field + `}]}`
			v, err := ReadVerdict(json.RawMessage(args))
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "parsing time") {
					t.Fatalf("error = %v, want time parse error", err)
				}
				return
			}
			if err != nil || len(v.Verification) != 1 || !v.Verification[0].VerifiedAt.Equal(tc.want) {
				t.Fatalf("verification = %+v, error = %v, want one observation at %v", v.Verification, err, tc.want)
			}
		})
	}
}
