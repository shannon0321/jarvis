package managerstore

import (
	"context"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- machine monitoring ----

func (d *Store) PutMachineSystem(ctx context.Context, machine string, s proto.System) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = d.Exec(ctx, `INSERT INTO machine_systems (machine_id, system, updated_at) VALUES ($1, $2, persona_now())
		ON CONFLICT (machine_id) DO UPDATE SET system = $2, updated_at = persona_now()`, machine, string(b))
	return err
}

func (d *Store) MachineSystems(ctx context.Context) (map[string]proto.System, error) {
	rows, err := d.Query(ctx, `SELECT machine_id, system FROM machine_systems`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]proto.System{}
	for rows.Next() {
		var id string
		var b []byte
		if err := rows.Scan(&id, &b); err != nil {
			return nil, err
		}
		var s proto.System
		if json.Unmarshal(b, &s) == nil {
			out[id] = s
		}
	}
	return out, rows.Err()
}

// RawMetricStep is the step of a row straight from a node; RolledMetricStep of one minute rolled up.
const (
	RawMetricStep    = 10
	RolledMetricStep = 60
)

const insertMetricSQL = `INSERT INTO machine_metrics (machine_id, ts, step, cpu, load, mem_used, mem_total,
		swap_used, swap_total, net_rx, net_tx, disk_used, disk_total, battery_percent, temp_c)
	VALUES ($1, persona_from_unix($2), $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
	ON CONFLICT (machine_id, ts, step) DO UPDATE SET cpu = $4, load = $5, mem_used = $6, mem_total = $7,
		swap_used = $8, swap_total = $9, net_rx = $10, net_tx = $11, disk_used = $12, disk_total = $13,
		battery_percent = $14, temp_c = $15`

func insertMetricArgs(machine string, s proto.MetricSample) []any {
	return []any{machine, s.T, RawMetricStep, s.CPU, s.Load, s.MemUsed, s.MemTotal, s.SwapUsed, s.SwapTotal, s.NetRx, s.NetTx,
		s.DiskUsed, s.DiskTotal, s.BatteryPercent, s.TempC}
}

// InsertMetric stores a node's sample as a raw row (a repeat of the same second replaces it).
func (d *Store) InsertMetric(ctx context.Context, machine string, s proto.MetricSample) error {
	_, err := d.Exec(ctx, insertMetricSQL, insertMetricArgs(machine, s)...)
	return err
}

// MachineSample is one machine's sample, for InsertMetrics.
type MachineSample struct {
	Machine string
	Sample  proto.MetricSample
}

// InsertMetrics stores samples of several machines (the nodes sample on the same tick) as InsertMetric does, in one
// transaction: one commit, so one WAL flush, instead of one a machine. One machine's bad sample does not cost the
// others theirs: rejected[i] is the error samples[i] got (writeAll).
func (d *Store) InsertMetrics(ctx context.Context, samples []MachineSample) (rejected []error, err error) {
	return d.WriteAll(ctx, len(samples), func(b *db.Batch, i int) {
		b.Queue(insertMetricSQL, insertMetricArgs(samples[i].Machine, samples[i].Sample)...)
	})
}

// rollupMetricsSQL moves the raw rows before $1 (Unix seconds) into one row a machine and minute of step $2. The raw
// rows are found through the partial index machine_metrics_raw (migration 0415) instead of a scan of the whole table.
// The raw step is written out (RawMetricStep, 10) rather than passed: a cached statement may get a generic plan, and
// the planner can only match a partial index's WHERE against a constant.
const rollupMetricsSQL = `INSERT INTO machine_metrics (machine_id, ts, step, cpu, load, mem_used, mem_total, swap_used, swap_total,
		net_rx, net_tx, disk_used, disk_total, battery_percent, temp_c)
	SELECT machine_id, persona_from_unix((persona_epoch(ts) / 60) * 60), $2, avg(cpu), avg(load), CAST(round(avg(mem_used)) AS INTEGER),
		max(mem_total), CAST(round(avg(swap_used)) AS INTEGER), max(swap_total), avg(net_rx), avg(net_tx), CAST(round(avg(disk_used)) AS INTEGER),
		max(disk_total), avg(battery_percent), avg(temp_c)
	FROM machine_metrics WHERE step = 10 AND ts < persona_from_unix($1) GROUP BY 1, 2
	ON CONFLICT (machine_id, ts, step) DO NOTHING`

// RollupMetrics turns raw rows older than before (rounded down to a minute) into one row per machine and minute:
// averages, except the totals (largest). Moving and averaging is one statement, so a minute is rolled up once.
func (d *Store) RollupMetrics(ctx context.Context, before time.Time) (int64, error) {
	cutoff := before.Truncate(time.Minute).Unix()
	var count int64
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		tag, err := tx.Exec(ctx, rollupMetricsSQL, cutoff, RolledMetricStep)
		if err != nil {
			return err
		}
		count = tag.RowsAffected()
		_, err = tx.Exec(ctx, `DELETE FROM machine_metrics WHERE step=10 AND ts < persona_from_unix($1)`, cutoff)
		return err
	})
	return count, err
}

// PruneMetrics deletes every row older than before.
func (d *Store) PruneMetrics(ctx context.Context, before time.Time) (int64, error) {
	tag, err := d.Exec(ctx, `DELETE FROM machine_metrics WHERE ts < persona_from_unix($1)`, before.Unix())
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// The statements of MetricSeries: all machines, or the listed ones. The single statement they replace matched nil
// machines with an OR ("$4 IS NULL OR machine_id = ANY($4)"). Once Postgres switched that cached statement to a
// generic plan (after five runs) it could not fold the test away, so it read every machine's rows in the range and
// filtered them. TestMetricSeriesIndexed checks the plans.
const (
	metricSeriesSelect = `SELECT machine_id,
			(persona_epoch(ts) / $3) * $3,
			sum(CAST(cpu AS REAL) * step) / nullif(sum(step) FILTER (WHERE cpu IS NOT NULL), 0),
			sum(CAST(load AS REAL) * step) / nullif(sum(step) FILTER (WHERE load IS NOT NULL), 0),
			sum(CAST(mem_used AS REAL) * step) / sum(step),
			sum(CAST(swap_used AS REAL) * step) / sum(step),
			sum(CAST(net_rx AS REAL) * step) / nullif(sum(step) FILTER (WHERE net_rx IS NOT NULL), 0),
			sum(CAST(net_tx AS REAL) * step) / nullif(sum(step) FILTER (WHERE net_tx IS NOT NULL), 0),
			sum(CAST(disk_used AS REAL) * step) / sum(step),
			sum(CAST(battery_percent AS REAL) * step) / nullif(sum(step) FILTER (WHERE battery_percent IS NOT NULL), 0),
			sum(CAST(temp_c AS REAL) * step) / nullif(sum(step) FILTER (WHERE temp_c IS NOT NULL), 0)
		FROM machine_metrics
		WHERE ts >= persona_from_unix($1) AND ts < persona_from_unix($2)`
	metricSeriesSQL = metricSeriesSelect + `
		GROUP BY 1, 2 ORDER BY 1, 2`
	metricSeriesMachinesSQL = metricSeriesSelect + ` AND machine_id  IN (SELECT value FROM json_each($4))
		GROUP BY 1, 2 ORDER BY 1, 2`
)

// MetricSeries averages each machine's rows from from (inclusive) to to over steps of step seconds (aligned to the
// Unix epoch), weighting raw and rolled-up rows by the time they cover. Only steps with data are returned, in
// order; machines nil means all. Each case has its own statement, so a cached generic plan keeps the machine filter
// on machine_metrics_pkey.
func (d *Store) MetricSeries(ctx context.Context, machines []string, from, to time.Time, step int) (map[string][]proto.MetricPoint, error) {
	q, args := metricSeriesMachinesSQL, []any{from.Unix(), to.Unix(), step, machines}
	if machines == nil {
		q, args = metricSeriesSQL, args[:3]
	}
	rows, err := d.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]proto.MetricPoint{}
	for rows.Next() {
		var id string
		var p proto.MetricPoint
		if err := rows.Scan(&id, &p.T, &p.CPU, &p.Load, &p.Mem, &p.Swap, &p.Rx, &p.Tx, &p.Disk, &p.BatteryPercent, &p.TempC); err != nil {
			return nil, err
		}
		out[id] = append(out[id], p)
	}
	return out, rows.Err()
}
