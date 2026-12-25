package assistant

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/nativearchive"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Node methods (node archive.go).
const (
	deviceSessionArchive   = "session.archive"   // {session_id} → {native: done|unsupported, already?, via?, reason?}
	deviceSessionUnarchive = "session.unarchive" // the same
)

const (
	nativeArchiveDone        = nativearchive.Done
	nativeArchivePending     = nativearchive.Pending
	nativeArchiveUnsupported = nativearchive.Unsupported
)

var (
	// nativeArchiveCallTimeout bounds one node call (the node's own bound on a Codex command is 30 s).
	nativeArchiveCallTimeout = 40 * time.Second
	// nativeArchiveAwait is how long an archive request waits for the tool before it answers "pending".
	nativeArchiveAwait = 8 * time.Second
	// nativeArchiveRetry is the first wait before a pending one is tried again; it doubles up to nativeArchiveRetryMost.
	nativeArchiveRetry     = time.Minute
	nativeArchiveRetryMost = 30 * time.Minute
)

type agentNativeArchive = nativearchive.Record

type agentNativeBook struct {
	queue     nativearchive.Queue
	inventory map[string]nativearchive.Inventory
	mu        sync.Mutex
	saveMu    sync.Mutex                    // serializes durable wishes and their results
	records   map[string]agentNativeArchive // only queued or running wishes
	running   map[string]chan struct{}      // session key → closed when its worker ends
	wishes    uint64
}

func newNativeArchiveWish(machine, session string, archived bool) agentNativeArchive {
	return agentNativeArchive{MachineID: machine, SessionID: session, Archived: archived, State: nativeArchivePending}
}

// nativeArchiveWanted records and enqueues a new wish for an existing archive.
func (svc *Service) nativeArchiveWanted(s proto.Session, archived bool) {
	b := &svc.agentNative
	b.saveMu.Lock()
	defer b.saveMu.Unlock()
	svc.saveNativeArchiveWish(newNativeArchiveWish(s.MachineID, s.SessionID, archived))
}

// The native write lock is held through persistence and publication of a new wish.
func (svc *Service) saveNativeArchiveWish(rec agentNativeArchive) {
	store := svc.archiveStore()
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentArchiveTimeout)
	defer cancel()
	if err := store.PutNativeSessionArchive(ctx, nativeArchiveRow(rec)); err != nil {
		svc.logf("save native archive: %v", err)
		return
	}
	svc.enqueueNativeArchiveWish(rec)
}

func (svc *Service) enqueueNativeArchiveWish(rec agentNativeArchive) {
	b := &svc.agentNative
	b.mu.Lock()
	defer b.mu.Unlock()
	b.wishes++
	rec.Wish = b.wishes
	svc.nativeArchiveKick(runtimeListID(rec.MachineID, rec.SessionID), rec)
}

// nativeArchiveAwaited waits a little for the tool (at most nativeArchiveAwait, within ctx) for the archive request's
// answer; nil when nothing was asked.
func (svc *Service) nativeArchiveAwaited(ctx context.Context, machine, session string) *proto.NativeArchive {
	key := runtimeListID(machine, session)
	b := &svc.agentNative
	b.mu.Lock()
	done := b.running[key]
	b.mu.Unlock()
	if done != nil {
		t := time.NewTimer(nativeArchiveAwait)
		select {
		case <-done:
		case <-t.C:
		case <-ctx.Done():
		}
		t.Stop()
	}
	return svc.nativeArchiveView(machine, session)
}

// nativeArchiveView is what the archived list shows of the tool's archive; nil when it was never asked.
func (svc *Service) nativeArchiveView(machine, session string) *proto.NativeArchive {
	key := runtimeListID(machine, session)
	b := &svc.agentNative
	b.mu.Lock()
	rec, ok := b.records[key]
	b.mu.Unlock()
	if ok {
		return rec.View()
	}
	store := svc.archiveStore()
	if store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentArchiveTimeout)
	defer cancel()
	row, ok, err := store.NativeSessionArchive(ctx, machine, session)
	if err != nil {
		svc.logf("read native archive: %v", err)
	}
	if !ok {
		return nil
	}
	return nativeArchiveRecord(row).View()
}

func (svc *Service) nativeArchiveViews(ctx context.Context, machine string, sessions []string) map[string]*proto.NativeArchive {
	if len(sessions) == 0 {
		return nil
	}
	views := make(map[string]*proto.NativeArchive, len(sessions))
	if store := svc.archiveStore(); store != nil {
		rows, err := store.NativeSessionArchives(ctx, machine, sessions)
		if err != nil {
			svc.logf("read native archives: %v", err)
		}
		for _, row := range rows {
			views[row.SessionID] = nativeArchiveRecord(row).View()
		}
	}
	b := &svc.agentNative
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, rec := range b.records {
		if rec.MachineID == machine {
			views[rec.SessionID] = rec.View()
		}
	}
	return views
}

// Called with the book locked so enqueuing a wish and publishing its waiter
// are atomic even if all four workers are occupied.
func (svc *Service) nativeArchiveKick(key string, rec agentNativeArchive) {
	b := &svc.agentNative
	if b.running == nil {
		b.running = map[string]chan struct{}{}
		b.records = map[string]agentNativeArchive{}
		b.queue = nativearchive.New()
	}
	b.records[key] = rec
	if b.running[key] != nil {
		return
	}
	b.running[key] = make(chan struct{})
	if b.queue.Admit(rec.MachineID, key) {
		go svc.nativeArchiveRun(rec.MachineID, key)
	}
}

func (svc *Service) nativeArchiveRun(machine, key string) {
	b := &svc.agentNative
	for key != "" {
		b.mu.Lock()
		rec := b.records[key]
		owner := b.inventory[machine].Owner(rec.SessionID)
		b.mu.Unlock()
		method := deviceSessionUnarchive
		if rec.Archived {
			method = deviceSessionArchive
		}
		ctx, cancel := context.WithTimeout(context.Background(), nativeArchiveCallTimeout)
		var res nativearchive.Answer
		err := svc.nodeCall(ctx, machine, method, map[string]any{"session_id": rec.SessionID}, &res)
		cancel()
		next := rec.Result(time.Now(), owner, method, res, err)
		b.saveMu.Lock()
		b.mu.Lock()
		// A newer wish shares this waiter and fences the result of the old RPC.
		current := b.records[key].Wish
		b.mu.Unlock()
		if current != rec.Wish {
			b.saveMu.Unlock()
			continue
		}
		if store := svc.archiveStore(); store != nil {
			ctx, cancel := context.WithTimeout(context.Background(), agentArchiveTimeout)
			if err := store.PutNativeSessionArchive(ctx, nativeArchiveRow(next)); err != nil {
				svc.logf("save native archive: %v", err)
			}
			cancel()
		}
		b.mu.Lock()
		close(b.running[key])
		delete(b.running, key)
		delete(b.records, key)
		key = b.queue.Next(machine)
		b.mu.Unlock()
		b.saveMu.Unlock()
		if next.State == nativeArchivePending && next.Blocked == nil {
			svc.logf("native archive %s/%s (%s): %s; tried again later", machine, rec.SessionID, method, next.Error)
		}
	}
}

func nativeArchiveRecord(a db.NativeSessionArchive) agentNativeArchive {
	return agentNativeArchive{MachineID: a.MachineID, SessionID: a.SessionID, Archived: a.Archived, State: a.State,
		Error: a.Error, Via: a.Via, At: a.At, Tries: a.Tries, Blocked: (*nativearchive.Owner)(a.Blocked), Legacy: a.Legacy}
}

func nativeArchiveRow(a agentNativeArchive) db.NativeSessionArchive {
	return db.NativeSessionArchive{MachineID: a.MachineID, SessionID: a.SessionID, Archived: a.Archived, State: a.State,
		Error: a.Error, Via: a.Via, At: a.At, Tries: a.Tries, Blocked: (*db.NativeArchiveOwner)(a.Blocked), Legacy: a.Legacy}
}

// nativeArchivesListed follows machine's new session list: Persona's archive changed on its own (new activity
// restored a session) or a pending one is due again. Background; nothing when there is nothing to do.
func (svc *Service) nativeArchivesListed(d DeviceSessions) {
	machine := d.MachineID
	b := &svc.agentNative
	var version string
	if svc.devs != nil {
		if m, _, _ := svc.devs.MachineResources(machine); m != nil {
			version = m.NodeVersion
		}
	}
	inv := nativearchive.Observe(d.Connected, version, d.Sessions)
	now := time.Now()
	b.saveMu.Lock()
	defer b.saveMu.Unlock()
	b.mu.Lock()
	if b.inventory == nil {
		b.inventory = make(map[string]nativearchive.Inventory)
	}
	b.inventory[machine] = inv
	b.mu.Unlock()
	store := svc.archiveStore()
	if store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentArchiveTimeout)
	defer cancel()
	rows, err := store.NativeSessionArchiveWork(ctx, machine)
	if err != nil {
		svc.logf("read native archive work: %v", err)
		return
	}
	for _, row := range rows {
		rec := nativeArchiveRecord(row.NativeSessionArchive)
		key := runtimeListID(machine, rec.SessionID)
		if row.DesiredArchived != rec.Archived {
			svc.saveNativeArchiveWish(newNativeArchiveWish(machine, rec.SessionID, row.DesiredArchived))
			continue
		}
		b.mu.Lock()
		if b.running[key] == nil && rec.Due(now, inv.Owner(rec.SessionID), nativeArchiveRetry, nativeArchiveRetryMost) {
			svc.nativeArchiveKick(key, rec)
		}
		b.mu.Unlock()
	}
}
