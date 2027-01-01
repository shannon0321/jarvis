package managerstore

import (
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Interleave 500 revisions per session, one in ten attributed by the link window.
func lifecycleHistory(b *testing.B) (*Store, time.Time) {
	b.Helper()
	d, ctx := open(b), b.Context()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := d.Exec(ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100)
		INSERT INTO todos(id,title) SELECT i,'Example' FROM n`); err != nil {
		b.Fatal(err)
	}
	if _, err := d.Exec(ctx, `INSERT INTO todo_agents(todo_id,machine_id,session_id,linked_at)
		SELECT id,'m',id,$1 FROM todos`, at); err != nil {
		b.Fatal(err)
	}
	if _, err := d.Exec(ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<50000)
		INSERT INTO agent_lifecycle_events(machine_id,session_id,kind,occurred_at,received_at,source,source_ref,confidence,todo_id)
		SELECT 'm',1+(i-1)%100,$2,$1,$1,'hook',i,'confirmed',
			CASE WHEN (i-1)/100%10=0 THEN '' ELSE 1+(i-1)%100 END FROM n`, at, proto.LifecycleTurnStarted); err != nil {
		b.Fatal(err)
	}
	return d, at
}

func BenchmarkLifecycleTodoBurst(b *testing.B) {
	d, at := lifecycleHistory(b)
	ctx := b.Context()
	var elapsed []time.Duration
	before := d.ReaderStats()
	for b.Loop() {
		var times [100]time.Duration
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range times {
			wg.Go(func() {
				id := strconv.Itoa(i + 1)
				<-start
				t := time.Now()
				page, err := d.LifecyclePage(ctx, "", "", id, 0, true, 50, at)
				times[i] = time.Since(t)
				if err != nil || len(page.Events) != 50 || page.Next != int64(4901+i) {
					b.Errorf("todo %s: rows=%d next=%d err=%v", id, len(page.Events), page.Next, err)
				}
			})
		}
		close(start)
		wg.Wait()
		elapsed = append(elapsed, times[:]...)
	}
	slices.Sort(elapsed)
	b.ReportMetric(float64(elapsed[len(elapsed)*95/100-1])/float64(time.Millisecond), "ms/p95")
	wait := d.ReaderStats().WaitDuration - before.WaitDuration
	b.ReportMetric(float64(wait)/float64(len(elapsed))/float64(time.Millisecond), "ms/read-wait")
}
