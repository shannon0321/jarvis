package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/dbpath"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

// NorthStarCommand is `personad assistant north-star [--date YYYY-MM-DD] [--split RFC3339] [--tz Area/City] [--brief lang] [--weekly]`: the
// north-star readout (north_star.go) against the built-in manager's database, read-only, without a running manager and
// without migrating anything: a baseline from a build that never recorded it. Both databases are opened with read-only
// transactions. Alongside the manager metrics, it counts the app messages the hub's client_ops
// kept from before recording began.
func NorthStarCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("assistant north-star", flag.ContinueOnError)
	flags.SetOutput(stderr)
	date := flags.String("date", "", "the day, YYYY-MM-DD in the time zone (default: today, up to now)")
	split := flags.String("split", "", "an RFC 3339 time: availability before and from it (a deployment)")
	tz := flags.String("tz", "", "the time zone (default: the assistant's setting, else this machine's)")
	brief := flags.String("brief", "", "print the briefing's opening lines in this language (en, zh-Hans, ja) instead of JSON: today until now against yesterday until the same time")
	weekly := flags.Bool("weekly", false, "print four seven-calendar-day weeks ending before the reading day")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("assistant north-star takes no arguments")
	}
	home := identity.HomeDir()
	cfg, err := managerconf.ReadHubConfig(home)
	if err != nil {
		return err
	}
	mine, err := cfg.ManagerDatabasePath(home)
	if err != nil {
		return err
	}
	manager, err := managerstore.AttachReadOnly(ctx, mine)
	if err != nil {
		return err
	}
	defer manager.Close()
	hubPath := dbpath.Path(home, cfg.DatabaseDir, dbpath.Hub)
	hub, err := db.AttachReadOnly(ctx, hubPath, db.HubSet)
	if err != nil {
		return err
	}
	defer hub.Close()
	now := time.Now()
	if *weekly {
		if *split != "" || *brief != "" {
			return errors.New("--weekly cannot be combined with --split or --brief")
		}
		out, err := northStarWeeklyCommand(ctx, manager, hub, *date, *tz, now)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}
	ns, err := northStarCommand(ctx, manager, hub, *date, *split, *tz, now)
	if err != nil {
		return err
	}
	if *brief != "" {
		b := briefNorthStar{Today: ns, todayOK: true}
		loc, _ := time.LoadLocation(ns.TimeZone) // the readout's own zone: it loaded
		prev, prevUntil := yesterdayUntilNow(ns.Until, loc)
		if b.Yesterday, err = northStarCommand(ctx, manager, hub, prev.Format(time.DateOnly), "", ns.TimeZone, prevUntil); err == nil {
			b.yesterdayOK = true
		}
		for _, line := range b.lines(i18n.Lang(*brief)) {
			fmt.Fprintln(stdout, line)
		}
		return nil
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(ns)
}

func northStarCommand(ctx context.Context, manager *managerstore.Store, hub *db.DB, date, split, tz string, now time.Time) (NorthStar, error) {
	var stored struct {
		Timezone string `json:"timezone"`
	}
	if _, err := manager.Setting(ctx, settingsKey, &stored); err != nil {
		return NorthStar{}, err
	}
	loc := zoneOf(stored.Timezone)
	if tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return NorthStar{}, err
		}
		loc = l
	}
	since, until, at, err := northStarWindow(date, split, now, loc)
	if err != nil {
		return NorthStar{}, err
	}
	return northStarCommandWindow(ctx, manager, hub, since, until, at, loc)
}

func northStarCommandWindow(ctx context.Context, manager *managerstore.Store, hub *db.DB, since, until, at time.Time, loc *time.Location) (NorthStar, error) {
	roles, err := rolesNow(ctx, manager)
	if err != nil {
		return NorthStar{}, err
	}
	sent, err := readHubClientMessages(ctx, hub, since, until)
	if err != nil {
		return NorthStar{}, err
	}
	var extra []nsAttempt
	for _, m := range sent {
		role := roles.of(m.SessionID)
		if role == "" || m.State == "pending" {
			continue
		}
		a := nsAttempt{At: m.At, SessionID: m.SessionID, Role: role, Op: "resume", Origin: originAppOps, Outcome: outcomeUnknown}
		switch m.State {
		case "done":
			a.Outcome = outcomeOK
		case "failed":
			a.Outcome, a.Reason = outcomeFailed, sendReason(m.Code, m.Detail)
		case "unknown":
			if m.Code != "" { // the answer was an error the phone never collected: it failed
				a.Outcome, a.Reason = outcomeFailed, sendReason(m.Code, m.Detail)
			}
		}
		extra = append(extra, a)
	}
	return readNorthStar(ctx, manager, northStarQuery{Since: since, Until: until, Split: at, Loc: loc, Extra: extra})
}

type hubClientMessage struct {
	MachineID, SessionID string
	State                string
	Code, Detail         string
	At                   time.Time
}

func readHubClientMessages(ctx context.Context, hub *db.DB, since, until time.Time) ([]hubClientMessage, error) {
	rows, err := hub.Query(ctx, `SELECT target->>'path', state, result, created_at FROM client_ops
		WHERE kind = 'message' AND created_at >= $1 AND created_at <= $2 ORDER BY created_at`, since, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []hubClientMessage{}
	for rows.Next() {
		var path string
		var result []byte
		var m hubClientMessage
		if err := rows.Scan(&path, &m.State, &result, &m.At); err != nil {
			return nil, err
		}
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) != 6 || parts[3] == "" || parts[4] == "" || parts[5] != "messages" {
			continue
		}
		m.MachineID, m.SessionID = parts[3], parts[4]
		var r struct {
			Body []byte `json:"body"`
		}
		if json.Unmarshal(result, &r) == nil && len(r.Body) > 0 {
			var e struct {
				Code   string `json:"code"`
				Detail string `json:"detail"`
				Error  string `json:"error"`
			}
			if json.Unmarshal(r.Body, &e) == nil {
				m.Code, m.Detail = e.Code, e.Detail
				if m.Detail == "" {
					m.Detail = e.Error
				}
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
