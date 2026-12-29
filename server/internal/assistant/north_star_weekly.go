package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/identity"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

type weeklyNorthStar struct {
	ReadingDay string            `json:"reading_day"`
	TimeZone   string            `json:"time_zone"`
	Weeks      []northStarWeek   `json:"weeks"`
	Rows       []northStarRowOut `json:"rows"`
}

type northStarWeek struct {
	Start string `json:"start"`
	End   string `json:"end"`

	since time.Time
	until time.Time // exclusive: the reading day's midnight
}

type northStarRowOut struct {
	ID       string `json:"id"`
	Cells    []any  `json:"cells,omitempty"`
	Snapshot any    `json:"snapshot,omitempty"`
}

func northStarWeeklyCommand(ctx context.Context, manager *managerstore.Store, hub *db.DB, date, tz string, now time.Time) (weeklyNorthStar, error) {
	store := engine.New(engine.Options{StateDir: filepath.Join(identity.HomeDir(), "knowledge"), Now: func() time.Time { return now }})
	return northStarWeeklyCommandWithKnowledge(ctx, manager, hub, store, date, tz, now)
}

func northStarWeeklyCommandWithKnowledge(ctx context.Context, manager *managerstore.Store, hub *db.DB, store *engine.Engine, date, tz string, now time.Time) (weeklyNorthStar, error) {
	var stored struct {
		Timezone string  `json:"timezone"`
		Notes    *string `json:"notes"`
	}
	if _, err := manager.Setting(ctx, settingsKey, &stored); err != nil {
		return weeklyNorthStar{}, err
	}
	aboutMeBytes := 0
	if stored.Notes != nil {
		aboutMeBytes = len(*stored.Notes)
	}
	loc := zoneOf(stored.Timezone)
	if tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return weeklyNorthStar{}, err
		}
		loc = l
	}
	// Keep calendar arithmetic independent of the local clock. Midnight can be missing.
	y, m, d := now.In(loc).Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	reading := today
	if date != "" {
		d, err := time.Parse(time.DateOnly, date)
		if err != nil {
			return weeklyNorthStar{}, err
		}
		reading = d
	}
	if reading.After(today) {
		return weeklyNorthStar{}, errors.New("date in the future")
	}
	out := weeklyNorthStar{
		ReadingDay: reading.Format(time.DateOnly),
		TimeZone:   loc.String(),
		Weeks:      make([]northStarWeek, 4),
		Rows:       make([]northStarRowOut, 0),
	}
	first := reading.AddDate(0, 0, -28)
	localStart := func(day time.Time) time.Time {
		y, m, d := day.Date()
		return dayStart(time.Date(y, m, d, 12, 0, 0, 0, loc))
	}
	days := make([][]NorthStar, len(out.Weeks))
	for i := range out.Weeks {
		since := first.AddDate(0, 0, i*7)
		until := since.AddDate(0, 0, 7)
		out.Weeks[i] = northStarWeek{
			Start: since.Format(time.DateOnly),
			End:   until.AddDate(0, 0, -1).Format(time.DateOnly),
			since: localStart(since),
			until: localStart(until),
		}
		days[i] = make([]NorthStar, 7)
		for day := range days[i] {
			start := localStart(since.AddDate(0, 0, day))
			end := localStart(since.AddDate(0, 0, day+1)).Add(-time.Nanosecond)
			ns, err := northStarCommandWindow(ctx, manager, hub, start, end, time.Time{}, loc)
			if err != nil {
				return weeklyNorthStar{}, err
			}
			days[i][day] = ns
		}
	}
	finished := make([][]string, len(out.Weeks))
	finishedReady := true
	for i, week := range out.Weeks {
		ids, ready, err := manager.NorthStarWeeklyFinishedTodos(ctx, week.since, week.until)
		if err != nil {
			return weeklyNorthStar{}, err
		}
		if !ready {
			finishedReady = false
			break
		}
		finished[i] = ids
	}
	plans, plansReady, err := manager.NorthStarWeeklyTaskPlans(ctx)
	if err != nil {
		return weeklyNorthStar{}, err
	}
	own, ownErr := readOwnConfig(managerconf.DefaultFile(identity.HomeDir()))
	reviewOn := false
	if own.Agents != nil {
		reviewOn = own.Agents.Review.On()
	}
	reviews, reviewsReady, err := manager.NorthStarWeeklyAutoReviews(ctx)
	if err != nil {
		return weeklyNorthStar{}, err
	}
	agents, agentsReady, err := manager.NorthStarWeeklyTodoAgents(ctx)
	if err != nil {
		return weeklyNorthStar{}, err
	}
	var dispatched []dispatchTask
	if _, err := manager.Setting(ctx, dispatchSettingKey, &dispatched); err != nil {
		return weeklyNorthStar{}, err
	}
	continuations, continuationsReady, err := manager.NorthStarWeeklyContinuations(ctx)
	if err != nil {
		return weeklyNorthStar{}, err
	}
	archiveCutoff := now.Add(-30 * 24 * time.Hour)
	archived, err := manager.NorthStarWeeklyArchiveCount(ctx, archiveCutoff)
	if err != nil {
		return weeklyNorthStar{}, err
	}
	knowledgeReads := make([][]managerstore.KnowledgeRead, len(out.Weeks))
	knowledgeReadsReady := true
	for i, week := range out.Weeks {
		rows, ready, err := manager.NorthStarWeeklyKnowledgeReads(ctx, week.since, week.until)
		if err != nil {
			return weeklyNorthStar{}, err
		}
		if !ready {
			knowledgeReadsReady = false
			break
		}
		knowledgeReads[i] = rows
	}
	out.Rows = []northStarRowOut{
		weeklyInterruptionsPerFinished(ctx, manager, out.Weeks, days, finished, finishedReady, now),
		weeklyWorkspacesOfClosed(finished, plans, finishedReady && plansReady),
		weeklyIndependentReview(out.Weeks, reviews, agents, ownErr == nil && reviewsReady && agentsReady, reviewOn, ownErr != nil),
		weeklyDispatchedTasks(out.Weeks, dispatched),
		weeklyConversationNotFound(days, now),
		weeklyContinuations(out.Weeks, continuations, continuationsReady),
		weeklySessionsThatMayBeGone(agents, archived, agentsReady, archiveCutoff),
		weeklyWorkersAgentDifference(out.Weeks, agents, agentsReady),
		weeklyKnowledge(ctx, store, knowledgeReads, knowledgeReadsReady, plans, plansReady, agents, agentsReady, aboutMeBytes, now),
	}
	return out, nil
}

const weeklyKnowledgeDoctorTimeout = 15 * time.Second

// weeklyKnowledge reports the one-line knowledge KPI summary via doctor stats alongside weekly knowledge_reads and
// L1 catalog hit metrics.
func weeklyKnowledge(ctx context.Context, store *engine.Engine, reads [][]managerstore.KnowledgeRead, readsReady bool,
	rawPlans []managerstore.TaskPlanRow, plansReady bool, agents []managerstore.TodoAgentRow, agentsReady bool, aboutMeBytes int, now time.Time) northStarRowOut {
	row := northStarRowOut{ID: "knowledge", Cells: make([]any, len(reads))}
	var pageIDByPath map[string]string
	if store != nil && store.Mounted() {
		if pages, err := store.CurrentPages(ctx); err == nil {
			pageIDByPath = make(map[string]string, len(pages))
			for p, meta := range pages {
				pageIDByPath[p] = meta.ID
			}
		}
	}
	sessionCatalog := map[string][]string{}
	if plansReady && agentsReady {
		catalogByTodo := map[string][]string{}
		for _, raw := range rawPlans {
			plan := planFromRow(raw)
			for _, task := range plan.Tasks {
				if task.TodoID != "" && len(task.Catalog) > 0 {
					catalogByTodo[task.TodoID] = task.Catalog
				}
			}
		}
		for _, agent := range agents {
			if cat := catalogByTodo[agent.TodoID]; len(cat) > 0 && agent.SessionID != "" {
				sessionCatalog[agent.SessionID] = cat
			}
		}
	}
	latestReads, latestSessions, latestCatSessions, latestCatHits := 0, 0, 0, 0
	for i, weekReads := range reads {
		if !readsReady {
			row.Cells[i] = "unknown"
			continue
		}
		bySession := map[string][]string{}
		for _, r := range weekReads {
			sk := r.MachineID + "\x00" + r.SessionID
			bySession[sk] = append(bySession[sk], r.Page)
		}
		catSessions, catHits := 0, 0
		for sk, opened := range bySession {
			_, sid, _ := strings.Cut(sk, "\x00")
			cat := sessionCatalog[sid]
			if len(cat) == 0 {
				continue
			}
			catSessions++
			for _, p := range opened {
				if slices.Contains(cat, p) || (pageIDByPath != nil && slices.Contains(cat, pageIDByPath[p])) {
					catHits++
					break
				}
			}
		}
		cell := map[string]any{
			"reads":         len(weekReads),
			"sessions_read": len(bySession),
		}
		if catSessions > 0 {
			cell["catalog_sessions"] = catSessions
			cell["catalog_hits"] = catHits
			cell["catalog_hit_rate"] = float64(catHits) / float64(catSessions)
		}
		row.Cells[i] = cell
		if i == len(reads)-1 {
			latestReads, latestSessions, latestCatSessions, latestCatHits = len(weekReads), len(bySession), catSessions, catHits
		}
	}
	if store == nil || !store.Mounted() {
		row.Snapshot = map[string]any{
			"mounted":        false,
			"about_me_bytes": aboutMeBytes,
			"summary":        fmt.Sprintf("unmounted about_me=%dB", aboutMeBytes),
		}
		return row
	}
	doctorCtx, cancel := context.WithTimeout(ctx, weeklyKnowledgeDoctorTimeout)
	defer cancel()
	report, err := store.Doctor(doctorCtx, nil)
	if err != nil {
		row.Snapshot = "unknown"
		return row
	}
	disputed, stale := 0, 0
	for _, w := range report.Warnings {
		switch w.Code {
		case "disputed":
			disputed++
		case "stale":
			stale++
		}
	}
	missingNames := report.Summary["missing_names"]
	activeRules := 0
	if rules, err := store.Rules(doctorCtx); err == nil {
		for _, r := range rules {
			if r.InForce(now) {
				activeRules++
			}
		}
	}
	catSuffix := ""
	if latestCatSessions > 0 {
		catSuffix = fmt.Sprintf(" catalog_hit=%d/%d", latestCatHits, latestCatSessions)
	}
	summary := fmt.Sprintf("docs=%d rules=%d missing_names=%d disputed=%d stale=%d errors=%d about_me=%dB reads_7d=%d sessions_7d=%d%s",
		report.Documents, activeRules, missingNames, disputed, stale, len(report.Errors), aboutMeBytes, latestReads, latestSessions, catSuffix)
	row.Snapshot = map[string]any{
		"mounted":        true,
		"documents":      report.Documents,
		"rules_active":   activeRules,
		"missing_names":  missingNames,
		"disputed":       disputed,
		"stale":          stale,
		"errors":         len(report.Errors),
		"warnings":       len(report.Warnings),
		"about_me_bytes": aboutMeBytes,
		"summary":        summary,
	}
	return row
}

func northStarWeeklyContains(week northStarWeek, at time.Time) bool {
	return !at.Before(week.since) && at.Before(week.until)
}

func weeklyWorkersAgentDifference(weeks []northStarWeek, agents []managerstore.TodoAgentRow, ready bool) northStarRowOut {
	row := northStarRowOut{ID: "workers_agent_difference", Cells: make([]any, len(weeks))}
	type leader struct {
		agent string
		at    time.Time
	}
	leaders := map[string]leader{}
	for _, agent := range agents {
		if agent.Source != "leader" {
			continue
		}
		if current, ok := leaders[agent.TodoID]; !ok || agent.LinkedAt.After(current.at) {
			leaders[agent.TodoID] = leader{agent: agent.Agent, at: agent.LinkedAt}
		}
	}
	for i, week := range weeks {
		if !ready {
			row.Cells[i] = "unknown"
			continue
		}
		counts := map[string]int{"same": 0, "different": 0, "not_recorded": 0}
		workers := 0
		for _, worker := range agents {
			if worker.Source != "worker" || !northStarWeeklyContains(week, worker.LinkedAt) {
				continue
			}
			workers++
			leader, ok := leaders[worker.Via]
			switch {
			case !ok || worker.Agent == "" || leader.agent == "":
				counts["not_recorded"]++
			case worker.Agent == leader.agent:
				counts["same"]++
			default:
				counts["different"]++
			}
		}
		if workers == 0 {
			row.Cells[i] = "not recorded"
		} else {
			row.Cells[i] = map[string]any{"same": counts["same"], "different": counts["different"], "not_recorded": counts["not_recorded"], "n": workers}
		}
	}
	return row
}

func weeklySessionsThatMayBeGone(agents []managerstore.TodoAgentRow, archived int, ready bool, cutoff time.Time) northStarRowOut {
	row := northStarRowOut{ID: "sessions_that_may_be_gone"}
	if !ready {
		row.Snapshot = "unknown"
		return row
	}
	counts := map[string]int{"claude": 0, "agent_empty": 0, "reviewers": 0}
	for _, agent := range agents {
		if !agent.LinkedAt.Before(cutoff) {
			continue
		}
		switch {
		case agent.Source == sourceReview:
			counts["reviewers"]++
		case agent.Agent == "claude":
			counts["claude"]++
		case agent.Agent == "":
			counts["agent_empty"]++
		}
	}
	row.Snapshot = map[string]any{
		"claude": counts["claude"], "agent_empty": counts["agent_empty"], "reviewers": counts["reviewers"],
		"archived": archived, "upper_bound": true,
	}
	return row
}

func weeklyContinuations(weeks []northStarWeek, linked []time.Time, ready bool) northStarRowOut {
	row := northStarRowOut{ID: "continuations", Cells: make([]any, len(weeks))}
	for i, week := range weeks {
		if !ready {
			row.Cells[i] = "unknown"
			continue
		}
		count := 0
		for _, at := range linked {
			if northStarWeeklyContains(week, at) {
				count++
			}
		}
		if count == 0 {
			row.Cells[i] = "not recorded"
		} else {
			row.Cells[i] = count
		}
	}
	return row
}

func weeklyDispatchedTasks(weeks []northStarWeek, tasks []dispatchTask) northStarRowOut {
	row := northStarRowOut{ID: "dispatched_tasks", Cells: make([]any, len(weeks))}
	oldest, latest := time.Time{}, time.Time{}
	for _, task := range tasks {
		if oldest.IsZero() || task.At.Before(oldest) {
			oldest = task.At
		}
		if latest.IsZero() || task.At.After(latest) {
			latest = task.At
		}
	}
	if len(tasks) < dispatchKeepMost {
		oldest = time.Time{}
	}
	for i, week := range weeks {
		switch {
		case !latest.IsZero() && !week.since.After(latest.Add(-dispatchKeep)):
			row.Cells[i] = "unknown"
		case !oldest.IsZero() && oldest.After(week.since):
			row.Cells[i] = "unknown"
		default:
			count := 0
			for _, task := range tasks {
				if northStarWeeklyContains(week, task.At) {
					count++
				}
			}
			row.Cells[i] = count
		}
	}
	return row
}

func weeklyIndependentReview(weeks []northStarWeek, rawReviews []json.RawMessage, agents []managerstore.TodoAgentRow, ready, enabled, configUnknown bool) northStarRowOut {
	row := northStarRowOut{ID: "independent_review", Cells: make([]any, len(weeks))}
	if configUnknown {
		for i := range row.Cells {
			row.Cells[i] = "unknown"
		}
		return row
	}
	if !enabled {
		for i := range row.Cells {
			row.Cells[i] = "not enabled"
		}
		return row
	}
	if !ready {
		for i := range row.Cells {
			row.Cells[i] = "unknown"
		}
		return row
	}
	runs := make([]map[string]bool, len(weeks))
	results := make([]map[string]int, len(weeks))
	starts := map[string]time.Time{}
	for i := range weeks {
		runs[i] = map[string]bool{}
		results[i] = map[string]int{}
	}
	for _, raw := range rawReviews {
		var review historicalAutoReview
		if err := json.Unmarshal(raw, &review); err != nil || review.ID == "" {
			for i := range row.Cells {
				row.Cells[i] = "unknown"
			}
			return row
		}
		if !review.StartedAt.IsZero() {
			starts[review.ID] = review.StartedAt
		}
		for i, week := range weeks {
			if review.EndedAt != nil && northStarWeeklyContains(week, *review.EndedAt) {
				results[i][review.State]++
			}
		}
	}
	for _, agent := range agents {
		if agent.Source != sourceReview || agent.Via == "" {
			continue
		}
		if _, ok := starts[agent.Via]; !ok {
			starts[agent.Via] = agent.LinkedAt
		}
	}
	for id, started := range starts {
		for i, week := range weeks {
			if northStarWeeklyContains(week, started) {
				runs[i][id] = true
			}
		}
	}
	for i := range weeks {
		row.Cells[i] = map[string]any{"by_result": results[i], "runs_started": len(runs[i]), "lower_bound": true}
	}
	return row
}

func weeklyWorkspacesOfClosed(finished [][]string, rawPlans []managerstore.TaskPlanRow, ready bool) northStarRowOut {
	row := northStarRowOut{ID: "workspaces_of_closed_todos", Cells: make([]any, len(finished))}
	bindings := map[string]PlanTask{}
	legacyTargets := map[string]PlanTask{}
	for _, raw := range rawPlans {
		plan := planFromRow(raw)
		for _, task := range plan.Tasks {
			if task.TodoID != "" {
				bindings[task.TodoID] = task
			}
			for _, id := range []string{task.ReuseTodo, task.ReservedTodoID} {
				if id != "" {
					legacyTargets[id] = task
				}
			}
		}
	}
	for i, ids := range finished {
		if !ready {
			row.Cells[i] = "unknown"
			continue
		}
		counts := map[string]int{"created": 0, "reused": 0, "shared": 0, "existing": 0, "none": 0, "not_recorded": 0}
		for _, id := range ids {
			task, ok := bindings[id]
			if !ok {
				task, ok = legacyTargets[id]
			}
			if !ok || task.WorkspaceResolved == nil {
				counts["not_recorded"]++
				continue
			}
			resolved := task.WorkspaceResolved
			switch {
			case resolved.Created:
				counts["created"]++
			case resolved.Reused:
				counts["reused"]++
			case resolved.Shared:
				counts["shared"]++
			case task.Workspace != nil && task.Workspace.Mode == workspaceExisting:
				counts["existing"]++
			case task.Workspace != nil && task.Workspace.Mode == workspaceNone:
				counts["none"]++
			default:
				counts["not_recorded"]++
			}
		}
		row.Cells[i] = map[string]any{
			"created": counts["created"], "reused": counts["reused"], "shared": counts["shared"],
			"existing": counts["existing"], "none": counts["none"], "not_recorded": counts["not_recorded"],
			"n": len(ids), "still_there_and_clean": "not probed",
		}
	}
	return row
}

func weeklyInterruptionsPerFinished(ctx context.Context, manager *managerstore.Store, weeks []northStarWeek, days [][]NorthStar, finished [][]string, ready bool, now time.Time) northStarRowOut {
	row := northStarRowOut{ID: "interruptions_per_finished_todo", Cells: make([]any, len(days))}
	for i, week := range days {
		if !ready || weeklyNorthStarWindowUnknown(week, now) {
			row.Cells[i] = "unknown"
			continue
		}
		total, fromTasks, reopened := 0, 0, 0
		for _, day := range week {
			total += day.Interruptions.Total
			for _, category := range day.Interruptions.Categories {
				fromTasks += category.BySource[nsFromTask]
			}
		}
		events, err := manager.WorkEventsBetween(ctx, weeks[i].since, weeks[i].until.Add(-time.Nanosecond), []string{todoReopenedEvent})
		if err != nil {
			row.Cells[i] = "unknown"
			continue
		}
		seen := map[string]bool{}
		for _, event := range events {
			wasFinished, recorded := event.Detail["was_finished"].(bool)
			if (recorded && !wasFinished) || event.Detail["done_by"] == managerstore.DoneByCancelled {
				continue
			}
			seconds, ok := event.Detail["after"].(float64)
			todo, _ := event.Detail["todo"].(string)
			if !ok || todo == "" || seen[todo] || seconds < 0 || seconds > wrongDoneWithin.Seconds() {
				continue
			}
			seen[todo] = true
			reopened++
		}
		n := len(finished[i])
		var ratio any = "too few"
		if n >= 10 {
			ratio = float64(total) / float64(n)
		}
		var share any = "too few"
		if total > 0 {
			share = float64(fromTasks) / float64(total)
		}
		row.Cells[i] = map[string]any{
			"interruptions":       total,
			"ratio":               ratio,
			"from_tasks":          fromTasks,
			"share_from_tasks":    share,
			"reopened_within_24h": reopened,
			"n":                   n,
		}
	}
	return row
}

func weeklyNorthStarWindowUnknown(week []NorthStar, now time.Time) bool {
	if len(week) == 0 {
		return true
	}
	first := week[0]
	if first.RecordingSince == nil || first.RecordingSince.After(first.Since) {
		return true
	}
	return first.Since.Before(now.Add(-30 * 24 * time.Hour))
}

func weeklyConversationNotFound(days [][]NorthStar, now time.Time) northStarRowOut {
	row := northStarRowOut{ID: "conversation_not_found", Cells: make([]any, len(days))}
	for i, week := range days {
		if weeklyNorthStarWindowUnknown(week, now) {
			row.Cells[i] = "unknown"
			continue
		}
		counts := map[string]int{roleMain: 0, roleDot: 0}
		for _, day := range week {
			for role, failures := range day.Availability.FailuresByRole {
				if role == roleMain || role == roleDot {
					counts[role] += failures["conversation_not_found"]
				}
			}
		}
		row.Cells[i] = map[string]any{
			"main":        counts[roleMain],
			"leaders":     counts[roleDot],
			"lower_bound": true,
		}
	}
	return row
}

type historicalAutoReview struct {
	ID    string `json:"id"` // rv_<hex>: the reviewer's todo_agents via
	State string `json:"state"`
	// Work names the stretch of work it reviews (superviseJudged's: when it began), Round the ledger's round then,
	// Judged the judge's reason (for the supervisor's message once it is done).
	Work   string `json:"work"`
	Round  int    `json:"round"`
	Judged string `json:"judged,omitempty"`
	// MachineID and Cwd are the working agent's computer and directory; SessionID the reviewer there, Worktree its copy.
	MachineID string     `json:"machine_id"`
	Cwd       string     `json:"cwd"`
	SessionID string     `json:"session_id,omitempty"`
	Worktree  string     `json:"worktree,omitempty"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	// What it found: the report as the reviewer wrote it (the count line taken out), how many findings, how many of
	// them blocking (P0, P1); Error why it failed or was cancelled.
	Findings string `json:"findings,omitempty"`
	Count    int    `json:"count"`
	Blocking int    `json:"blocking"`
	Error    string `json:"error,omitempty"`
	// Uncovered: the directories of other working members this review did not read (a to-do on several computers).
	Uncovered []string `json:"uncovered,omitempty"`
}

// Why a run failed or was cancelled, and what the supervisor hears when its rework did not reach the agent: model
// input (the supervisor's message, prompts/assistant/supervise.md), English like it, and not shown to people as is.
