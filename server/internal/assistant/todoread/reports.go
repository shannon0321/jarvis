package todoread

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	// MaxReports is how many of a to-do's reports a todo_get with include_reports=true shows, newest first.
	MaxReports = 5
	// ReportRunes is how much of one report's text, and of each of its evidence lines, that read shows.
	ReportRunes = 4000
)

// Report is one report_to_supervisor about a to-do as its feed keeps it: whole, where a supervision message that
// carries it into a conversation clips it.
type Report struct {
	At       time.Time `json:"-"`
	Kind     string    `json:"kind"`
	Text     string    `json:"text"`
	Evidence []string  `json:"evidence"`
	Later    bool      `json:"later"`
}

// ReadReports are the report feed items rows (newest first) as a read shows them. Never nil: a read that asked for
// them says when there are none.
func ReadReports(rows []managerstore.FeedRow) []Report {
	out := make([]Report, 0, len(rows))
	for _, row := range rows {
		var r Report
		if json.Unmarshal(row.Body, &r) == nil {
			r.At = row.At
			out = append(out, r)
		}
	}
	return out
}

// WriteReports writes reports (nil: not asked for), each with its kind and time, its text and evidence lines up to
// ReportRunes each.
func WriteReports(b *strings.Builder, reports []Report, loc *time.Location, layout string) {
	if reports == nil {
		return
	}
	if len(reports) == 0 {
		b.WriteString("reports: none kept\n")
		return
	}
	fmt.Fprintf(b, "reports (newest first, at most %d, each up to %d characters):\n", MaxReports, ReportRunes)
	for _, r := range reports {
		fmt.Fprintf(b, "- %s at %s", cmp.Or(r.Kind, "report"), r.At.In(loc).Format(layout))
		if r.Later {
			b.WriteString(" (deferred)")
		}
		b.WriteString(":\n" + indented(r.Text))
		for _, e := range r.Evidence {
			b.WriteString("  evidence:\n" + indented(e))
		}
	}
}

// indented is text cut to ReportRunes, each of its lines indented under its report.
func indented(text string) string {
	text = textfmt.Clip(strings.TrimSpace(text), ReportRunes)
	return "    " + strings.ReplaceAll(text, "\n", "\n    ") + "\n"
}

type ReportStore interface {
	FeedBefore(context.Context, string, string, time.Time, string, int) ([]managerstore.FeedRow, error)
}
type position struct {
	At        time.Time
	ID        string
	Signature string
}

// ReportsPage uses the feed's (time, id) order. Arrivals cannot shift a continuation.
func ReportsPage(ctx context.Context, store any, first func(int) ([]managerstore.FeedRow, error), ref, kind, cursor string, scope readview.Scope) ([]Report, string, error) {
	var rows []managerstore.FeedRow
	var err error
	if cursor == "" {
		rows, err = first(MaxReports + 1)
	} else {
		var pos position
		data, e := base64.RawURLEncoding.DecodeString(cursor)
		if e != nil || json.Unmarshal(data, &pos) != nil || pos.Signature == "" || pos.Signature != scope.Sign("reports", pos.At, pos.ID) {
			return nil, "", fmt.Errorf("invalid report_cursor; refresh without cursor")
		}
		if st, ok := store.(ReportStore); ok {
			rows, err = st.FeedBefore(ctx, ref, kind, pos.At, pos.ID, MaxReports+1)
		} else {
			rows, err = first(4096)
			for len(rows) > 0 && (rows[0].At.After(pos.At) || rows[0].At.Equal(pos.At) && rows[0].ID >= pos.ID) {
				rows = rows[1:]
			}
			if len(rows) == 0 && err == nil {
				return nil, "", fmt.Errorf("report cursor unavailable; refresh without cursor")
			}
		}
	}
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(rows) > MaxReports {
		r := rows[MaxReports-1]
		body, _ := json.Marshal(position{r.At, r.ID, scope.Sign("reports", r.At, r.ID)})
		next = base64.RawURLEncoding.EncodeToString(body)
		rows = rows[:MaxReports]
	}
	out := ReadReports(rows)
	if len(out) != len(rows) {
		return nil, "", fmt.Errorf("incomplete report page")
	}
	return out, next, nil
}
