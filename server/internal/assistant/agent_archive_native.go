package assistant

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/nativearchive"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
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
	workers   sync.WaitGroup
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
	svc.waitNativeArchive(ctx, machine, session)
	return svc.nativeArchiveView(machine, session)
}

func (svc *Service) waitNativeArchive(ctx context.Context, machine, session string) {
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
}

// nativeArchiveView is what the archived list shows of the tool's archive; nil when it was never asked.
func (svc *Service) nativeArchiveView(machine, session string) *proto.NativeArchive {
	ctx, cancel := context.WithTimeout(context.Background(), agentArchiveTimeout)
	defer cancel()
	rec, err := svc.nativeArchiveStatus(ctx, machine, session)
	if err != nil {
		svc.logf("read native archive: %v", err)
	}
	return rec
}

func (svc *Service) nativeArchiveStatus(ctx context.Context, machine, session string) (*proto.NativeArchive, error) {
	b := &svc.agentNative
	b.mu.Lock()
	rec, ok := b.records[runtimeListID(machine, session)]
	b.mu.Unlock()
	if ok {
		return rec.View(), nil
	}
	store := svc.archiveStore()
	if store == nil {
		return nil, nil
	}
	row, ok, err := store.NativeSessionArchive(ctx, machine, session)
	if err != nil || !ok {
		return nil, err
	}
	return nativeArchiveRecord(row).View(), nil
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
		b.workers.Go(func() { svc.nativeArchiveRun(rec.MachineID, key) })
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
		ctx, cancel := context.WithTimeout(svc.runCtx(), nativeArchiveCallTimeout)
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

func nativeArchiveRecord(a managerstore.NativeSessionArchive) agentNativeArchive {
	return agentNativeArchive{MachineID: a.MachineID, SessionID: a.SessionID, Archived: a.Archived, State: a.State,
		Error: a.Error, Via: a.Via, At: a.At, Tries: a.Tries, Blocked: (*nativearchive.Owner)(a.Blocked), Legacy: a.Legacy}
}

func nativeArchiveRow(a agentNativeArchive) managerstore.NativeSessionArchive {
	return managerstore.NativeSessionArchive{MachineID: a.MachineID, SessionID: a.SessionID, Archived: a.Archived, State: a.State,
		Error: a.Error, Via: a.Via, At: a.At, Tries: a.Tries, Blocked: (*managerstore.NativeArchiveOwner)(a.Blocked), Legacy: a.Legacy}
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

// agentInputTarget identifies existing sessions that can receive a new turn.
func agentInputTarget(method string, params json.RawMessage) string {
	switch method {
	case DeviceSessionSend, DeviceSessionSendOnce, DeviceSessionStart, "session.resume", proto.MethodSessionSteer, proto.MethodSessionSendUnseen:
	default:
		return ""
	}
	var target struct {
		Session string `json:"session_id"`
		Resume  string `json:"resume_session_id"`
	}
	if json.Unmarshal(params, &target) != nil {
		return ""
	}
	if method == DeviceSessionStart || method == "session.resume" && target.Resume != "" {
		return target.Resume
	}
	return target.Session
}

func (s *Service) agentInputKey(machine, session string) [2]string {
	if row, ok := s.rawNodeSession(machine, session); ok {
		session = archiveSessionOf(row)
	}
	return [2]string{s.canonical(machine), session}
}

// AdmitAgentInput reserves both queue admission and native delivery against
// archive and cancellation. Restore runs only when a node can take the input.
func (s *Service) AdmitAgentInput(ctx context.Context, machine, method string, params json.RawMessage) (func(context.Context) error, func(), error) {
	target := agentInputTarget(method, params)
	if target == "" {
		return nil, nil, nil
	}
	release, err := s.agentInputs.LockContext(ctx, s.agentInputKey(machine, target))
	if err != nil {
		return nil, nil, err
	}
	return func(ctx context.Context) error { return s.restoreAgentForInput(ctx, machine, target) }, release, nil
}

func (s *Service) prepareAgentSessionInput(ctx context.Context, machine, session string) (func(), error) {
	release, err := s.agentInputs.LockContext(ctx, s.agentInputKey(machine, session))
	if err != nil {
		return nil, err
	}
	if err := s.restoreAgentForInput(ctx, machine, session); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// restoreAgentForInput settles the archive wish before sending or resuming.
// The session's input lease excludes a new archive wish until delivery returns.
func (s *Service) restoreAgentForInput(ctx context.Context, machine, id string) error {
	if !s.fleetOn() {
		return nil
	}
	machine = s.canonical(machine)
	row, ok := s.decoratedSession(machine, id)
	if !ok || row.Assistant || row.IsDeleted() {
		return nil
	}
	key := archiveSessionOf(row)
	raw, _ := s.rawNodeSession(machine, id)
	s.agentNative.mu.Lock()
	_, running := s.agentNative.records[runtimeListID(machine, key)]
	s.agentNative.mu.Unlock()
	if !row.Archived && !raw.Archived && !running && row.ArchiveChangedAt == nil {
		return nil
	}
	archive, err := s.nativeArchiveStatus(ctx, machine, key)
	if err != nil {
		return err
	}
	restore := row.Archived || archive != nil && archive.Archived ||
		raw.Archived && archive == nil
	if restore {
		row.MachineID = machine
		if err := s.noteAgentArchive(ctx, row, false); err != nil {
			return err
		}
		s.publishList(machine)
	}
	if restore || archive != nil && archive.State == nativeArchivePending {
		s.waitNativeArchive(ctx, machine, key)
		archive, err = s.nativeArchiveStatus(ctx, machine, key)
		if err != nil {
			return err
		}
	}
	if archive == nil && !restore {
		return nil
	}
	if archive != nil && !archive.Archived && (archive.State == nativeArchiveDone || archive.State == nativeArchiveUnsupported && !raw.Archived) {
		return nil
	}
	return i18n.Err("hub-agent_archives.restore_pending")
}
